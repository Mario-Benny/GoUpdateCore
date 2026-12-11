package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var runtimeLogMu sync.Mutex

func logRuntime(root, event, code string) {
	runtimeLogMu.Lock()
	defer runtimeLogMu.Unlock()
	dir := filepath.Join(root, "logs")
	if e := os.MkdirAll(dir, 0700); e != nil {
		return
	}
	path := filepath.Join(dir, "runtime.jsonl")
	if info, e := os.Stat(path); e == nil && info.Size() > 1024*1024 {
		_ = os.Rename(path, path+".1")
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return
	}
	defer f.Close()
	b, _ := json.Marshal(map[string]any{"time": time.Now().UTC().Format(time.RFC3339), "event": event, "code": code})
	f.Write(append(b, '\n'))
}
func logTask(root, id, event, code string) {
	runtimeLogMu.Lock()
	defer runtimeLogMu.Unlock()
	if len(id) != 32 {
		return
	}
	dir := filepath.Join(root, "logs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return
	}
	path := filepath.Join(dir, "task_"+id+".jsonl")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer file.Close()
	record, _ := json.Marshal(map[string]any{"time": time.Now().UTC().Format(time.RFC3339), "event": event, "code": code})
	_, _ = file.Write(append(record, '\n'))
}
