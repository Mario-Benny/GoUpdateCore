package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIPCCheckCancelAndShutdown(t *testing.T) {
	started := make(chan struct{}, 2)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { started <- struct{}{}; <-r.Context().Done() }))
	defer server.Close()
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "data"), 0700)
	u := `{"schema_version":2,"defaults":{"url":"https://example.com/update.zip","threads":1}}`
	c := `{"schema_version":2,"download":{"allowed_threads":[1,4,16,32]},"security":{"require_https":true,"allowed_hosts":["example.com"]},"network":{"proxy_mode":"direct"}}`
	os.WriteFile(filepath.Join(root, "data", "userdata.json"), []byte(u), 0600)
	os.WriteFile(filepath.Join(root, "data", "coredata.json"), []byte(c), 0600)
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	old := metadataClientFactory
	metadataClientFactory = func(map[string]any, []any) (*http.Client, error) {
		return &http.Client{Transport: tr, Timeout: 30 * time.Second}, nil
	}
	defer func() { metadataClientFactory = old; tr.CloseIdleConnections() }()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s := &ipcServer{root: root, in: inR, out: outW}
	done := make(chan struct{})
	go func() { s.serve(); close(done) }()
	reader := bufio.NewReader(outR)
	send := func(id, command string, params map[string]any) {
		b, _ := json.Marshal(map[string]any{"protocol_version": 2, "type": "request", "request_id": id, "command": command, "params": params})
		inW.Write(append(b, '\n'))
	}
	next := func() map[string]any {
		line, e := reader.ReadString('\n')
		if e != nil {
			t.Fatal(e)
		}
		var v map[string]any
		if e = json.Unmarshal([]byte(line), &v); e != nil {
			t.Fatal(e)
		}
		return v
	}
	send("1", "check", map[string]any{"current_version": "1.0.0"})
	accepted := next()
	id := accepted["result"].(map[string]any)["task_id"].(string)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("check not started")
	}
	before := time.Now()
	send("2", "cancel", map[string]any{"task_id": id})
	seenCancel := false
	for i := 0; i < 3; i++ {
		v := next()
		if v["request_id"] == "2" {
			seenCancel = v["success"] == true
			break
		}
	}
	if !seenCancel {
		t.Fatal("cancel response missing")
	}
	send("3", "shutdown", nil)
	seenShutdown := false
	for i := 0; i < 4; i++ {
		v := next()
		if v["request_id"] == "3" {
			seenShutdown = v["success"] == true
			break
		}
	}
	if !seenShutdown || time.Since(before) > 3*time.Second {
		t.Fatal("shutdown waited for HTTP timeout")
	}
	inW.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("IPC did not exit")
	}
	if strings.Contains(s.tasks[id].Status, "running") {
		t.Fatal("task still running")
	}
}
