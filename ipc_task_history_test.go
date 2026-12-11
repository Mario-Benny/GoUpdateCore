package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestIPCHistoryBoundedWithoutDeletingResults(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "completed.zip")
	if err := os.WriteFile(file, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	server := &ipcServer{tasks: map[string]*ipcTask{}}
	for i := 0; i < 220; i++ {
		server.tasks[fmt.Sprintf("done%03d", i)] = &ipcTask{Status: "completed", FinishedAt: int64(i), Result: downloadResult{Path: file}}
	}
	for i := 0; i < 40; i++ {
		server.tasks[fmt.Sprintf("failed%03d", i)] = &ipcTask{Status: "failed", FinishedAt: int64(i)}
	}
	server.tasks["running"] = &ipcTask{Status: "running"}
	server.tasks["cancelling"] = &ipcTask{Status: "cancelling"}
	server.cleanupTasksLocked()
	if got := len(server.tasks); got != maxTaskHistory+2 {
		t.Fatalf("history count %d", got)
	}
	if server.tasks["running"] == nil || server.tasks["cancelling"] == nil {
		t.Fatal("active task pruned")
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal("completed resource deleted", err)
	}
}
