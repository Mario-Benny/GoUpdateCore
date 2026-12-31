package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func chunkedServer(payload []byte, full *atomic.Int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Transfer-Encoding", "chunked")
		if r.Method == "HEAD" {
			w.WriteHeader(200)
			return
		}
		if r.Header.Get("Range") != "" {
			w.WriteHeader(200)
			w.Write(payload[:1])
			w.(http.Flusher).Flush()
			return
		}
		full.Add(1)
		for offset := 0; offset < len(payload); offset += 4096 {
			end := offset + 4096
			if end > len(payload) {
				end = len(payload)
			}
			if _, err := w.Write(payload[offset:end]); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			time.Sleep(time.Millisecond)
		}
	}))
}

func TestV21UnknownLengthStreamAndCancelRestart(t *testing.T) {
	payload := bytes.Repeat([]byte("unknown-length"), 8192)
	digest := sha256.Sum256(payload)
	var full atomic.Int32
	server := chunkedServer(payload, &full)
	defer server.Close()
	root := t.TempDir()
	writeV2Config(t, root, server.URL+"/stream.zip", hex.EncodeToString(digest[:]))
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
	info, err := resolveResource(context.Background(), params, core, policy)
	if err != nil || info.Size != -1 {
		t.Fatalf("size probe: %+v %v", info, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	_, err = runDownloadTask(ctx, root, params, core, policy, "", func(done, _ int64) {
		if done > 8192 {
			cancel()
		}
	}, nil)
	if err == nil {
		t.Fatal("stream cancellation ignored")
	}
	parts, _ := filepath.Glob(filepath.Join(root, "download", "temp", "task_*", "part_00.part"))
	if len(parts) == 0 {
		t.Fatal("partial stream not retained")
	}
	result, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Size != int64(len(payload)) || result.SHA256 != hex.EncodeToString(digest[:]) || !result.ExpectedHashMatched || full.Load() < 2 {
		t.Fatalf("stream result: %+v full requests=%d", result, full.Load())
	}
	data, err := os.ReadFile(result.Path)
	if err != nil || !bytes.Equal(data, payload) {
		t.Fatalf("stream bytes: %v", err)
	}
	parts, _ = filepath.Glob(filepath.Join(root, "download", "temp", "task_*", "part_00.part"))
	if len(parts) != 0 {
		t.Fatal("stream temp not cleaned")
	}
}

func TestV21UnknownLengthLimitAndHashMismatch(t *testing.T) {
	for _, test := range []struct {
		name    string
		payload []byte
		hash    string
		want    string
	}{
		{"limit", bytes.Repeat([]byte("x"), 2*1024*1024), strings.Repeat("a", 64), "exceeds"},
		{"hash", []byte("wrong hash"), strings.Repeat("b", 64), "SHA-256 mismatch"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var count atomic.Int32
			server := chunkedServer(test.payload, &count)
			defer server.Close()
			root := t.TempDir()
			writeV2Config(t, root, server.URL+"/stream.zip", test.hash)
			user, core, err := loadConfig(root)
			if err != nil {
				t.Fatal(err)
			}
			section(core, "download")["max_file_size_mb"] = float64(1)
			policy, _ := parsePolicy(core)
			params, _ := resolveParams(user, nil, policy)
			_, err = runDownloadTask(context.Background(), root, params, core, policy, "", nil, nil)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("expected %s, got %v", test.want, err)
			}
			if _, err := os.Stat(filepath.Join(root, "download", "stream.zip")); !os.IsNotExist(err) {
				t.Fatalf("unsafe output published: %v", err)
			}
		})
	}
}
