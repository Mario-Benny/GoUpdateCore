package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestV2IPCBusySecondDownload(t *testing.T) {
	root := t.TempDir()
	if _, err := initConfig(root); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "data", "coredata.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var core map[string]any
	if err := json.Unmarshal(b, &core); err != nil {
		t.Fatal(err)
	}
	section(core, "security")["allowed_hosts"] = []string{"example.com"}
	b, _ = json.Marshal(core)
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	input := `{"protocol_version":2,"type":"request","request_id":"second","command":"download","params":{"url":"https://example.com/file.zip"}}` + "\n" +
		`{"protocol_version":2,"type":"request","request_id":"exit","command":"shutdown"}` + "\n"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var output bytes.Buffer
	s := &ipcServer{root: root, in: strings.NewReader(input), out: &output,
		tasks: map[string]*ipcTask{strings.Repeat("a", 32): {Status: "running", Command: "download", Cancel: cancel}}}
	s.serve()
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("unexpected IPC lines: %s", output.String())
	}
	var second, shutdown map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &second); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &shutdown); err != nil {
		t.Fatal(err)
	}
	if second["success"] != false || second["error"].(map[string]any)["code"] != "Busy" || shutdown["success"] != true || ctx.Err() == nil {
		t.Fatalf("second=%+v shutdown=%+v", second, shutdown)
	}
}
