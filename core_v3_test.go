package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestTextLogConcurrencyAndFormat(t *testing.T) {
	root := t.TempDir()
	tr := trace{root: root, p: defaultLog()}
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tr.emit("DOWNLOAD_STARTED", "a|\"b\"\nc")
		}()
	}
	wg.Wait()

	logDir := filepath.Join(root, "logs")
	files, err := os.ReadDir(logDir)
	if err != nil || len(files) != 1 || !strings.HasSuffix(files[0].Name(), ".log") {
		t.Fatalf("expected exactly one .log file: %v %v", files, err)
	}
	path := filepath.Join(logDir, files[0].Name())
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 32 {
		t.Fatalf("expected 32 lines, got %d", len(lines))
	}
	for _, line := range lines {
		parts := strings.SplitN(line, " | ", 5)
		if len(parts) != 5 || parts[1] != "INFO" || parts[2] != "DOWNLOAD_STARTED" || parts[3] != "Download started" {
			t.Fatalf("bad log line: %q", line)
		}
		if _, err := time.Parse("2006-01-02T15:04:05.000-07:00", parts[0]); err != nil {
			t.Fatalf("bad timestamp: %q: %v", parts[0], err)
		}
		if parts[4] != `a\u007c"b"\nc` {
			t.Fatalf("bad escaped detail: %q", parts[4])
		}
	}
	// Keep the file for inspection after the ERROR record below.
	tr.p.DeleteOnSuccess = false
	tr.p.RemoveInfoOnFailure = false
	tr.emit("UNKNOWN_EVENT", "https://u:p@host/token")
	tr.emit("HEARTBEAT_SENT", "")
	tr.p.RecordHeartbeat = false
	tr.emit("HEARTBEAT_RECEIVED", "")

	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), " | ERROR | INTERNAL_ERROR | Internal core error | https://host/[redacted]") {
		t.Fatalf("unknown event or credential redaction failed: %s", data)
	}
	if bytes.Contains(data, []byte("u:p")) || strings.Contains(string(data), "HEARTBEAT_RECEIVED") {
		t.Fatalf("credential or suppressed heartbeat leaked: %s", data)
	}
	if n := strings.Count(string(data), "HEARTBEAT_SENT"); n != 1 {
		t.Fatalf("heartbeat sent count=%d", n)
	}
	finalizeLog(root)
}
func TestLooseVersions(t *testing.T) {
	for _, pair := range [][2]string{{"1.2.10", "1.3.0"}, {"1.10.0", "2.0.0"}, {"2026.12.25", "2026.12.26"}, {"100", "101"}, {"1.2.3.4", "1.2.3.5"}, {"1Alpha1", "1Beta"}, {"1-beta", "1RC2"}, {"1RC2", "1"}, {"99999999999999999999", "100000000000000000000"}} {
		if c, e := compareVersions(pair[0], pair[1]); e != nil || c != -1 {
			t.Fatal(pair, c, e)
		}
	}
	for _, s := range []string{"1.0", " v1.0.0 ", "V01.0+build.5"} {
		if c, e := compareVersions(s, "1.0.0"); e != nil || c != 0 {
			t.Fatal(s, c, e)
		}
	}
	if _, e := parseVersion(strings.Repeat("1", 257)); e == nil {
		t.Fatal("unbounded version")
	}
}
func TestNotesAndHTTPPolicy(t *testing.T) {
	for _, s := range []string{"", strings.Repeat("文", 22000)} {
		r := githubRelease{Body: s, Tag: "v1.2"}.details()
		if r.Truncated != (len(s) > 65536) || len(r.Notes) > 65536 || !utf8.ValidString(r.Notes) || r.Verified {
			t.Fatal("notes")
		}
	}
	for _, n := range []int{403, 429, 500, 404} {
		r := &http.Response{StatusCode: n, Header: http.Header{}}
		if responseError(r).retry != (n == 429 || n == 500) {
			t.Fatal(n)
		}
		r.Header.Set("Retry-After", "120")
		if h := responseError(r); h.delay != time.Minute || n == 403 && !h.retry {
			t.Fatal(h)
		}
	}
	if e := space(t.TempDir(), 1<<62); !errors.Is(e, errSpace) {
		t.Fatal(e)
	}
}
func TestDirectHeaderAndDigest(t *testing.T) {
	hash := strings.Repeat("a", 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != "test-agent" {
			t.Error(r.UserAgent())
		}
		if strings.HasSuffix(r.URL.Path, ".sha256") {
			fmt.Fprint(w, hash)
			return
		}
		w.Header().Set("Content-Length", "5")
		w.Header().Set("Content-Disposition", "attachment; filename=old; filename*=UTF-8''%E6%96%87.abc")
		if r.URL.Path == "/bad" {
			w.Header().Set("Content-Disposition", "attachment; filename=\"../x\"")
		}
	}))
	defer srv.Close()
	c := map[string]any{"security": map[string]any{"auto_sha256": true, "require_https": false, "require_sha256": true, "allow_private_hosts": true, "allowed_hosts": []any{"127.0.0.1"}}, "network": map[string]any{"proxy_mode": "direct", "user_agent": "test-agent"}}
	p, _ := parsePolicy(c)
	a := taskParams{URL: srv.URL + "/blob"}
	r, e := resolveResource(context.Background(), a, c, p)
	if e != nil || r.Name != "文.abc" || r.ExpectedSHA256 != hash || r.HashSource != "sidecar" {
		t.Fatal(r, e)
	}
	a.URL = srv.URL + "/bad"
	if _, e := resolveResource(context.Background(), a, c, p); e == nil {
		t.Fatal("unsafe filename")
	}
	a.ExpectedSHA256 = strings.Repeat("b", 64)
	a.Filename = "explicit"
	r, e = resolveResource(context.Background(), a, c, p)
	if e != nil || r.Name != "explicit" || r.ExpectedSHA256 != a.ExpectedSHA256 {
		t.Fatal(r, e)
	}
}
func TestHostTimeoutAndBrokenPipe(t *testing.T) {
	for _, mode := range []string{"heartbeat_timeout", "stdout_failure", "blocked"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			initConfig(root)
			_, c, e := loadConfig(root)
			if e != nil {
				t.Fatal(e)
			}
			section(c, "host")["heartbeat_seconds"] = 1
			section(c, "host")["write_seconds"] = 1
			section(c, "update")["auto_check"] = false
			atomicJSON(filepath.Join(root, "data", "coredata.json"), c)
			in, send := io.Pipe()
			defer send.Close()
			defer in.Close()
			out, w := io.Pipe()
			defer out.Close()
			defer w.Close()
			var b bytes.Buffer
			s := ipcServer{root: root, in: in, out: w, startup: true}
			if mode == "heartbeat_timeout" {
				s.out = &b
			} else if mode == "stdout_failure" {
				out.Close()
			}
			done := make(chan struct{})
			go func() { s.serve(); close(done) }()
			select {
			case <-done:
			case <-time.After(4 * time.Second):
				t.Fatal("stuck")
			}
			if mode == "heartbeat_timeout" {
				var frame map[string]any
				d := json.NewDecoder(&b)
				if d.Decode(&frame) != nil || frame["seq"] != float64(1) || frame["protocol_version"] != float64(protocolVersion) || frame["data"].(map[string]any)["config_schema"] != float64(configSchema) {
					t.Fatal(frame)
				}
				if d.Decode(&frame) != nil || frame["seq"] != float64(2) || frame["event"] != "shutdown" {
					t.Fatal(frame)
				}
			} else {
				mode = "stdout_failure"
			}
			if s.exit != mode {
				t.Fatal(s.exit)
			}
		})
	}
}
func TestSOCKSHandshake(t *testing.T) {
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	got := make(chan byte, 1)
	go func() {
		c, e := l.Accept()
		if e != nil {
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(time.Second))
		var b [3]byte
		io.ReadFull(c, b[:])
		got <- b[0]
	}()
	c, e := downloadClient(map[string]any{"network": map[string]any{"proxy_mode": "custom", "proxy_url": "socks5://" + l.Addr().String()}}, nil)
	if e != nil {
		t.Fatal(e)
	}
	_, _ = c.Get("https://example.invalid/file")
	select {
	case n := <-got:
		if n != 5 {
			t.Fatal(n)
		}
	case <-time.After(time.Second):
		t.Fatal("no socks connection")
	}
}
func TestCLIProgressChannel(t *testing.T) {
	var b bytes.Buffer
	p, s := cliProgress(&b)
	s("download_started", 0, 100)
	p(100, 100)
	if !strings.Contains(b.String(), "100.0%") || !strings.Contains(b.String(), "ETA") {
		t.Fatal(b.String())
	}
}

