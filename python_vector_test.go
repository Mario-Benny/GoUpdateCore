package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestPythonEd25519Fixture(t *testing.T) {
	input, e := os.ReadFile("validation/python_manifest_fixture.json")
	if e != nil {
		t.Fatal(e)
	}
	var doc map[string]any
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.UseNumber()
	if e = decoder.Decode(&doc); e != nil {
		t.Fatal(e)
	}
	canonical, e := canonicalManifest(doc)
	if e != nil {
		t.Fatal(e)
	}
	want, e := os.ReadFile("validation/python_manifest_canonical.bin")
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(canonical, want) {
		t.Fatalf("canonical differs from Python: %q vs %q", canonical, want)
	}
	sig := section(doc, "signature")
	pub64, e := os.ReadFile("validation/python_manifest_public.b64")
	if e != nil {
		t.Fatal(e)
	}
	pub, e := base64.StdEncoding.DecodeString(strings.TrimSpace(string(pub64)))
	if e != nil {
		t.Fatal(e)
	}
	signature, e := base64.StdEncoding.DecodeString(str(sig, "value"))
	if e != nil {
		t.Fatal(e)
	}
	if !ed25519.Verify(pub, canonical, signature) {
		t.Fatal("Python signature rejected")
	}
}
