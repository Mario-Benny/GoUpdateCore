package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestIPCContinuesAfterInvalidTaskID(t *testing.T) {
	input := `{"protocol_version":2,"type":"request","request_id":"1","command":"cancel","params":{"task_id":123}}` + "\n" + `{"protocol_version":2,"type":"request","request_id":"2","command":"get_version","params":{}}` + "\n"
	var out bytes.Buffer
	(&ipcServer{root: t.TempDir(), in: strings.NewReader(input), out: &out}).serve()
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines=%d: %s", len(lines), out.String())
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &v); err != nil || v["success"] != true {
		t.Fatalf("second request failed: %s", lines[1])
	}
}

func TestIPCContinuesAfterOversize(t *testing.T) {
	first := strings.Repeat("x", 1024*1024+100) + "\n"
	second := `{"protocol_version":2,"type":"request","request_id":"after","command":"get_version"}` + "\n"
	var out bytes.Buffer
	(&ipcServer{root: t.TempDir(), in: strings.NewReader(first + second), out: &out}).serve()
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 replies, got %d", len(lines))
	}
	var response map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &response); err != nil || response["success"] != true {
		t.Fatalf("service did not continue: %s", lines[1])
	}
}
