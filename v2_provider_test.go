package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestV2ReleaseURLForms(t *testing.T) {
	cases := []struct {
		raw, repo, tag string
		release        bool
	}{
		{"https://github.com/owner/repo/releases", "owner/repo", "", true},
		{"https://github.com/owner/repo/releases/latest", "owner/repo", "", true},
		{"https://github.com/owner/repo/releases/tag/v1.2.3", "owner/repo", "v1.2.3", true},
		{"https://api.github.com/repos/owner/repo/releases/latest", "owner/repo", "", true},
		{"https://api.github.com/repos/owner/repo/releases/tags/v1.2.3", "owner/repo", "v1.2.3", true},
		{"https://github.com/owner/repo/releases/download/v1.2.3/setup.exe", "", "", false},
	}
	for _, test := range cases {
		ref, ok, err := parseReleaseURL(test.raw)
		if err != nil || ok != test.release || ref.Repository != test.repo || ref.Tag != test.tag {
			t.Fatalf("%s: %+v %v %v", test.raw, ref, ok, err)
		}
	}
}
func TestV2ReleaseAssetSelectionAndSidecar(t *testing.T) {
	digest := strings.Repeat("a", 64)
	release := githubRelease{Tag: "v1.2.3", Assets: []releaseAsset{
		{Name: "sample.zip", URL: "https://github.com/owner/repo/releases/download/v1.2.3/sample.zip", Size: 42},
		{Name: "sample.exe", URL: "https://github.com/owner/repo/releases/download/v1.2.3/sample.exe", Size: 64},
		{Name: "sample.zip.sha256", URL: "https://github.com/owner/repo/releases/download/v1.2.3/sample.zip.sha256", Size: 80},
	}}
	response, _ := json.Marshal(release)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".sha256") {
			w.Write([]byte(digest + "  sample.zip\n"))
			return
		}
		w.Write(response)
	}))
	defer server.Close()
	target, _ := url.Parse(server.URL)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	previous := metadataClientFactory
	metadataClientFactory = func(map[string]any, []any) (*http.Client, error) {
		return &http.Client{Transport: localAssetTransport{base: transport, target: target}}, nil
	}
	defer func() { metadataClientFactory = previous; transport.CloseIdleConnections() }()
	policy := corePolicy{Hosts: []any{"github.com"}, HTTPS: true, SHARequired: true, MaxSize: 1024, StrictType: true, Extensions: defaultExtensions}
	ref := releaseRef{Repository: "owner/repo"}
	if _, err := resolveGitHubRelease(context.Background(), ref, taskParams{}, map[string]any{}, policy); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("missing ambiguity: %v", err)
	}
	got, err := resolveGitHubRelease(context.Background(), ref, taskParams{AssetPattern: "*.zip"}, map[string]any{}, policy)
	if err != nil || got.Name != "sample.zip" || got.ExpectedSHA256 != digest || got.Version != "1.2.3" {
		t.Fatalf("selection=%+v %v", got, err)
	}
	if _, err := resolveGitHubRelease(context.Background(), ref, taskParams{AssetPattern: "*.msi"}, map[string]any{}, policy); err == nil || !strings.Contains(err.Error(), "no eligible") {
		t.Fatalf("missing no-candidate error: %v", err)
	}
	release.Assets[2].URL = "https://github.com/owner/repo/releases/download/v9.9.9/sample.zip.sha256"
	response, _ = json.Marshal(release)
	if _, err := resolveGitHubRelease(context.Background(), ref, taskParams{AssetPattern: "*.zip"}, map[string]any{}, policy); err == nil || !strings.Contains(err.Error(), "not from this GitHub Release") {
		t.Fatalf("cross-release sidecar accepted: %v", err)
	}
}

func TestV21CertUtilSidecar(t *testing.T) {
	name := "asset.zip"
	digest := strings.Repeat("a", 64)
	for _, data := range []string{
		digest + "  " + name + "\n",
		"SHA256 hash of " + name + ":\r\n" + digest + "\r\nCertUtil: -hashfile command completed successfully.\r\n",
	} {
		got, err := parseSHA256Sidecar([]byte(data), name)
		if err != nil || got != digest {
			t.Fatalf("sidecar: %s %v", got, err)
		}
	}
	if _, err := parseSHA256Sidecar([]byte("SHA256 hash of other.zip:\n"+digest), name); err == nil {
		t.Fatal("wrong filename accepted")
	}
	if _, err := parseSHA256Sidecar([]byte("SHA256 hash of "+name+":\n"+digest+"\nunknown footer"), name); err == nil {
		t.Fatal("unknown footer accepted")
	}
}
