package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLogGlobalRetention(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "logs")
	if err := safeDir(dir); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	write := func(name, body string, when time.Time) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(strings.Join(columns, ",")+"\n"+body), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// Three inactive sessions, oldest first, plus one unrelated file.
	first := write("core_"+strings.Repeat("1", 32)+"_runtime.csv", strings.Repeat("a", 40), old)
	second := write("core_"+strings.Repeat("2", 32)+"_runtime.csv", strings.Repeat("b", 40), old.Add(time.Minute))
	active := write("core_"+strings.Repeat("3", 32)+"_runtime.csv", strings.Repeat("c", 40), time.Now())
	foreign := write("vendor-audit.txt", "keep", old)
	activeLogs.Store(active, struct{}{})
	defer activeLogs.Delete(active)

	p := defaultLog()
	p.TotalBytes = 100 + 2*int64(len(strings.Join(columns, ","))+1)
	if exceeded := enforceLogTotal(root, p); exceeded {
		t.Fatal("active logs alone do not exceed 100 bytes")
	}
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatal("oldest inactive log was not removed")
	}
	if _, err := os.Stat(second); err != nil {
		t.Fatal("newer inactive log removed too early:", err)
	}
	if _, err := os.Stat(active); err != nil {
		t.Fatal("active log was removed:", err)
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Fatal("unrelated file was removed:", err)
	}
	p.TotalBytes = 10
	if exceeded := enforceLogTotal(root, p); !exceeded {
		t.Fatal("active overflow not reported")
	}
	if _, err := os.Stat(active); err != nil {
		t.Fatal("active log must never be deleted:", err)
	}
}

func TestLogUrgentPriorityAndLossNotice(t *testing.T) {
	for _, e := range []string{"download_completed", "download_failed", "download_cancelled", "download_paused", "shutdown", "host_lost", "publish_completed"} {
		if !urgentLog("INFO", e) {
			t.Fatal("terminal event not urgent:", e)
		}
	}
	if !urgentLog("FATAL", "internal_panic") || !urgentLog("ERROR", "cli_error") {
		t.Fatal("severe level not urgent")
	}
	if urgentLog("INFO", "download_progress") || urgentLog("DEBUG", "network_request") {
		t.Fatal("routine event marked urgent")
	}

	flushLogs()
	root := t.TempDir()
	id := strings.Repeat("d", 32)
	dropped.Store(3)
	tr := trace{root: root, id: id, p: defaultLog()}
	tr.emit("INFO", "download_started", "", nil)
	flushLogs()
	if got := dropped.Load(); got != 0 {
		t.Fatalf("loss counter not cleared after recovery: %d", got)
	}
	data, err := os.ReadFile(filepath.Join(root, "logs", logName(id)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "log_diagnostics_lost") || !strings.Contains(string(data), "dropped 3 diagnostic records") {
		t.Fatalf("missing loss notice: %s", data)
	}
}

func TestLivePeerAndForeignCSV(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "logs")
	if e := safeDir(dir); e != nil {
		t.Fatal(e)
	}
	peer := filepath.Join(dir, fmt.Sprintf("core_%08x%s_runtime.csv", os.Getpid(), strings.Repeat("e", 24)))
	foreign := filepath.Join(dir, "core_"+strings.Repeat("f", 32)+"_runtime.csv")
	if e := os.WriteFile(peer, []byte(strings.Join(columns, ",")+"\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(foreign, []byte("unrelated"), 0600); e != nil {
		t.Fatal(e)
	}
	p := defaultLog()
	p.TotalBytes = 1
	if !enforceLogTotal(root, p) {
		t.Fatal("live peer not protected")
	}
	for _, file := range []string{peer, foreign} {
		if _, e := os.Stat(file); e != nil {
			t.Fatal(e)
		}
	}
}
func TestDiagnosticWriteRecovery(t *testing.T) {
	flushLogs()
	root := t.TempDir()
	dir := filepath.Join(root, "logs")
	if e := os.WriteFile(dir, nil, 0600); e != nil {
		t.Fatal(e)
	}
	tr := trace{root: root, p: defaultLog()}
	tr.emit("ERROR", "cli_error", "FileError", nil)
	flushLogs()
	if writeFailures.Load() == 0 {
		t.Fatal("missing write failure")
	}
	if e := os.Remove(dir); e != nil {
		t.Fatal(e)
	}
	tr.emit("INFO", "core_started", "", nil)
	flushLogs()
	data, e := os.ReadFile(filepath.Join(dir, logName("")))
	if e != nil || !strings.Contains(string(data), "write failures") || writeFailures.Load() != 0 {
		t.Fatal(e, string(data))
	}
}
