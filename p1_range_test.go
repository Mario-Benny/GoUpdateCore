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
	"strings"
	"testing"
)

func TestSmallFilesAcrossThreads(t *testing.T) {
	for _, size := range []int{0, 1, 2, 3, 8, 15, 16, 17} {
		for _, threads := range []int{1, 4, 16, 32} {
			t.Run(fmt.Sprintf("%d_%d", size, threads), func(t *testing.T) {
				payload := bytes.Repeat([]byte("x"), size)
				sum := sha256.Sum256(payload)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if rg := r.Header.Get("Range"); rg != "" {
						var a, b int
						fmt.Sscanf(rg, "bytes=%d-%d", &a, &b)
						if a > b || b >= size {
							http.Error(w, "bad range", 416)
							return
						}
						w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, size))
						w.Header().Set("Content-Length", strconv.Itoa(b-a+1))
						w.WriteHeader(206)
						w.Write(payload[a : b+1])
						return
					}
					w.Write(payload)
				}))
				defer server.Close()
				a := asset{Name: "small.exe", URL: server.URL, Size: int64(size), SHA256: hex.EncodeToString(sum[:])}
				path, e := download(context.Background(), server.Client(), a, t.TempDir(), threads, nil)
				if size == 0 {
					if e == nil {
						t.Fatal("accepted zero asset")
					}
					return
				}
				if e != nil {
					t.Fatal(e)
				}
				if e = verifyFile(path, a); e != nil {
					t.Fatal(e)
				}
			})
		}
	}
}
func TestIgnoredRangeFallsBack(t *testing.T) {
	payload := []byte(strings.Repeat("abc", 100))
	sum := sha256.Sum256(payload)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "bytes=0-0" {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(payload)))
			w.Header().Set("ETag", `"v1"`)
			w.WriteHeader(206)
			w.Write(payload[:1])
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Write(payload)
	}))
	defer server.Close()
	a := asset{Name: "setup.exe", URL: server.URL, Size: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])}
	p, e := download(context.Background(), server.Client(), a, t.TempDir(), 4, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = verifyFile(p, a); e != nil {
		t.Fatal(e)
	}
}
