package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
)

func TestManifestSignatureVector(t *testing.T) {
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	doc := map[string]any{"schema_version": float64(1), "version": "1.2.3", "channel": "稳定<&>", "installer": map[string]any{"name": "示例.exe", "size": float64(5)}}
	b, e := canonicalManifest(doc)
	if e != nil {
		t.Fatal(e)
	}
	sig := ed25519.Sign(priv, b)
	if !ed25519.Verify(pub, b, sig) {
		t.Fatal("signature verification failed")
	}
	doc["version"] = "1.2.4"
	changed, _ := canonicalManifest(doc)
	if ed25519.Verify(pub, changed, sig) {
		t.Fatal("accepted modified manifest")
	}
}
func TestVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{{"v1.2.3", "1.2.2", true}, {"1.2.3", "1.2.3", false}, {"1.2.2", "1.2.3", false}}
	for _, c := range cases {
		got, e := isNewer(c.a, c.b)
		if e != nil || got != c.want {
			t.Fatalf("%v %v: %v %v", c.a, c.b, got, e)
		}
	}
}
func TestProxyModes(t *testing.T) {
	if p, e := proxyFunction(map[string]any{"network": map[string]any{"proxy_mode": "direct"}}); e != nil || p != nil {
		t.Fatal(e)
	}
	if p, e := proxyFunction(map[string]any{"network": map[string]any{"proxy_mode": "custom", "proxy_url": "http://127.0.0.1:7890"}}); e != nil || p == nil {
		t.Fatal(e)
	}
	if _, e := proxyFunction(map[string]any{"network": map[string]any{"proxy_mode": "custom", "proxy_url": "bad"}}); e == nil {
		t.Fatal("accepted invalid proxy")
	}
}
