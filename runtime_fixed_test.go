package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestFixedRuntimeRejectsRedirectedDirectories(t *testing.T) {
	outside := t.TempDir()
	probe := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(outside, probe); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	for _, name := range []string{"data", "download", filepath.Join("download", "temp"), "logs"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(root, name)); err != nil {
				t.Fatal(err)
			}
			exe := resolveExecutable
			t.Cleanup(func() { resolveExecutable = exe })
			fake := filepath.Join(root, "GoUpdateCore")
			if err := os.WriteFile(fake, nil, 0600); err != nil {
				t.Fatal(err)
			}
			resolveExecutable = func() (string, error) { return fake, nil }
			if _, err := resolveDataRoot(); !errors.Is(err, errFile) {
				t.Fatalf("redirected %s accepted: %v", name, err)
			}
			entries, err := os.ReadDir(outside)
			if err != nil || len(entries) != 0 {
				t.Fatalf("outside directory changed: %v %v", entries, err)
			}
		})
	}
}

func TestFixedRuntimeRejectsPathOverrides(t *testing.T) {
	for _, key := range []string{"destination", "data_root", "download_dir", "temp_dir", "log_dir", "config_dir"} {
		if _, err := resolveParams(nil, map[string]any{key: "outside"}, corePolicy{}); !errors.Is(err, errInput) {
			t.Fatalf("accepted %s: %v", key, err)
		}
	}
	for _, name := range []string{"../escape.zip", "dir/asset", "dir\\asset", "state.json", "STATE.JSON.CORRUPT.123", "temp", ".download.lock", ".state.lock", ".state-123.tmp"} {
		if err := validResourceName(name); !errors.Is(err, errInput) {
			t.Fatalf("accepted filename %s: %v", name, err)
		}
	}
}

func TestFixedDeliverySurvivesCacheCleanupFailure(t *testing.T) {
	root := t.TempDir()
	payload := []byte("completed file with a cleanup warning")
	var count atomic.Int32
	server := rangeServer(t, payload, &count)
	defer server.Close()
	writeV2Config(t, root, server.URL+"/asset.bin", "")
	if err := os.Remove(filepath.Join(root, "download", "temp")); err != nil {
		t.Fatal(err)
	}
	user, core, err := loadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := parsePolicy(core)
	if err != nil {
		t.Fatal(err)
	}
	params, err := resolveParams(user, nil, policy)
	if err != nil {
		t.Fatal(err)
	}
	result, err := runDownloadTask(context.Background(), root, params, core, policy, "", nil, func(phase string, _, _ int64) {
		if phase != "download_verifying" {
			return
		}
		dirs, e := filepath.Glob(filepath.Join(root, "download", "temp", "task_*"))
		if e != nil || len(dirs) != 1 {
			t.Fatalf("unexpected staging directories: %v %v", dirs, e)
		}
		if e = os.WriteFile(filepath.Join(dirs[0], "unexpected"), []byte("keep"), 0600); e != nil {
			t.Fatal(e)
		}
	})
	if err != nil || result.Status != "completed" || len(result.Warnings) != 1 || result.Warnings[0] != "cache_cleanup_failed" {
		t.Fatalf("result=%+v, err=%v", result, err)
	}
	if result.Path != filepath.Join(root, "download", "asset.bin") {
		t.Fatal(result.Path)
	}
	got, err := os.ReadFile(result.Path)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("delivered bytes: %q, %v", got, err)
	}
}
