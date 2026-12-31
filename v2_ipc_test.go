package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestV2IPCDownloadResultCleanAndNoInstall(t *testing.T) {
	payload := bytes.Repeat([]byte("p"), 8192)
	sum := sha256.Sum256(payload)
	var count atomicCounter
	server := rangeServer(t, payload, &count.value)
	defer server.Close()
	root := t.TempDir()
	writeV2Config(t, root, server.URL+"/asset.zip", hex.EncodeToString(sum[:]))
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	instance := &ipcServer{root: root, in: inR, out: outW}
	done := make(chan struct{})
	go func() { instance.serve(); outW.Close(); close(done) }()
	reader := bufio.NewReader(outR)
	send := func(id, cmd string, params map[string]any) {
		b, _ := json.Marshal(map[string]any{"protocol_version": 4, "type": "request", "request_id": id, "command": cmd, "params": params})
		if _, err := inW.Write(append(b, '\n')); err != nil {
			t.Fatal(err)
		}
	}
	next := func() map[string]any {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		var record map[string]any
		if err = json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("stdout not JSON: %s", line)
		}
		return record
	}
	send("d", "download", nil)
	var id string
	var finished map[string]any
	limit := time.After(15 * time.Second)
	for finished == nil || id == "" {
		select {
		case <-limit:
			t.Fatal("IPC download timed out")
		default:
		}
		rec := next()
		if rec["type"] == "response" && rec["request_id"] == "d" {
			if rec["success"] != true {
				t.Fatalf("download rejected: %+v", rec)
			}
			id = rec["result"].(map[string]any)["task_id"].(string)
		}
		if rec["event"] == "task_finished" {
			finished = rec["data"].(map[string]any)
		}
	}
	result := finished["result"].(map[string]any)
	if finished["status"] != "completed" || result["task_id"] != id || result["sha256"] != hex.EncodeToString(sum[:]) || result["expected_hash_matched"] != true || result["path"] == "" {
		t.Fatalf("finish=%+v", finished)
	}
	if _, err := os.Stat(result["path"].(string)); err != nil {
		t.Fatal(err)
	}
	send("s", "get_status", nil)
	status := next()
	if status["success"] != true {
		t.Fatalf("status=%+v", status)
	}
	tasks := status["result"].(map[string]any)["tasks"].(map[string]any)
	if tasks[id].(map[string]any)["status"] != "completed" {
		t.Fatalf("status lost result: %+v", tasks[id])
	}
	send("c", "clean", map[string]any{"dry_run": true, "all": true})
	clean := next()
	if clean["success"] != true {
		t.Fatalf("clean=%+v", clean)
	}
	send("i", "install", map[string]any{"task_id": id})
	install := next()
	if install["success"] != false {
		t.Fatalf("install entry still exists: %+v", install)
	}
	send("x", "shutdown", nil)
	shutdown := next()
	if shutdown["success"] != true {
		t.Fatalf("shutdown=%+v", shutdown)
	}
	inW.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("serve did not exit")
	}
	if _, err := os.Stat(filepath.Join(root, "data", "userdata.json")); err != nil {
		t.Fatal(err)
	}
}

type atomicCounter struct{ value atomic.Int32 }
