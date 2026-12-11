package main

import (
	"bytes"
	"testing"
)

func TestPythonManifestCanonicalVector(t *testing.T) {
	m := map[string]any{"schema_version": float64(1), "version": "1.2.3", "channel": "稳定<&>", "installer": map[string]any{"name": "示例.exe", "size": float64(5), "sha256": "abc"}, "signature": map[string]any{"algorithm": "ed25519"}}
	got, e := canonicalManifest(m)
	if e != nil {
		t.Fatal(e)
	}
	want := []byte(`{"channel":"稳定<&>","installer":{"name":"示例.exe","sha256":"abc","size":5},"schema_version":1,"version":"1.2.3"}`)
	if !bytes.Equal(got, want) {
		t.Fatalf("got %s\nwant %s", got, want)
	}
}
