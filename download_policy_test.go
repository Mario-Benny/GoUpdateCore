package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDownloadConfigContract(t *testing.T) {
	root := t.TempDir()
	if _, err := initConfig(root); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, "data", "coredata.json"))
	if err != nil {
		t.Fatal(err)
	}
	var core map[string]any
	if err := json.Unmarshal(b, &core); err != nil {
		t.Fatal(err)
	}
	d := section(core, "download")
	for _, key := range []string{"timeout_seconds", "resume", "verify_etag"} {
		if _, exists := d[key]; exists {
			t.Errorf("new template contains inactive %s", key)
		}
	}
	policy, err := parsePolicy(core)
	if err != nil || policy.Retries != 3 || !policy.VerifyETag || policy.SHARequired {
		t.Fatalf("template policy=%+v error=%v", policy, err)
	}
	for _, test := range []struct {
		value any
		valid bool
	}{{float64(0), true}, {float64(5), true}, {float64(10), true}, {float64(-1), false}, {float64(11), false}, {float64(1.5), false}, {"5", false}} {
		c := map[string]any{"download": map[string]any{"retry_count": test.value}}
		_, err := parsePolicy(c)
		if (err == nil) != test.valid {
			t.Errorf("retry_count=%v error=%v", test.value, err)
		}
	}
	if p, err := parsePolicy(nil); err != nil || p.Retries != defaultRetryCount {
		t.Fatalf("missing retry policy=%+v error=%v", p, err)
	}
	for _, enabled := range []bool{true, false} {
		c := map[string]any{"security": map[string]any{"verify_etag": enabled}}
		p, err := parsePolicy(c)
		if err != nil || p.VerifyETag != enabled {
			t.Errorf("verify_etag=%t policy=%+v error=%v", enabled, p, err)
		}
	}
}

func TestConfiguredRetryCountsRealRequests(t *testing.T) {
	payload := []byte("working installer")
	hash := sha256.Sum256(payload)
	for _, test := range []struct {
		retries, failures, want int
		status                  int
	}{
		{0, 9, 1, 500}, {1, 9, 2, 429}, {2, 9, 3, 500}, {1, 1, 2, 500},
	} {
		t.Run(fmt.Sprintf("retry%d_http%d_fail%d", test.retries, test.status, test.failures), func(t *testing.T) {
			var full atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("ETag", `"stable"`)
				if r.Header.Get("Range") == "bytes=0-0" {
					w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(payload)))
					w.WriteHeader(206)
					w.Write(payload[:1])
					return
				}
				if int(full.Add(1)) <= test.failures {
					w.WriteHeader(test.status)
					return
				}
				w.Write(payload)
			}))
			defer server.Close()
			a := asset{Name: "setup.exe", URL: server.URL, Size: int64(len(payload)), SHA256: hex.EncodeToString(hash[:])}
			path, err := downloadWithPolicy(context.Background(), server.Client(), a, t.TempDir(), 1, test.retries, nil, nil)
			if got := int(full.Load()); got != test.want {
				t.Fatalf("full requests=%d want=%d", got, test.want)
			}
			if test.failures >= test.want {
				if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%d attempts", test.want)) {
					t.Fatalf("exhaustion error=%v", err)
				}
			} else if err != nil || verifyFile(path, a) != nil {
				t.Fatalf("successful retry path=%s error=%v", path, err)
			}
		})
	}
}

func TestCancelStopsRetryBackoff(t *testing.T) {
	var full atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			w.Header().Set("Content-Range", "bytes 0-0/2")
			w.WriteHeader(206)
			w.Write([]byte("x"))
			return
		}
		full.Add(1)
		w.WriteHeader(500)
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := sha256.Sum256([]byte("xx"))
	a := asset{Name: "setup.exe", URL: server.URL, Size: 2, SHA256: hex.EncodeToString(h[:])}
	_, err := downloadWithPolicy(ctx, server.Client(), a, t.TempDir(), 1, 5, nil, func(status string, _, _ int64) {
		if status == "download_retrying" {
			cancel()
		}
	})
	if err == nil || full.Load() != 1 {
		t.Fatalf("cancel error=%v requests=%d", err, full.Load())
	}
}
