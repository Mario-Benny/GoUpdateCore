package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPublishMovesVerifiedFile(t *testing.T) {
	root := t.TempDir()
	data := []byte("verified bytes published without hard links")
	sum := sha256.Sum256(data)
	a := asset{Name: "payload.zip", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
	temp := filepath.Join(root, "temp")
	if err := os.Mkdir(temp, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(temp, "verified.tmp")
	if err := os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	final := filepath.Join(root, a.Name)
	if _, err := publishVerified(context.Background(), source, root, a); err != nil {
		t.Fatalf("publish failed: %v", err)
	}
	if _, err := os.Stat(source); !os.IsNotExist(err) {
		t.Fatalf("staged file was not moved: %v", err)
	}
	got, err := os.ReadFile(final)
	if err != nil || string(got) != string(data) {
		t.Fatalf("published content mismatch: %q %v", got, err)
	}
	if err := verifyFile(final, a); err != nil {
		t.Fatal(err)
	}

	// An existing target must never be replaced.
	if err := os.WriteFile(source, []byte("different content"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := publishVerified(context.Background(), source, root, a); !errors.Is(err, errTargetExists) {
		t.Fatalf("existing output was not rejected: %v", err)
	}
	got, err = os.ReadFile(final)
	if err != nil || string(got) != string(data) {
		t.Fatal("existing output corrupted")
	}

	// The source must never be removed on publish failure.
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("source lost on failure: %v", err)
	}
}

func TestPublishPlatformNoOverwrite(t *testing.T) {
	root := t.TempDir()
	data := []byte("atomic publish primitive")
	tmp := filepath.Join(root, "staged.tmp")
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		t.Fatal(err)
	}
	final := filepath.Join(root, "final.bin")
	if err := publishMove(tmp, final); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatalf("temp file still exists: %v", err)
	}
	got, err := os.ReadFile(final)
	if err != nil || string(got) != string(data) {
		t.Fatalf("atomic move content mismatch: %q %v", got, err)
	}
	if err := os.WriteFile(tmp, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishMove(tmp, final); !errors.Is(err, errTargetExists) {
		t.Fatalf("atomic move replaced existing target: %v", err)
	}
	got, err = os.ReadFile(final)
	if err != nil || string(got) != string(data) {
		t.Fatal("existing target corrupted by second publishMove")
	}
}
