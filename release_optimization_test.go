package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPublishVerifiedFailurePaths(t *testing.T) {
	root := t.TempDir()
	data := []byte("verified release bytes")
	sum := sha256.Sum256(data)
	a := asset{Name: "asset.zip", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
	temp := filepath.Join(root, "temp")
	if err := os.Mkdir(temp, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(temp, "verified.tmp")
	if err := os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	// Missing destination directory and symlinked directory are rejected.
	if _, err := publishVerified(context.Background(), source, filepath.Join(root, "missing"), a); !errors.Is(err, errFile) {
		t.Fatalf("publish into missing directory: %v", err)
	}
	aliasDir := filepath.Join(root, "alias-dir")
	if err := os.Symlink(root, aliasDir); err == nil {
		if _, err := publishVerified(context.Background(), source, aliasDir, a); err == nil {
			t.Fatal("publish through symlinked directory succeeded")
		}
	}
	// Wrong digest must never publish and must clean up its temp file.
	bad := a
	bad.SHA256 = hex.EncodeToString(make([]byte, 32))
	bad.Name = "bad.zip"
	badFinal := filepath.Join(root, bad.Name)
	if _, err := publishVerified(context.Background(), source, root, bad); !errors.Is(err, errVerification) {
		t.Fatalf("bad digest accepted: %v", err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatal("invalid staged file was lost", err)
	}
	if _, err := os.Stat(badFinal); !os.IsNotExist(err) {
		t.Fatalf("invalid final left behind: %v", err)
	}
	if entries, err := os.ReadDir(root); err != nil {
		t.Fatal(err)
	} else {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".goupdate-") && strings.HasSuffix(e.Name(), ".tmp") {
				t.Fatalf("temporary publish file left behind: %s", e.Name())
			}
		}
	}
	// A symlink at the final path is rejected before publishing.
	link := filepath.Join(root, "link.zip")
	if err := os.Symlink(source, link); err == nil {
		linked := a
		linked.Name = "link.zip"
		if _, err := publishVerified(context.Background(), source, root, linked); !errors.Is(err, errTargetExists) {
			t.Fatalf("existing symlink target not rejected: %v", err)
		}
	}
	// Valid publish moves the file and leaves no staging path.
	final := filepath.Join(root, a.Name)
	if _, err := publishVerified(context.Background(), source, root, a); err != nil {
		t.Fatalf("publish failed: %v", err)
	}
	if _, err := os.Stat(source); !os.IsNotExist(err) {
		t.Fatalf("staging file survived publish: %v", err)
	}
	if err := verifyFile(final, a); err != nil {
		t.Fatal(err)
	}
}

func TestPublishConcurrentNoOverwrite(t *testing.T) {
	root := t.TempDir()
	data := []byte("concurrent publish payload")
	sum := sha256.Sum256(data)
	a := asset{Name: "same.zip", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
	final := filepath.Join(root, a.Name)
	temp := filepath.Join(root, "temp")
	if err := os.Mkdir(temp, 0700); err != nil {
		t.Fatal(err)
	}
	const n = 6
	results := make(chan error, n)
	for i := 0; i < n; i++ {
		src := filepath.Join(temp, "src-"+string(rune('a'+i))+".tmp")
		if err := os.WriteFile(src, data, 0600); err != nil {
			t.Fatal(err)
		}
		go func(s string) {
			_, err := publishVerified(context.Background(), s, root, a)
			results <- err
		}(src)
	}
	var ok, exists int
	for i := 0; i < n; i++ {
		err := <-results
		switch {
		case err == nil:
			ok++
		case errors.Is(err, errTargetExists):
			exists++
		default:
			t.Fatalf("unexpected publish error: %v", err)
		}
	}
	if ok != 1 || exists != n-1 {
		t.Fatalf("publish winners=%d existing=%d", ok, exists)
	}
	if err := verifyFile(final, a); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".goupdate-") && strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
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
