package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestV2ManifestSignatureSwitch(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{"release_notes": "hello", "schema_version": 1, "version": "1.2.3", "installer": map[string]any{
		"name": "asset.zip", "url": "https://example.com/asset.zip", "size": 5, "sha256": strings.Repeat("a", 64)}}
	canonical, err := canonicalManifest(doc)
	if err != nil {
		t.Fatal(err)
	}
	doc["signature"] = map[string]any{"algorithm": "ed25519", "key_id": "test", "value": base64.StdEncoding.EncodeToString(ed25519.Sign(priv, canonical))}
	payload, _ := json.Marshal(doc)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(payload) }))
	defer server.Close()
	target, _ := url.Parse(server.URL)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	previous := metadataClientFactory
	metadataClientFactory = func(map[string]any, []any) (*http.Client, error) {
		return &http.Client{Transport: localAssetTransport{base: transport, target: target}}, nil
	}
	defer func() { metadataClientFactory = previous; transport.CloseIdleConnections() }()
	policy := corePolicy{Hosts: []any{"example.com"}, HTTPS: true, SHARequired: true, SignatureRequired: true, MaxSize: 1024}
	core := map[string]any{"security": map[string]any{"trusted_manifest_keys": map[string]any{"test": base64.StdEncoding.EncodeToString(pub)}}}
	params := taskParams{ManifestURL: "https://example.com/manifest.json"}
	info, err := resolveManifest(context.Background(), params, core, policy)
	if err != nil || info.Source != "manifest" || info.Name != "asset.zip" || info.Key != "test" || !info.Signed || !info.Release.Verified || info.Release.Notes != "hello" {
		t.Fatalf("signed manifest=%+v %v", info, err)
	}
	section(doc, "installer")["size"] = 6
	payload, _ = json.Marshal(doc)
	if _, err = resolveManifest(context.Background(), params, core, policy); err == nil || !strings.Contains(err.Error(), "signature invalid") {
		t.Fatalf("tamper accepted: %v", err)
	}
	policy.SignatureRequired = false
	if _, err = resolveManifest(context.Background(), params, core, policy); err == nil {
		t.Fatal("present invalid signature accepted when optional")
	}
	delete(doc, "signature")
	payload, _ = json.Marshal(doc)
	policy.SignatureRequired = true
	if _, err = resolveManifest(context.Background(), params, core, policy); err == nil {
		t.Fatal("unsigned required manifest accepted")
	}
	policy.SignatureRequired = false
	if unsigned, e := resolveManifest(context.Background(), params, core, policy); e != nil || unsigned.Release.Verified || unsigned.Signed {
		t.Fatal("optional unsigned manifest rejected", err)
	}
}
