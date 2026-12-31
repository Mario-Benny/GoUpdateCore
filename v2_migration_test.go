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

	"sync/atomic"
	"testing"
)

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
	if err := os.WriteFile(filepath.Join(dir, "part_00.part"), payload[:300], 0600); err != nil {
		t.Fatal(err)
	}
	result, err := downloadWithSettingsDetailed(context.Background(), server.Client(), a, root, 1, 0, true, false, true, false, nil, nil, nil, nil)
	if err != nil || unsafeReuse.Load() {
		t.Fatalf("unsafe parts reused=%t path=%s error=%v", unsafeReuse.Load(), result.path, err)
	}
	if err = verifyFile(result.path, a); err != nil {
		t.Fatal(err)
	}
}
