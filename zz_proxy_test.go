package main

import (
	"net/http"
	"testing"
)

func TestSystemProxySources(t *testing.T) {
	fn, e := systemProxy()
	t.Logf("OS static proxy enabled=%t, probe error=%v", fn != nil, e)
	req, _ := http.NewRequest("GET", "https://example.invalid", nil)
	t.Setenv("HTTPS_PROXY", "socks5://127.0.0.1:12345")
	t.Setenv("NO_PROXY", "*")
	resolver, e := proxyFunction(nil)
	if e != nil || resolver == nil {
		t.Fatal(e)
	}
	proxy, e := resolver(req)
	if e != nil || proxy == nil || proxy.Scheme != "socks5" || proxy.Port() != "12345" {
		t.Fatal("unexpected proxy priority")
	}
}
