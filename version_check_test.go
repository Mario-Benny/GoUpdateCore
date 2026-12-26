package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestV21SemanticVersionOrder(t *testing.T) {
	for _, test := range []struct {
		latest, current string
		want            int
	}{
		{"1.10.0", "1.9.0", 1}, {"1.3.0", "1.2.9", 1},
		{"v1.2.3", "1.2.3", 0}, {"1.3.0-beta.1", "1.3.0", -1},
		{"1.3.0-beta.10", "1.3.0-beta.2", 1}, {"1.3.0+build.2", "1.3.0+build.1", 0},
	} {
		got, err := compareVersions(test.latest, test.current)
		if err != nil || got != test.want {
			t.Fatalf("%s vs %s: %d %v", test.latest, test.current, got, err)
		}
	}
	for _, raw := range []string{"1..2", "1.2.3-01", "abc", "1.02.3-unknown"} {
		if _, err := parseVersion(raw); err == nil {
			t.Fatalf("invalid version accepted: %s", raw)
		}
	}
}

func TestV21ManualCheckStates(t *testing.T) {
	policy, err := parsePolicy(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		current, latest, want string
		available             bool
	}{
		{"1.2.0", "1.3.0", "update_available", true},
		{"1.3.0", "1.3.0", "up_to_date", false},
		{"1.4.0", "1.3.0", "ahead", false},
		{"", "1.3.0", "unknown", false},
		{"not-version", "1.3.0", "unknown", false},
	} {
		params := taskParams{CurrentVersion: test.current, LatestVersion: test.latest, VersionSource: "manual"}
		result, err := runVersionCheck(context.Background(), t.TempDir(), params, nil, policy)
		if err != nil || result.Status != test.want || result.UpdateAvailable != test.available || result.Resource != nil {
			t.Fatalf("%+v: %+v %v", test, result, err)
		}
	}
}

