package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestV2ConfigValidationAndNoDefaultURL(t *testing.T) {
	root := t.TempDir()
	if _, err := initConfig(root); err != nil {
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
	if _, err = resolveResource(context.Background(), params, core, policy); err == nil || !strings.Contains(err.Error(), "URL") {
		t.Fatalf("missing URL error: %v", err)
	}
	user["installer"] = map[string]any{"request_admin": true}
	write := func(value map[string]any) {
		b, _ := json.Marshal(value)
		if err := os.WriteFile(filepath.Join(root, "data", "userdata.json"), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(user)
	if _, _, err = loadConfig(root); err == nil || !strings.Contains(err.Error(), "installer") {
		t.Fatalf("old install setting silently accepted: %v", err)
	}
	delete(user, "installer")
	section(user, "defaults")["expected_sha256"] = "not hex"
	write(user)
	if _, _, err = loadConfig(root); err == nil {
		t.Fatal("invalid digest accepted")
	}
	section(user, "defaults")["expected_sha256"] = ""
	section(user, "defaults")["destination"] = "..\\escape"
	write(user)
	if _, _, err = loadConfig(root); err == nil {
		t.Fatal("escaping destination accepted")
	}
	delete(section(user, "defaults"), "destination")
	write(user)
	if _, _, err = loadConfig(root); err != nil {
		t.Fatal("repaired config rejected", err)
	}
	if err := os.WriteFile(filepath.Join(root, "data", "userdata.json"), []byte("{bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err = loadConfig(root); err == nil || !strings.Contains(err.Error(), "userdata.json") {
		t.Fatalf("bad JSON not diagnosed: %v", err)
	}
}
