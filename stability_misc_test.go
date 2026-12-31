package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRejectUnsafeReleaseTag(t *testing.T) {
	for _, tag := range []string{"../latest", "v1?x=2", "v1#frag", "a/b"} {
		_, e := resolveGitHubRelease(context.Background(), releaseRef{Repository: "owner/repo", Tag: tag}, taskParams{}, map[string]any{}, corePolicy{})
		if e == nil || !strings.Contains(e.Error(), "Release tag") {
			t.Fatalf("tag %q: %v", tag, e)
		}
	}
}
func TestStateLockTimeout(t *testing.T) {
	root := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestStateChild$")
	cmd.Env = append(os.Environ(), "GOUPDATE_STATE_CHILD=1", "GOUPDATE_STATE_ROOT="+root, "GOUPDATE_STATE_MODE=hold")
	if e := cmd.Start(); e != nil {
		t.Fatal(e)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, e := os.Stat(filepath.Join(root, "locked")); e == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("lock not acquired")
		}
		time.Sleep(20 * time.Millisecond)
	}
	start := time.Now()
	e := updateState(root, map[string]any{"other": true})
	if e == nil || !strings.Contains(e.Error(), "timeout") {
		t.Fatalf("expected timeout: %v", e)
	}
	if time.Since(start) > 7*time.Second {
		t.Fatal("lock wait exceeded bound")
	}
}
