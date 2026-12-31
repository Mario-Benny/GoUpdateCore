package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestV2ThirtyTwoConnectionCancelResume(t *testing.T) {
	payload := bytes.Repeat([]byte("0123456789abcdef"), 512*1024)
	sum := sha256.Sum256(payload)
	var phase atomic.Int32
	var secondBytes atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"stable"`)
		var start, end int64
		if spec := r.Header.Get("Range"); spec != "" {
			if _, err := fmt.Sscanf(spec, "bytes=%d-%d", &start, &end); err != nil {
				http.Error(w, "range", 416)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			w.WriteHeader(206)
		} else {
			start = 0
			end = int64(len(payload)) - 1
		}
		for offset := start; offset <= end; {
			next := offset + 16*1024
			if next > end+1 {
				next = end + 1
			}
			n, err := w.Write(payload[offset:next])
			if phase.Load() == 2 {
				secondBytes.Add(int64(n))
			}
			if err != nil {
				return
			}
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			offset = next
			time.Sleep(time.Millisecond)
		}
	}))
	defer server.Close()
	a := asset{Name: "asset.zip", URL: server.URL + "/asset.zip", Size: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])}
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := download(ctx, server.Client(), a, root, 32, func(done, total int64) {
		if done >= total/4 {
			cancel()
		}
	})
	if err == nil {
		t.Fatal("first download was not cancelled")
	}
	parts, _ := filepath.Glob(filepath.Join(root, "temp", "task_*", "part_*"))
	if len(parts) == 0 {
		t.Fatal("cancel lost all partial data")
	}
	time.Sleep(50 * time.Millisecond)
	phase.Store(2)
	path, err := download(context.Background(), server.Client(), a, root, 32, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = verifyFile(path, a); err != nil {
		t.Fatal(err)
	}
	if secondBytes.Load() >= int64(len(payload)) {
		t.Fatalf("resume did not reuse partial data: second transfer %d", secondBytes.Load())
	}
}

func TestV2ThirtyTwoIgnoredRangeFallsBack(t *testing.T) {
	payload := bytes.Repeat([]byte("fallback-01234567"), 512*1024)
	sum := sha256.Sum256(payload)
	var ranged atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"stable"`)
		if r.Header.Get("Range") != "" {
			if ranged.Add(1) == 1 {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(payload)))
				w.Header().Set("Content-Length", "1")
				w.WriteHeader(206)
				_, _ = w.Write(payload[:1])
				return
			}
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
		_, _ = w.Write(payload)
	}))
	defer server.Close()
	a := asset{Name: "fallback.zip", URL: server.URL + "/fallback.zip", Size: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])}
	path, err := download(context.Background(), server.Client(), a, t.TempDir(), 32, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ranged.Load() < 2 {
		t.Fatal("32-connection attempt not exercised")
	}
	if err := verifyFile(path, a); err != nil {
		t.Fatal(err)
	}
}