func TestRetryCancellationAndLimits(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "50")
		w.WriteHeader(429)
		cancel()
	}))
	defer server.Close()
	_, e := retryRequest(ctx, server.Client(), asset{URL: server.URL}, 0, 0, 3)
	if !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	p, e := parsePolicy(map[string]any{"download": map[string]any{"max_file_size_mb": float64(4096)}})
	if e != nil || p.MaxSize != 4<<30 {
		t.Fatal(p, e)
	}
	root := t.TempDir()
	if e := ensureDownloadDirs(root); e != nil {
		t.Fatal(e)
	}
	dir := filepath.Join(root, "download", "temp", "task_1234567890abcdef")
	os.Mkdir(dir, 0700)
	if e := atomicJSON(filepath.Join(dir, "resume.json"), resumeState{Schema: 1, Threads: 64, Asset: asset{URL: "https://example.org/f", Size: 1 << 25}, ETag: `"strong"`}); e != nil {
		t.Fatal(e)
	}
	if r, e := runClean(root, false, false); e != nil || len(r.Paths) != 0 {
		t.Fatal(r, e)
	}
	file := filepath.Join(root, "user")
	os.WriteFile(file, []byte("safe"), 0600)
	alias := filepath.Join(dir, "part_00.part")
	if e := os.Link(file, alias); e != nil {
		t.Fatal(e)
	}
	if singleLink(alias) {
		t.Fatal("hard link accepted")
	}
	if hostGone(os.Getpid()) != hostAlive {
		t.Fatal("live host reported dead")
	}
}

func TestInterruptedStateAndUnknownSchemaRetention(t *testing.T) {
	root := t.TempDir()
	if err := updateState(root, map[string]any{"status": "running"}); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(root, "download", ".download.lock")
	if err := withTryFileLock(lock, func() error {
		s, e := observedState(root)
		if e != nil || s["status"] != "running" {
			return fmt.Errorf("live lock: %v %v", s, e)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s, err := observedState(root)
	if err != nil || s["status"] != "interrupted" {
		t.Fatal(s, err)
	}
	path := filepath.Join(root, "download", "state.json")
	if err := atomicJSON(path, map[string]any{"schema_version": 300}); err != nil {
		t.Fatal(err)
	}
	for _, all := range []bool{false, true} {
		if _, err := runClean(root, all, false); err == nil {
			t.Fatal("clean accepted foreign schema")
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(root, "alias")
	if err := os.Link(lock, alias); err != nil {
		t.Fatal(err)
	}
	if err := withTryFileLock(lock, func() error { return nil }); err == nil {
		t.Fatal("linked lock accepted")
	}
}
