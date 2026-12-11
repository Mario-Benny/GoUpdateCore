package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestStateChild(t *testing.T) {
	if os.Getenv("GOUPDATE_STATE_CHILD") != "1" {
		return
	}
	root := os.Getenv("GOUPDATE_STATE_ROOT")
	mode := os.Getenv("GOUPDATE_STATE_MODE")
	if mode == "hold" {
		e := withStateLock(root, func() error {
			os.WriteFile(filepath.Join(root, "locked"), []byte("yes"), 0600)
			time.Sleep(8 * time.Second)
			return nil
		})
		if e != nil {
			t.Fatal(e)
		}
		return
	}
	if e := updateState(root, map[string]any{mode: "value"}); e != nil {
		t.Fatal(e)
	}
}
func TestStateTwoProcesses(t *testing.T) {
	root := t.TempDir()
	run := func(mode string) *exec.Cmd {
		cmd := exec.Command(os.Args[0], "-test.run=^TestStateChild$")
		cmd.Env = append(os.Environ(), "GOUPDATE_STATE_CHILD=1", "GOUPDATE_STATE_ROOT="+root, "GOUPDATE_STATE_MODE="+mode)
		return cmd
	}
	a, b := run("field_a"), run("field_b")
	if e := a.Start(); e != nil {
		t.Fatal(e)
	}
	if e := b.Start(); e != nil {
		t.Fatal(e)
	}
	if e := a.Wait(); e != nil {
		t.Fatal(e)
	}
	if e := b.Wait(); e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(filepath.Join(root, "download", "state.json"))
	if e != nil {
		t.Fatal(e)
	}
	var state map[string]any
	if e = json.Unmarshal(raw, &state); e != nil {
		t.Fatal(e)
	}
	if state["field_a"] != "value" || state["field_b"] != "value" {
		t.Fatalf("lost merge: %s", raw)
	}
}
func TestStateLockReleasedAfterKilledProcess(t *testing.T) {
	root := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestStateChild$")
	cmd.Env = append(os.Environ(), "GOUPDATE_STATE_CHILD=1", "GOUPDATE_STATE_ROOT="+root, "GOUPDATE_STATE_MODE=hold")
	if e := cmd.Start(); e != nil {
		t.Fatal(e)
	}
	defer cmd.Process.Kill()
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
	cmd.Process.Kill()
	cmd.Wait()
	if e := updateState(root, map[string]any{"recovered": true}); e != nil {
		t.Fatal(e)
	}
}
