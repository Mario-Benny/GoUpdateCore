package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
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
func TestResolveDataRoot(t *testing.T) {
	path, err := resolveDataRoot("relative 中文 space")
	if err != nil || !filepath.IsAbs(path) || !strings.HasSuffix(path, "relative 中文 space") {
		t.Fatalf("%q %v", path, err)
	}
	path, err = resolveDataRoot("")
	if err != nil || !filepath.IsAbs(path) || !strings.HasSuffix(path, "GoUpdateCore") {
		t.Fatalf("default %q %v", path, err)
	}
}
