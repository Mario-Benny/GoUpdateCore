package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestV2DifferentRootsDownloadIndependently(t *testing.T) {
	payload := []byte("independent roots")
	sum := sha256.Sum256(payload)
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(payload)))
			w.Header().Set("ETag", `"same"`)
			w.WriteHeader(206)
			w.Write(payload[:1])
			return
		}
		entered <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Write(payload)
	}))
	defer server.Close()
	a := asset{Name: "asset.zip", URL: server.URL + "/asset.zip", Size: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])}
	roots := []string{t.TempDir(), t.TempDir()}
	results := make(chan error, 2)
	for _, root := range roots {
		go func(root string) {
			_, err := download(context.Background(), server.Client(), a, root, 1, nil)
			results <- err
		}(root)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-time.After(4 * time.Second):
			t.Fatal("distinct data roots blocked each other")
		}
	}
	once.Do(func() { close(release) })
	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
}
func TestV2GlobalLockHeldThroughVerification(t *testing.T) {
	payload := []byte("verify under lock")
	sum := sha256.Sum256(payload)
	var ranges atomic.Int32
	server := rangeServer(t, payload, &ranges)
	defer server.Close()
	root := t.TempDir()
	a := asset{Name: "asset.zip", URL: server.URL + "/asset.zip", Size: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])}
	var checked atomic.Int32
	_, err := downloadWithPolicy(context.Background(), server.Client(), a, filepath.Join(root, "download"), 1, 0, nil, func(status string, _, _ int64) {
		if status == "download_merging" || status == "download_verifying" {
			_, cleanErr := runClean(root, true, false)
			if errors.Is(cleanErr, errBusy) {
				checked.Add(1)
			}
		}
	})
	if err != nil || checked.Load() != 2 {
		t.Fatalf("lock stages=%d error=%v", checked.Load(), err)
	}
}
