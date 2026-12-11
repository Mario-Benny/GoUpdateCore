package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDownloadContinuesPastThirtySeconds(t *testing.T) {
	payload := []byte(strings.Repeat("x", 512))
	sum := sha256.Sum256(payload)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		spec := r.Header.Get("Range")
		var start, end int
		if spec != "" {
			fmt.Sscanf(spec, "bytes=%d-%d", &start, &end)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
			w.Header().Set("ETag", `"v1"`)
			w.WriteHeader(206)
		} else {
			start = 0
			end = len(payload) - 1
			w.Header().Set("ETag", `"v1"`)
		}
		if start == 0 && end == 0 {
			w.Write(payload[:1])
			return
		}
		part := payload[start : end+1]
		for i := 0; i < 32; i++ {
			from := len(part) * i / 32
			to := len(part) * (i + 1) / 32
			if to > from {
				if _, e := w.Write(part[from:to]); e != nil {
					return
				}
				w.(http.Flusher).Flush()
			}
			time.Sleep(time.Second)
		}
	}))
	defer server.Close()
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for _, n := range []int{1, 4, 16} {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			client, e := makeClient(map[string]any{"network": map[string]any{"proxy_mode": "direct"}, "security": map[string]any{"allow_private_hosts": true}}, nil, true, 3*time.Second)
			if e != nil {
				errs <- e
				return
			}
			a := asset{Name: "setup.exe", URL: server.URL, Size: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])}
			p, e := download(context.Background(), client, a, t.TempDir(), n, nil)
			if e == nil {
				e = verifyFile(p, a)
			}
			errs <- e
		}(n)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
}
func TestDownloadStallExits(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			w.Header().Set("Content-Range", "bytes 0-0/2")
			w.WriteHeader(206)
			w.Write([]byte("a"))
			return
		}
		w.Write([]byte("a"))
		w.(http.Flusher).Flush()
		time.Sleep(2 * time.Second)
	}))
	defer server.Close()
	client, e := makeClient(map[string]any{"network": map[string]any{"proxy_mode": "direct"}, "security": map[string]any{"allow_private_hosts": true}}, nil, true, 200*time.Millisecond)
	if e != nil {
		t.Fatal(e)
	}
	sum := sha256.Sum256([]byte("ab"))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, e = download(ctx, client, asset{Name: "setup.exe", URL: server.URL, Size: 2, SHA256: hex.EncodeToString(sum[:])}, t.TempDir(), 1, nil)
	if e == nil {
		t.Fatal("stalled transfer succeeded")
	}
}
