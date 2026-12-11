package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestIPCTaskPanicBecomesFailure(t *testing.T) {
	var out bytes.Buffer
	s := &ipcServer{out: &out, tasks: map[string]*ipcTask{"a": {Status: "running"}}}
	s.guardTask("a", func() { panic("sensitive-token") })
	if s.tasks["a"].Status != "failed" {
		t.Fatal("task did not fail")
	}
	if strings.Contains(out.String(), "sensitive-token") || !strings.Contains(out.String(), "internal task error") {
		t.Fatal("panic details leaked or failure missing")
	}
}
func TestIPCHistoryBounded(t *testing.T) {
	s := &ipcServer{tasks: map[string]*ipcTask{}}
	for i := 0; i < 150; i++ {
		id := string(rune(1000 + i))
		s.tasks[id] = &ipcTask{Status: "completed", FinishedAt: int64(i)}
	}
	s.tasks["active"] = &ipcTask{Status: "running"}
	s.cleanupTasksLocked()
	if len(s.tasks) != 101 {
		t.Fatalf("unexpected task count: %d", len(s.tasks))
	}
	if s.tasks["active"] == nil {
		t.Fatal("required task pruned")
	}
}
