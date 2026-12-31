package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func writeV2Config(t *testing.T, root string, url string, hash string) {
	t.Helper()
	if _, err := initConfig(root); err != nil {
		t.Fatal(err)
	}
	user, core, err := loadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	defaults := section(user, "defaults")
	defaults["url"] = url
	defaults["expected_sha256"] = hash
	security := section(core, "security")
	security["require_https"] = false
	security["allow_private_hosts"] = true
	security["allowed_hosts"] = []string{"127.0.0.1"}
	section(core, "network")["proxy_mode"] = "direct"
	for name, value := range map[string]any{"userdata.json": user, "coredata.json": core} {
		b, _ := json.Marshal(value)
		if err := os.WriteFile(filepath.Join(root, "data", name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
func rangeServer(t *testing.T, payload []byte, requests *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"stable"`)
		if r.Method == "HEAD" {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			return
		}
		if spec := r.Header.Get("Range"); spec != "" {
			var start, end int
			if _, err := fmt.Sscanf(spec, "bytes=%d-%d", &start, &end); err != nil || start < 0 || end < start || end >= len(payload) {
				http.Error(w, "bad range", 416)
				return
			}
			requests.Add(1)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
			w.WriteHeader(206)
			_, _ = w.Write(payload[start : end+1])
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		_, _ = w.Write(payload)
	}))
}
func TestV2Download32AndResult(t *testing.T) {
	payload := bytes.Repeat([]byte("0123456789abcdef"), 512*1024)
	sum := sha256.Sum256(payload)
	var requests atomic.Int32
	server := rangeServer(t, payload, &requests)
	defer server.Close()
	root := t.TempDir()
	writeV2Config(t, root, server.URL+"/sample.zip", hex.EncodeToString(sum[:]))
	user, core, err := loadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := parsePolicy(core)
	if err != nil {
		t.Fatal(err)
	}
	params, err := resolveParams(user, map[string]any{"threads": float64(32)}, policy)
	if err != nil {
		t.Fatal(err)
	}
	result, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "completed" || result.Size != int64(len(payload)) || result.SHA256 != hex.EncodeToString(sum[:]) || !result.ExpectedHashMatched || result.Verification.SHA256 != "passed" || result.Verification.Size != "passed" || result.Path != filepath.Join(root, "download", "sample.zip") {
		t.Fatalf("result=%+v", result)
	}
	if got := requests.Load(); got < 33 {
		t.Fatalf("32-range mode not exercised: %d requests", got)
	}
	if _, err = os.Stat(filepath.Join(root, "download", "state.json")); !os.IsNotExist(err) {
		t.Fatalf("state not cleared: %v", err)
	}
	dirs, err := filepath.Glob(filepath.Join(root, "download", "temp", "task_*"))
	if err != nil || len(dirs) != 0 {
		t.Fatalf("temporary parts not cleared: %v %v", dirs, err)
	}
	original, _ := os.ReadFile(result.Path)
	if _, err = runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("output conflict: %v", err)
	}
	after, _ := os.ReadFile(result.Path)
	if !bytes.Equal(original, after) {
		t.Fatal("existing output overwritten")
	}
}
func TestV2ParameterPrecedenceAndHashBinding(t *testing.T) {
	root := t.TempDir()
	if _, err := initConfig(root); err != nil {
		t.Fatal(err)
	}
	user, core, err := loadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := parsePolicy(core)
	if err != nil {
		t.Fatal(err)
	}
	section(user, "defaults")["url"] = "https://example.com/first.zip"
	section(user, "defaults")["expected_sha256"] = strings.Repeat("a", 64)
	policy.Hosts = []any{"example.com"}
	params, err := resolveParams(user, nil, policy)
	if err != nil {
		t.Fatal(err)
	}
	if params.ExpectedSHA256 != strings.Repeat("a", 64) {
		t.Fatalf("defaults=%+v", params)
	}
	params, err = resolveParams(user, map[string]any{"url": "https://example.com/other.zip", "threads": float64(16)}, policy)
	if err != nil {
		t.Fatal(err)
	}
	if params.ExpectedSHA256 != "" || params.Threads != 16 {
		t.Fatalf("override=%+v", params)
	}
	params, err = resolveParams(user, map[string]any{"url": "https://example.com/other.zip", "expected_sha256": strings.Repeat("b", 64)}, policy)
	if err != nil || params.ExpectedSHA256 != strings.Repeat("b", 64) {
		t.Fatalf("explicit hash=%+v %v", params, err)
	}
	if params, err = resolveParams(user, map[string]any{"threads": float64(3)}, policy); err != nil || params.Threads != 3 {
		t.Fatalf("custom threads rejected: %+v %v", params, err)
	}
	if _, err = resolveParams(user, map[string]any{"threads": float64(33)}, policy); err == nil {
		t.Fatal("invalid threads accepted")
	}
}
func TestV2OptionalHashAndFilePolicy(t *testing.T) {
	payload := []byte("arbitrary binary resource")
	var count atomic.Int32
	server := rangeServer(t, payload, &count)
	defer server.Close()
	root := t.TempDir()
	writeV2Config(t, root, server.URL+"/sample.bin", "")
	user, core, err := loadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := parsePolicy(core)
	if err != nil {
		t.Fatal(err)
	}
	params, err := resolveParams(user, nil, policy)
	if err != nil {
		t.Fatal(err)
	}
	result, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.ExpectedHashPresent || result.SHA256 == "" || result.Verification.SHA256 != "skipped" || result.Verification.ManifestSignature != "skipped" {
		t.Fatalf("result=%+v", result)
	}
	policy.SHARequired = true
	if _, err = resolveResource(context.Background(), params, core, policy); err == nil {
		t.Fatal("missing required SHA-256 accepted")
	}
	policy.SHARequired = false

	policy.HTTPS = true
	if _, err = resolveResource(context.Background(), params, core, policy); err == nil {
		t.Fatal("HTTP accepted under HTTPS policy")
	}
}
func TestV2SuccessCleanupSwitches(t *testing.T) {
	payload := []byte("cleanup switches")
	sum := sha256.Sum256(payload)
	var requests atomic.Int32
	server := rangeServer(t, payload, &requests)
	defer server.Close()
	for _, keep := range []bool{false, true} {
		t.Run(fmt.Sprint("keep=", keep), func(t *testing.T) {
			root := t.TempDir()
			writeV2Config(t, root, server.URL+"/asset.zip", hex.EncodeToString(sum[:]))
			user, core, err := loadConfig(root)
			if err != nil {
				t.Fatal(err)
			}
			cleanup := section(core, "cleanup")
			cleanup["clear_state_on_success"] = !keep
			section(core, "logging")["delete_on_success"] = !keep
			cleanup["clear_temp_on_success"] = !keep
			policy, err := parsePolicy(core)
			if err != nil {
				t.Fatal(err)
			}
			params, err := resolveParams(user, nil, policy)
			if err != nil {
				t.Fatal(err)
			}
			result, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if result.Status != "completed" {
				t.Fatalf("result=%+v", result)
			}
			// Orderly process exit applies text-log retention.
			finalizeLog(root)
			statePath := filepath.Join(root, "download", "state.json")
			if _, err := os.Stat(statePath); keep && err != nil {
				t.Fatalf("expected retained state: %v", err)
			} else if !keep && !os.IsNotExist(err) {
				t.Fatalf("expected removed state: %v", err)
			}
			logs, err := filepath.Glob(filepath.Join(root, "logs", "*.log"))
			if err != nil {
				t.Fatal(err)
			}
			if len(logs) > 1 {
				t.Fatalf("expected at most one log, got %v", logs)
			}
			if len(logs) == 1 {
				content, err := os.ReadFile(logs[0])
				if err != nil {
					t.Fatal(err)
				}
				hasInfo := strings.Contains(string(content), " | INFO | ")
				hasWarn := strings.Contains(string(content), " | WARN | ") || strings.Contains(string(content), " | ERROR | ")
				if !keep && hasInfo {
					t.Fatalf("INFO retained after orderly exit: %s", content)
				}
				if !hasWarn {
					t.Fatalf("WARN-free log retained: %s", content)
				}
			} else if keep {
				t.Fatal("expected retained log")
			}
			dirs, _ := filepath.Glob(filepath.Join(root, "download", "temp", "task_*"))
			if keep && len(dirs) != 1 || !keep && len(dirs) != 0 {
				t.Fatalf("temp retained=%v keep=%t", dirs, keep)
			}
		})
	}
}
