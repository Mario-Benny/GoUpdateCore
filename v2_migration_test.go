package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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

func TestV2LegacyResumeMigration(t *testing.T) {
	payload := bytes.Repeat([]byte("data"), 1024)
	sum := sha256.Sum256(payload)
	var resumed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"stable"`)
		if spec := r.Header.Get("Range"); spec != "" {
			var start, end int
			fmt.Sscanf(spec, "bytes=%d-%d", &start, &end)
			if start == 300 {
				resumed.Store(true)
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
			w.WriteHeader(206)
			w.Write(payload[start : end+1])
			return
		}
		w.Write(payload)
	}))
	defer server.Close()
	a := asset{Name: "asset.zip", URL: server.URL + "/asset.zip", Size: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])}
	root := t.TempDir()
	key := sha256.Sum256([]byte(a.URL + "\x00" + strconv.FormatInt(a.Size, 10) + "\x00" + a.SHA256))
	legacy := filepath.Join(root, "task_"+hex.EncodeToString(key[:8]))
	if err := os.MkdirAll(legacy, 0700); err != nil {
		t.Fatal(err)
	}
	if err := atomicJSON(filepath.Join(legacy, "state.json"), resumeState{Schema: 1, Asset: a, ETag: `"stable"`, Threads: 1}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "part_00"), payload[:300], 0600); err != nil {
		t.Fatal(err)
	}
	result, err := downloadWithPolicy(context.Background(), server.Client(), a, root, 1, 1, nil, nil)
	if err != nil || !resumed.Load() {
		t.Fatalf("migration result=%s resumed=%t err=%v", result, resumed.Load(), err)
	}
	if err = verifyFile(result, a); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy cache retained after migration: %v", err)
	}
}
func TestV2UnsafeLegacyResumePreserved(t *testing.T) {
	a := asset{Name: "asset.zip", URL: "https://example.com/asset.zip", Size: 100, SHA256: strings.Repeat("a", 64)}
	root := t.TempDir()
	key := sha256.Sum256([]byte(a.URL + "\x00" + strconv.FormatInt(a.Size, 10) + "\x00" + a.SHA256))
	legacy := filepath.Join(root, "task_"+hex.EncodeToString(key[:8]))
	if err := os.MkdirAll(legacy, 0700); err != nil {
		t.Fatal(err)
	}
	wrong := a
	wrong.URL = "https://other.example/asset.zip"
	if err := atomicJSON(filepath.Join(legacy, "state.json"), resumeState{Schema: 1, Asset: wrong, ETag: `"stable"`, Threads: 1}); err != nil {
		t.Fatal(err)
	}
	_, err := downloadWithPolicy(context.Background(), &http.Client{}, a, root, 1, 0, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "preserved") {
		t.Fatalf("invalid legacy state accepted: %v", err)
	}
	if _, err = os.Stat(filepath.Join(legacy, "state.json")); err != nil {
		t.Fatal("unsafe state was removed", err)
	}
}

func TestV2VerifyETagDisabledRestartsUnprovenParts(t *testing.T) {
	payload := bytes.Repeat([]byte("x"), 4096)
	sum := sha256.Sum256(payload)
	var unsafeReuse atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"stable"`)
		if spec := r.Header.Get("Range"); spec != "" {
			if spec != "bytes=0-0" {
				unsafeReuse.Store(true)
				http.Error(w, "unexpected resume", 416)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(payload)))
			w.WriteHeader(206)
			w.Write(payload[:1])
			return
		}
		w.Write(payload)
	}))
	defer server.Close()
	a := asset{Name: "asset.zip", URL: server.URL + "/asset.zip", Size: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])}
	root := t.TempDir()
	key := sha256.Sum256([]byte(a.URL + "\x00" + strconv.FormatInt(a.Size, 10) + "\x00" + a.SHA256))
	dir := filepath.Join(root, "temp", "task_"+hex.EncodeToString(key[:8]))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := atomicJSON(filepath.Join(dir, "resume.json"), resumeState{Schema: 1, Asset: a, ETag: `"stable"`, Threads: 1}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "part_00"), payload[:300], 0600); err != nil {
		t.Fatal(err)
	}
	path, err := downloadWithSettings(context.Background(), server.Client(), a, root, root, 1, 0, true, false, true, false, nil, nil)
	if err != nil || unsafeReuse.Load() {
		t.Fatalf("unsafe parts reused=%t path=%s error=%v", unsafeReuse.Load(), path, err)
	}
	if err = verifyFile(path, a); err != nil {
		t.Fatal(err)
	}
}
