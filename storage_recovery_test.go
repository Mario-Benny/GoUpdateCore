package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCorruptStateQuarantined(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "download")
	os.Mkdir(dir, 0700)
	path := filepath.Join(dir, "state.json")
	os.WriteFile(path, []byte("{broken"), 0600)
	if e := updateState(root, map[string]any{"status": "idle"}); e != nil {
		t.Fatal(e)
	}
	matches, e := filepath.Glob(path + ".corrupt.*")
	if e != nil || len(matches) != 1 {
		t.Fatalf("quarantine: %v %v", matches, e)
	}
	s, e := readDownloadState(root)
	if e != nil || s["status"] != "idle" {
		t.Fatalf("recovery: %+v %v", s, e)
	}
}
