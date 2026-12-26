package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestV2HTTPPolicyAndEveryRedirectHop(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://localhost/escape.zip", http.StatusFound)
	}))
	defer server.Close()
	hosts := []any{"127.0.0.1"}
	if err := safeURLPolicy(server.URL+"/resource.zip", hosts, true, true); err == nil {
		t.Fatal("HTTPS policy accepted HTTP")
	}
	if err := safeURLPolicy(server.URL+"/resource.zip", hosts, false, false); err == nil {
		t.Fatal("private host accepted without opt-in")
	}
	if err := safeURLPolicy(server.URL+"/resource.zip", hosts, false, true); err != nil {
		t.Fatal(err)
	}
	if err := safeURLPolicy("ftp://example.com/file.zip", []any{"example.com"}, false); err == nil {
		t.Fatal("non-HTTP scheme accepted")
	}
	core := map[string]any{"security": map[string]any{"require_https": false, "allow_private_hosts": true}, "network": map[string]any{"proxy_mode": "direct"}}
	client, err := secureClient(core, hosts)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(context.Background(), "GET", server.URL+"/resource.zip", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(req)
	if response != nil {
		response.Body.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "host not allowed") {
		t.Fatalf("redirect escaped allowlist: %v", err)
	}
}

func TestV2ResolvedPrivateAddressFilter(t *testing.T) {
	for _, value := range []string{"127.0.0.1", "10.1.2.3", "192.168.1.1", "::1", "fe80::1"} {
		if !blockedIP(net.ParseIP(value)) {
			t.Fatalf("accepted private address %s", value)
		}
	}
	for _, value := range []string{"8.8.8.8", "2606:4700:4700::1111"} {
		if blockedIP(net.ParseIP(value)) {
			t.Fatalf("rejected public address %s", value)
		}
	}
}
