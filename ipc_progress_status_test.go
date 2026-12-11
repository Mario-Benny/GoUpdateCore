package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type localAssetTransport struct {
	base   http.RoundTripper
	target *url.URL
}

func (t localAssetTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	copy := r.Clone(r.Context())
	u := *r.URL
	u.Scheme = t.target.Scheme
	u.Host = t.target.Host
	copy.URL = &u
	copy.Host = t.target.Host
	return t.base.RoundTrip(copy)
}

func TestIPCProgressStatusLifecycle(t *testing.T) {
	for _, mode := range []string{"completed", "failed", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			payload := bytes.Repeat([]byte("test"), 4096)
			sum := sha256.Sum256(payload)
			started := make(chan struct{}, 1)
			var fullRequests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("ETag", `"stable"`)
				if r.Method == "HEAD" {
					w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
					return
				}
				if r.Header.Get("Range") == "bytes=0-0" {
					w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(payload)))
					w.WriteHeader(206)
					w.Write(payload[:1])
					return
				}
				count := fullRequests.Add(1)
				if mode == "failed" || mode == "completed" && count == 1 {
					w.WriteHeader(500)
					return
				}
				if mode == "cancelled" {
					w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
					w.Write(payload[:64])
					w.(http.Flusher).Flush()
					started <- struct{}{}
					<-r.Context().Done()
					return
				}
				w.Write(payload)
			}))
			defer server.Close()
			target, _ := url.Parse(server.URL)
			transport := http.DefaultTransport.(*http.Transport).Clone()
			transport.Proxy = nil
			factory := func(map[string]any, []any) (*http.Client, error) {
				return &http.Client{Transport: localAssetTransport{base: transport, target: target}}, nil
			}
			oldMetadata, oldDownload := metadataClientFactory, downloadClientFactory
			metadataClientFactory = factory
			downloadClientFactory = factory
			defer func() {
				metadataClientFactory = oldMetadata
				downloadClientFactory = oldDownload
				transport.CloseIdleConnections()
			}()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode == "cancelled" {
				go func() {
					select {
					case <-started:
						time.Sleep(20 * time.Millisecond)
						cancel()
					case <-ctx.Done():
					}
				}()
			}
			var output bytes.Buffer
			id := strings.Repeat("a", 32)
			s := &ipcServer{root: root, out: &output, tasks: map[string]*ipcTask{id: {Status: "running", Cancel: cancel}}}
			policy := corePolicy{Hosts: []any{"example.com"}, HTTPS: true, SHARequired: true, VerifyETag: true, MaxSize: 1024 * 1024, ClearTemp: true, ClearState: true, Retries: 0}
			if mode == "completed" {
				policy.Retries = 1
			}
			params := taskParams{URL: "https://example.com/setup.exe", Threads: 1, ExpectedSHA256: hex.EncodeToString(sum[:])}
			s.wg.Add(1)
			s.task(ctx, id, "download", params, map[string]any{}, policy)
			var statuses []string
			var finished string
			for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
				var record map[string]any
				if err := json.Unmarshal([]byte(line), &record); err != nil {
					t.Fatal(err)
				}
				if record["event"] == "progress" {
					data := record["data"].(map[string]any)
					statuses = append(statuses, data["status"].(string))
					if _, ok := data["downloaded_bytes"].(float64); !ok {
						t.Fatal("missing byte count")
					}
				}
				if record["event"] == "task_finished" {
					finished = record["data"].(map[string]any)["status"].(string)
				}
			}
			if len(statuses) == 0 || statuses[0] != "download_started" || statuses[len(statuses)-1] != "download_"+mode || finished != mode {
				t.Fatalf("statuses=%v finished=%s", statuses, finished)
			}
			if mode == "completed" {
				for _, required := range []string{"download_retrying", "download_merging", "download_verifying"} {
					if !containsStatus(statuses, required) {
						t.Errorf("missing %s", required)
					}
				}
			}
		})
	}
}
func containsStatus(statuses []string, want string) bool {
	for _, status := range statuses {
		if status == want {
			return true
		}
	}
	return false
}
