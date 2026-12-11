package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCheckContextCancellation(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(started); <-r.Context().Done() }))
	defer server.Close()
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "data"), 0700)
	user := map[string]any{"schema_version": 1, "update_source": map[string]any{"provider": "manifest", "manifest_url": "https://example.com/update.json"}}
	core := map[string]any{"schema_version": 1, "security": map[string]any{"require_https": true, "require_sha256": true, "allowed_hosts": []string{"example.com"}}, "network": map[string]any{"proxy_mode": "direct"}}
	for name, v := range map[string]any{"userdata.json": user, "coredata.json": core} {
		b, _ := json.Marshal(v)
		os.WriteFile(filepath.Join(root, "data", name), b, 0600)
	}
	previous := http.DefaultTransport
	transport := previous.(*http.Transport).Clone()
	transport.Proxy = nil
	previousFactory := metadataClientFactory
	metadataClientFactory = func(core map[string]any, hosts []any) (*http.Client, error) {
		return &http.Client{Transport: transport, Timeout: 30 * time.Second}, nil
	}
	defer func() { metadataClientFactory = previousFactory }()
	transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	http.DefaultTransport = transport
	defer func() { http.DefaultTransport = previous; transport.CloseIdleConnections() }()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, e := resolveResource(ctx, taskParams{URL: "https://example.com/update.zip"}, core, corePolicy{Hosts: []any{"example.com"}, HTTPS: true, MaxSize: 1024 * 1024})
		done <- e
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("check did not reach server")
	}
	start := time.Now()
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatalf("unexpected error: %v", e)
		}
		if time.Since(start) > 2*time.Second {
			t.Fatal("cancellation too slow")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("check did not cancel")
	}
}
