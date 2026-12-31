package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestV2CleanDryRunNormalAndAll(t *testing.T) {
	root := t.TempDir()
	if _, err := initConfig(root); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(root, "download")
	temp := filepath.Join(cache, "temp")
	valid := filepath.Join(temp, "task_0123456789abcdef")
	bad := filepath.Join(temp, "task_aaaaaaaaaaaaaaaa")
	if err := os.Mkdir(valid, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(bad, 0700); err != nil {
		t.Fatal(err)
	}
	a := asset{Name: "safe.zip", URL: "https://example.com/safe.zip", Size: 10, SHA256: strings.Repeat("a", 64)}
	if err := atomicJSON(filepath.Join(valid, "resume.json"), resumeState{Schema: 1, Asset: a, ETag: `"stable"`, Threads: 1}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(valid, "part_00.part"), []byte("12345"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "resume.json"), []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	finished := filepath.Join(cache, "safe.zip")
	if err := os.WriteFile(finished, []byte("completed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := updateState(root, map[string]any{"status": "completed"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "logs"), 0700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(root, "logs", "runtime.jsonl")
	if err := os.WriteFile(log, []byte("log"), 0600); err != nil {
		t.Fatal(err)
	}
	dry, err := runClean(root, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if !dry.DryRun || dry.Bytes == 0 || len(dry.Paths) != 2 {
		t.Fatalf("dry run=%+v", dry)
	}
	if _, err := os.Stat(bad); err != nil {
		t.Fatal("dry run deleted cache", err)
	}
	normal, err := runClean(root, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(normal.Paths) != 2 {
		t.Fatalf("normal=%+v", normal)
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Fatal("corrupt cache retained", err)
	}
	if _, err := os.Stat(valid); err != nil {
		t.Fatal("valid resume removed", err)
	}
	all, err := runClean(root, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Paths) != 1 {
		t.Fatalf("all=%+v", all)
	}
	for _, path := range []string{valid} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("cache retained %s: %v", path, err)
		}
	}
	for _, path := range []string{log, finished, filepath.Join(root, "data", "userdata.json"), filepath.Join(root, "data", "coredata.json")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("user file removed %s: %v", path, err)
		}
	}
}
func TestV2CleanRefusesActiveGlobalLock(t *testing.T) {
	root := t.TempDir()
	if _, err := initConfig(root); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "download", ".download.lock")
	err := withTryFileLock(path, func() error {
		_, err := runClean(root, true, false)
		if !errors.Is(err, errBusy) {
			t.Fatalf("clean did not return busy: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
