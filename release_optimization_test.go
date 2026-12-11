package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPublishVerifiedLinkAndFallback(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "verified.tmp")
	data := []byte("verified release bytes")
	if err := os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	a := asset{Name: "asset.zip", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
	old := publishLink
	linkCalls := 0
	publishLink = func(src, dst string) error { linkCalls++; return os.Link(src, dst) }
	defer func() { publishLink = old }()
	linked := filepath.Join(root, "linked.zip")
	if err := publishVerified(source, linked, a); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(source); !os.IsNotExist(err) {
		t.Fatal("cache link was not unlinked")
	}
	if linkCalls != 1 {
		t.Fatalf("hard-link attempts: %d", linkCalls)
	}
	if err := publishVerified(source, linked, a); err == nil {
		t.Fatal("existing output overwritten")
	}
	if err := os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	first, _ := os.Stat(source)
	publishLink = func(_, _ string) error { return errors.New("hard links unavailable") }
	copied := filepath.Join(root, "copied.zip")
	if err := publishVerified(source, copied, a); err != nil {
		t.Fatal(err)
	}
	third, _ := os.Stat(copied)
	if os.SameFile(first, third) {
		t.Fatal("fallback did not copy")
	}
	if err := publishVerified(source, filepath.Join(root, "missing", "failed.zip"), a); err == nil {
		t.Fatal("publish into missing directory succeeded")
	}
	if _, err := os.Stat(filepath.Join(root, "missing", "failed.zip")); !os.IsNotExist(err) {
		t.Fatalf("failed output left behind: %v", err)
	}
	bad := a
	bad.SHA256 = hex.EncodeToString(make([]byte, 32))
	badFinal := filepath.Join(root, "bad.zip")
	if err := publishVerified(source, badFinal, bad); err == nil {
		t.Fatal("verified source contract violated in fallback")
	}
	if _, err := os.Stat(badFinal); !os.IsNotExist(err) {
		t.Fatalf("invalid final left behind: %v", err)
	}
	publishLink = old
	linkedBad := filepath.Join(root, "linked-bad.zip")
	if err := publishVerified(source, linkedBad, bad); err == nil {
		t.Fatal("linked output with wrong hash accepted")
	}
	if _, err := os.Stat(linkedBad); !os.IsNotExist(err) {
		t.Fatalf("bad hard link left behind: %v", err)
	}
	publishRemove = func(string) error { return errors.New("cleanup denied") }
	defer func() { publishRemove = os.Remove }()
	cleanupFinal := filepath.Join(root, "cleanup-failed.zip")
	if err := publishVerified(source, cleanupFinal, a); err == nil {
		t.Fatal("cache unlink failure ignored")
	}
	if _, err := os.Stat(cleanupFinal); !os.IsNotExist(err) {
		t.Fatalf("failed publish left final: %v", err)
	}
}

func TestRetryDelayBound(t *testing.T) {
	if retryDelay(0) != time.Second || retryDelay(6) != 60*time.Second || retryDelay(9) != 60*time.Second {
		t.Fatal("retry backoff bound")
	}
}

func TestIPCProgressThrottleKeepsStagesAndFinal(t *testing.T) {
	var out bytes.Buffer
	s := &ipcServer{out: &out}
	for i := int64(1); i < 100; i++ {
		s.progress("task", "download_progress", i, 100)
	}
	s.progress("task", "download_verifying", 99, 100)
	s.progress("task", "download_progress", 100, 100)
	s.progress("task", "download_completed", 100, 100)
	if got := bytes.Count(out.Bytes(), []byte(`"event":"progress"`)); got != 4 {
		t.Fatalf("got %d progress events", got)
	}
}
