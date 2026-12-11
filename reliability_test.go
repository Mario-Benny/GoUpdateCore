package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestTransientHTTPRetry(t *testing.T) {
	payload := bytes.Repeat([]byte("x"), 1024)
	sum := sha256.Sum256(payload)
	for _, status := range []int{429, 500} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			var count atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Range") != "" {
					w.Write(payload)
					return
				}
				if count.Add(1) == 1 {
					w.WriteHeader(status)
					return
				}
				w.Write(payload)
			}))
			defer server.Close()
			a := asset{Name: "setup.exe", URL: server.URL, Size: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])}
			p, e := download(context.Background(), server.Client(), a, t.TempDir(), 1, nil)
			if e != nil {
				t.Fatal(e)
			}
			if e = verifyFile(p, a); e != nil {
				t.Fatal(e)
			}
			if count.Load() < 2 {
				t.Fatal("retry missing")
			}
		})
	}
}
func TestETagChangeRestarts(t *testing.T) {
	payload := bytes.Repeat([]byte("a"), 4096)
	sum := sha256.Sum256(payload)
	var changed atomic.Bool
	var full atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tag := `"v1"`
		if changed.Load() {
			tag = `"v2"`
		}
		w.Header().Set("ETag", tag)
		if rg := r.Header.Get("Range"); rg != "" {
			var start, end int
			fmt.Sscanf(rg, "bytes=%d-%d", &start, &end)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			w.WriteHeader(206)
			w.Write(payload[start : end+1])
			return
		}
		full.Add(1)
		if !changed.Load() {
			w.Write(payload[:len(payload)/2])
			w.(http.Flusher).Flush()
			time.Sleep(150 * time.Millisecond)
			w.Write(payload[len(payload)/2:])
			return
		}
		w.Write(payload)
	}))
	defer server.Close()
	a := asset{Name: "setup.exe", URL: server.URL, Size: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])}
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	_, e := download(ctx, server.Client(), a, root, 1, func(done, total int64) {
		if done > 0 {
			cancel()
		}
	})
	if e == nil {
		t.Fatal("expected cancellation")
	}
	changed.Store(true)
	p, e := download(context.Background(), server.Client(), a, root, 1, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = verifyFile(p, a); e != nil {
		t.Fatal(e)
	}
	if full.Load() < 2 {
		t.Fatalf("expected restart from zero, full requests=%d", full.Load())
	}
}
