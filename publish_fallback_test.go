package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPublishWithoutHardLinkSupport(t *testing.T) {
	root := t.TempDir()
	data := []byte("verified bytes on a filesystem without hard links")
	sum := sha256.Sum256(data)
	a := asset{Name: "payload.zip", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
	source := filepath.Join(root, "merged.tmp")
	if err := os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	oldLink, oldRemove := publishLink, publishRemove
	defer func() { publishLink, publishRemove = oldLink, oldRemove }()
	publishLink = func(string, string) error { return errors.New("hard links unavailable") }
	publishRemove = os.Remove

	dest := filepath.Join(root, "out")
	if err := os.Mkdir(dest, 0700); err != nil {
		t.Fatal(err)
	}
	final := filepath.Join(dest, a.Name)
	if runtime.GOOS != "windows" {
		if err := publishVerified(source, final, a); err == nil {
			t.Fatal("unsafe rename fallback")
		}
		if files, e := os.ReadDir(dest); e != nil || len(files) != 0 {
			t.Fatal(files, e)
		}
		if e := verifyFile(source, a); e != nil {
			t.Fatal(e)
		}
		return
	}
	if err := publishVerified(source, final, a); err != nil {
		t.Fatalf("fallback publish failed: %v", err)
	}
	got, err := os.ReadFile(final)
	if err != nil || string(got) != string(data) {
		t.Fatalf("published content mismatch: %v", err)
	}
	if err := verifyFile(final, a); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dest)
	if err != nil || len(entries) != 1 || entries[0].Name() != a.Name {
		t.Fatalf("unexpected leftover temp files: %v %v", entries, err)
	}

	// An existing target must never be replaced.
	if err := os.WriteFile(source, []byte("different content"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishVerified(source, final, a); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("existing output was overwritten: %v", err)
	}
	got, err = os.ReadFile(final)
	if err != nil || string(got) != string(data) {
		t.Fatal("existing output corrupted")
	}
	entries, err = os.ReadDir(dest)
	if err != nil || len(entries) != 1 {
		t.Fatalf("failed publish left temp files: %v", err)
	}
}
