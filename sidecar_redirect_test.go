package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAutoSHA256SidecarFollowsAllowedRedirect(t *testing.T) {
	hash := strings.Repeat("a", 64)
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, hash+"  blob.bin\n")
	}))
	defer cdn.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".sha256") {
			http.Redirect(w, r, cdn.URL+"/asset.sha256", http.StatusFound)
			return
		}
		w.Header().Set("Content-Length", "5")
	}))
	defer origin.Close()

	core := map[string]any{
		"security": map[string]any{"auto_sha256": true, "require_https": false, "require_sha256": true, "allow_private_hosts": true, "allowed_hosts": []any{"127.0.0.1"}},
		"network":  map[string]any{"proxy_mode": "direct"},
	}
	p, err := parsePolicy(core)
	if err != nil {
		t.Fatal(err)
	}
	params := taskParams{URL: origin.URL + "/blob.bin"}
	info, err := resolveResource(context.Background(), params, core, p)
	if err != nil || info.ExpectedSHA256 != hash || info.HashSource != "sidecar" {
		t.Fatalf("sidecar redirect failed: %+v %v", info, err)
	}

	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://localhost:9/asset.sha256", http.StatusFound)
	}))
	defer blocked.Close()
	params.URL = blocked.URL + "/blob.bin"
	if _, err := resolveResource(context.Background(), params, core, p); err == nil {
		t.Fatal("sidecar redirect to disallowed host accepted")
	}
}
