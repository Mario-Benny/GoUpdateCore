package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateRejectsMissingHostsWithoutPanic(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "data"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "data", "userdata.json"), []byte(`{"schema_version":2,"defaults":{"url":"https://example.com/file.zip"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "data", "coredata.json"), []byte(`{"schema_version":2,"security":{"require_https":true,"allowed_hosts":[]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := validateDetailed(root); err == nil || !strings.Contains(err.Error(), "host not allowed") {
		t.Fatalf("unexpected error: %v", err)
	}
}
func TestSafeURL(t *testing.T) {
	hosts := []any{"github.com"}
	for _, v := range []string{"http://github.com/x", "https://127.0.0.1/x", "https://evil.example/x", "https://user:pass@github.com/x"} {
		if safeURL(v, hosts) == nil {
			t.Errorf("accepted %q", v)
		}
	}
	if err := safeURL("https://github.com/a.exe", hosts); err != nil {
		t.Fatal(err)
	}
}

func TestReorderFlagsSupportsEqualsAfterCommand(t *testing.T) {
	got := reorderFlags([]string{"download", "--url=https://example.com/file.zip", "--threads=16", "--data-root", `C:\work dir`, "--dry-run=true"})
	want := []string{"--url=https://example.com/file.zip", "--threads=16", "--data-root", `C:\work dir`, "--dry-run=true", "download"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("flags: %q", got)
	}
}
