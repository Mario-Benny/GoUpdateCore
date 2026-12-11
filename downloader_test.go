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

func TestDownloadRangeAndResume(t *testing.T) {
	payload := bytes.Repeat([]byte("0123456789abcdef"), 65536)
	sum := sha256.Sum256(payload)
	var transferred atomic.Int64
	var ranged atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		spec := r.Header.Get("Range")
		if spec == "" {
			w.Write(payload)
			transferred.Add(int64(len(payload)))
			return
		}
		var start, end int
		if _, err := fmt.Sscanf(spec, "bytes=%d-%d", &start, &end); err != nil || start < 0 || end >= len(payload) || end < start {
			http.Error(w, "range", 416)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
		w.WriteHeader(206)
		n, _ := w.Write(payload[start : end+1])
		transferred.Add(int64(n))
		ranged.Add(1)
	}))
	defer server.Close()
	for _, threads := range []int{1, 4, 16} {
		t.Run(strconv.Itoa(threads), func(t *testing.T) {
			root := t.TempDir()
			a := asset{Name: "setup.exe", URL: server.URL + "/setup.exe", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(payload))}
			client := server.Client()
			ctx, cancel := context.WithCancel(context.Background())
			_, err := download(ctx, client, a, root, threads, func(done, total int64) {
				if done > total/3 {
					cancel()
				}
			})
			if err == nil {
				t.Fatal("expected cancellation")
			}
			pending, _ := filepath.Glob(filepath.Join(root, "temp", "task_*", "resume.json"))
			if len(pending) != 1 {
				t.Fatalf("cancel did not preserve resume state: %v", pending)
			}
			before := transferred.Load()
			path, err := download(context.Background(), client, a, root, threads, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err = verifyFile(path, a); err != nil {
				t.Fatal(err)
			}
			used := transferred.Load() - before
			if used >= int64(len(payload))+100 {
				t.Fatalf("resume did not reuse bytes: %d", used)
			}
			if ranged.Load() == 0 {
				t.Fatal("no Range requests")
			}
			all, _ := filepath.Glob(filepath.Join(root, "temp", "task_*"))
			var leftovers []string
			for _, item := range all {
				if info, e := os.Stat(item); e == nil && info.IsDir() {
					leftovers = append(leftovers, item)
				}
			}
			if len(leftovers) != 0 {
				t.Fatalf("completed download left temporary parts: %v", leftovers)
			}
			if _, err = os.Stat(filepath.Join(root, "setup.exe")); err != nil {
				t.Fatal(err)
			}
		})
	}
}
func TestRangeHeadersRejectMismatch(t *testing.T) {
	r := &http.Response{StatusCode: 206, Header: http.Header{"Content-Range": []string{"bytes 0-1/9"}}, ContentLength: 2}
	if err := rangeHeaders(r, 0, 1, 10); err == nil {
		t.Fatal("accepted wrong total")
	}
}
func TestVerifyFileRejectsHash(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.exe")
	os.WriteFile(p, []byte("x"), 0600)
	if err := verifyFile(p, asset{Size: 1, SHA256: strings.Repeat("0", 64)}); err == nil {
		t.Fatal("accepted hash mismatch")
	}
}