func TestV21VersionFilesAndRemotePolicy(t *testing.T) {
	root := t.TempDir()
	local := filepath.Join(root, "version.json")
	if err := os.WriteFile(local, []byte(`{"application":{"latest_version":"v1.3.0-beta.1"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	core := map[string]any{"security": map[string]any{"require_https": false, "allow_private_hosts": true, "allowed_hosts": []any{"127.0.0.1"}}, "network": map[string]any{"proxy_mode": "direct"}}
	policy, err := parsePolicy(core)
	if err != nil {
		t.Fatal(err)
	}
	params := taskParams{CurrentVersion: "1.2.0", VersionSource: "json", VersionLocation: "version.json", VersionJSONKey: "application.latest_version"}
	result, err := runVersionCheck(context.Background(), root, params, core, policy)
	if err != nil || result.Status != "update_available" || result.LatestVersion != "v1.3.0-beta.1" {
		t.Fatalf("local JSON: %+v %v", result, err)
	}
	params.VersionLocation = filepath.Join(root, "version.txt")
	params.VersionSource = "txt"
	if err := os.WriteFile(params.VersionLocation, []byte("\xef\xbb\xbf 1.3.0 \r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	result, err = runVersionCheck(context.Background(), root, params, core, policy)
	if err != nil || result.Status != "update_available" || result.LatestVersion != "1.3.0" {
		t.Fatalf("local TXT: %+v %v", result, err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/version.json":
			w.Write([]byte(`{"version":"1.4.0"}`))
		case "/version.txt":
			w.Write([]byte("1.5.0\n"))
		case "/invalid.json":
			w.Write([]byte("{"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	for _, test := range []struct{ source, path, want string }{{"json", "/version.json", "1.4.0"}, {"txt", "/version.txt", "1.5.0"}} {
		params.VersionSource, params.VersionLocation, params.VersionJSONKey = test.source, server.URL+test.path, "version"
		result, err = runVersionCheck(context.Background(), root, params, core, policy)
		if err != nil || result.Status != "update_available" || result.LatestVersion != test.want {
			t.Fatalf("remote %s: %+v %v", test.source, result, err)
		}
	}
	params.VersionSource, params.VersionLocation = "json", server.URL+"/invalid.json"
	result, err = runVersionCheck(context.Background(), root, params, core, policy)
	if err != nil || result.Status != "check_failed" {
		t.Fatalf("invalid JSON: %+v %v", result, err)
	}
	params.VersionLocation = filepath.Join(root, "missing.json")
	result, err = runVersionCheck(context.Background(), root, params, core, policy)
	if err != nil || result.Status != "check_failed" {
		t.Fatalf("missing file: %+v %v", result, err)
	}
	params.VersionLocation = "../outside.json"
	result, err = runVersionCheck(context.Background(), root, params, core, policy)
	if err != nil || result.Status != "check_failed" {
		t.Fatalf("path traversal: %+v %v", result, err)
	}
}

func TestV21GitHubReleaseVersionReusesMetadata(t *testing.T) {
	release := githubRelease{Name: "stable", Body: strings.Repeat("文", 350000), Tag: "v1.3.0", Assets: []releaseAsset{{Name: "update.zip", URL: "https://github.com/owner/repo/releases/download/v1.3.0/update.zip", Size: 5}}}
	body, _ := json.Marshal(release)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.Write(body) }))
	defer server.Close()
	target, _ := url.Parse(server.URL)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	old := metadataClientFactory
	metadataClientFactory = func(map[string]any, []any) (*http.Client, error) {
		return &http.Client{Transport: localAssetTransport{base: transport, target: target}}, nil
	}
	defer func() { metadataClientFactory = old; transport.CloseIdleConnections() }()
	policy := corePolicy{Hosts: []any{"github.com"}, HTTPS: true, MaxSize: 1024}
	params := taskParams{CurrentVersion: "1.2.0", VersionSource: "github_release", VersionLocation: "https://github.com/owner/repo/releases/latest"}
	result, err := runVersionCheck(context.Background(), t.TempDir(), params, map[string]any{}, policy)
	if err != nil || result.Status != "update_available" || result.LatestVersion != "1.3.0" || result.Resource == nil || result.Resource.Source != "github_release" || result.Release.Name != "stable" || !result.Release.Truncated || result.Release.Verified || requests.Load() != 1 {
		t.Fatalf("GitHub: %+v %v requests=%d", result, err, requests.Load())
	}
	if !strings.HasSuffix(result.Resource.URL, "/update.zip") {
		t.Fatal(result.Resource.URL)
	}
}

func TestV21GitHubVersionWithoutUniqueAsset(t *testing.T) {
	release := githubRelease{Tag: "v1.3.0", Assets: []releaseAsset{
		{Name: "windows.zip", URL: "https://github.com/owner/repo/releases/download/v1.3.0/windows.zip", Size: 5},
		{Name: "linux.zip", URL: "https://github.com/owner/repo/releases/download/v1.3.0/linux.zip", Size: 5},
	}}
	body, _ := json.Marshal(release)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.Write(body) }))
	defer server.Close()
	target, _ := url.Parse(server.URL)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	old := metadataClientFactory
	metadataClientFactory = func(map[string]any, []any) (*http.Client, error) {
		return &http.Client{Transport: localAssetTransport{base: transport, target: target}}, nil
	}
	defer func() { metadataClientFactory = old; transport.CloseIdleConnections() }()
	policy := corePolicy{Hosts: []any{"github.com"}, HTTPS: true, MaxSize: 1024, AutoDownload: true}
	params := taskParams{CurrentVersion: "1.2.0", VersionSource: "github_release", VersionLocation: "https://github.com/owner/repo/releases/latest"}
	result, err := runVersionCheck(context.Background(), t.TempDir(), params, map[string]any{}, policy)
	if err != nil || result.Status != "update_available" || !result.UpdateAvailable || result.Resource != nil || !strings.Contains(result.Reason, "ambiguous") || requests.Load() != 1 {
		t.Fatalf("version-only Release: %+v %v requests=%d", result, err, requests.Load())
	}
}

func TestV21ConfigMigrationAndOverrides(t *testing.T) {
	root := t.TempDir()
	if _, err := initConfig(root); err != nil {
		t.Fatal(err)
	}
	user, core, err := loadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	version := section(user, "version")
	version["current_version"] = "1.2.0"
	version["latest_version"] = "1.3.0"
	section(user, "defaults")["expected_sha256"] = strings.Repeat("a", 64)
	section(user, "defaults")["url"] = "https://example.com/a.zip"
	section(core, "security")["allowed_hosts"] = []any{"example.com"}
	policy, err := parsePolicy(core)
	if err != nil {
		t.Fatal(err)
	}
	params, err := resolveParams(user, map[string]any{"current_version": "1.1.0", "latest_version": "1.4.0", "url": "https://example.com/b.zip"}, policy)
	if err != nil || params.CurrentVersion != "1.1.0" || params.LatestVersion != "1.4.0" || params.ExpectedSHA256 != "" || version["current_version"] != "1.2.0" {
		t.Fatalf("overrides: %+v %v", params, err)
	}
	if policy.AutoCheck != true || policy.AutoDownload != false {
		t.Fatalf("defaults: %+v", policy)
	}
	section(core, "update")["auto_check"] = false
	section(core, "update")["auto_download"] = true
	policy, err = parsePolicy(core)
	if err != nil || policy.AutoCheck || !policy.AutoDownload {
		t.Fatalf("combination: %+v %v", policy, err)
	}
}
