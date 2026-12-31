package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestStartupInitLayoutAndNoOverwrite(t *testing.T) {
	root := filepath.Join(t.TempDir(), "中文 space")
	created, err := initConfig(root)
	if err != nil || len(created) != 2 {
		t.Fatalf("init: %v %v", created, err)
	}
	for _, dir := range []string{"data", "download", filepath.Join("download", "temp")} {
		if info, err := os.Stat(filepath.Join(root, dir)); err != nil || !info.IsDir() {
			t.Fatalf("missing %s: %v", dir, err)
		}
	}
	for _, name := range []string{filepath.Join("download", "state.json"), "logs"} {
		if _, err := os.Stat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Fatalf("init created %s: %v", name, err)
		}
	}
	user := filepath.Join(root, "data", "userdata.json")
	core := filepath.Join(root, "data", "coredata.json")
	firstUser, _ := os.ReadFile(user)
	firstCore, _ := os.ReadFile(core)
	if err = os.Remove(filepath.Join(root, "download", "temp")); err != nil {
		t.Fatal(err)
	}
	if _, err = initConfig(root); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(root, "download", "temp")); err != nil {
		t.Fatal("missing directory not restored", err)
	}
	secondUser, _ := os.ReadFile(user)
	secondCore, _ := os.ReadFile(core)
	if !bytes.Equal(firstUser, secondUser) || !bytes.Equal(firstCore, secondCore) {
		t.Fatal("repeat init overwrote configuration")
	}
	if err = validateDetailed(root); err != nil {
		t.Fatal("empty default URL should be valid", err)
	}
}
func TestFixedExecutableRoot(t *testing.T) {
	base := t.TempDir()
	exeDir := filepath.Join(base, "中文 space")
	if err := os.MkdirAll(exeDir, 0700); err != nil {
		t.Fatal(err)
	}
	fakeExe := filepath.Join(exeDir, "GoUpdateCore.exe")
	if err := os.WriteFile(fakeExe, []byte("stub"), 0600); err != nil {
		t.Fatal(err)
	}
	old := resolveExecutable
	resolveExecutable = func() (string, error) { return fakeExe, nil }
	defer func() { resolveExecutable = old }()

	root, err := executableRoot()
	if err != nil || root != exeDir {
		t.Fatalf("executableRoot=%q err=%v", root, err)
	}
	// The runtime root must not depend on the current working directory.
	other := t.TempDir()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(other); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(wd) }()
	got, err := resolveDataRoot()
	if err != nil || got != exeDir {
		t.Fatalf("resolveDataRoot=%q err=%v", got, err)
	}
	if err := checkWritableRoot(fakeExe); !errors.Is(err, errFile) {
		t.Fatalf("unwritable root accepted: %v", err)
	}
	if err := checkWritableRoot(exeDir); err != nil {
		t.Fatal(err)
	}
}

func TestExecutableRootError(t *testing.T) {
	old := resolveExecutable
	resolveExecutable = func() (string, error) { return "", errors.New("missing executable") }
	defer func() { resolveExecutable = old }()
	if _, err := executableRoot(); !errors.Is(err, errFile) {
		t.Fatalf("expected errFile, got %v", err)
	}
}
