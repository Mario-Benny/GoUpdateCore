package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTextLogNamingAndCollision(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "logs")
	if err := safeDir(dir); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if got := logFileName(now, 0); !strings.HasSuffix(got, ".log") || strings.Contains(got, "-") {
		t.Fatalf("bad base name: %q", got)
	}
	if got, want := logFileName(now, 3), logFileName(now, 0); !strings.HasSuffix(got, "-3.log") || got == want {
		t.Fatalf("bad collision name: %q", got)
	}
	// Pre-create several candidate names so the exclusive-create loop must
	// advance to a distinct file; existing files are never overwritten.
	created := map[string]bool{}
	for i := 0; i < 4; i++ {
		name := filepath.Join(dir, logFileName(now, i))
		if err := os.WriteFile(name, []byte("existing"), 0600); err != nil {
			t.Fatal(err)
		}
		created[name] = true
	}
	s := &logSession{p: defaultLog()}
	if err := openLogFileLocked(root, s); err != nil {
		t.Fatal(err)
	}
	if s.path == "" || created[s.path] {
		t.Fatalf("reserved an existing or empty path: %q", s.path)
	}
	info, err := os.Lstat(s.path)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("unexpected log file: %v %v", info, err)
	}
	for name := range created {
		b, err := os.ReadFile(name)
		if err != nil || string(b) != "existing" {
			t.Fatalf("existing log was replaced: %s: %q %v", name, b, err)
		}
	}
	if filepath.Dir(s.path) != dir || !strings.HasSuffix(s.path, ".log") {
		t.Fatalf("unexpected path: %s", s.path)
	}
}

func TestTextLogRedactionAndInjection(t *testing.T) {
	long := strings.Repeat("文", 1100)
	got := logDetail("token=abcdef " + long)
	if strings.Contains(got, "abcdef") || !strings.HasPrefix(got, "token=[redacted] ") || !strings.HasSuffix(got, "...") || len([]rune(got)) != 1027 {
		t.Fatalf("credential redaction or truncation mismatch: len=%d prefix=%q", len([]rune(got)), got[:min(32, len(got))])
	}
	got = logDetail(long)
	if !strings.HasSuffix(got, "...") || len([]rune(got)) != 1027 {
		t.Fatalf("long detail not truncated: len=%d", len([]rune(got)))
	}
	line := logLine(time.Now(), "WARN", "NETWORK_ERROR", "a|b\nc\rd\te\u2028f\x00g")
	if strings.Count(line, "\n") != 1 {
		t.Fatalf("log record spans multiple lines: %q", line)
	}
	parts := strings.SplitN(strings.TrimSuffix(line, "\n"), " | ", 5)
	if len(parts) != 5 || parts[2] != "NETWORK_ERROR" || parts[3] != "Network error" {
		t.Fatalf("unexpected fields: %q", parts)
	}
	want := `a\u007cb\nc\rd\te\u2028f\u0000g`
	if parts[4] != want {
		t.Fatalf("escaping mismatch: %q vs %q", parts[4], want)
	}
}

func TestTextLogStructuredRedactionKeepsDiagnostics(t *testing.T) {
	got := logDetail("download url=https://example.com/file.zip?token=secret123 stage=download_retrying attempt=2 status=503 code=NetworkError")
	for _, want := range []string{"https://example.com/[redacted]", "stage=download_retrying", "attempt=2", "status=503", "code=NetworkError"} {
		if !strings.Contains(got, want) {
			t.Fatalf("diagnostic %q lost in %q", want, got)
		}
	}
	for _, leaked := range []string{"secret123", "file.zip", "?token="} {
		if strings.Contains(got, leaked) {
			t.Fatalf("sensitive text %q leaked in %q", leaked, got)
		}
	}
	got = logDetail("http://user:pass@example.org:8080/private/path?sig=xyz stage=verify")
	if !strings.Contains(got, "http://example.org:8080/[redacted]") || !strings.Contains(got, "stage=verify") {
		t.Fatalf("url redaction lost safe host or stage: %q", got)
	}
	for _, leaked := range []string{"user", "pass", "private", "sig=xyz"} {
		if strings.Contains(got, leaked) {
			t.Fatalf("url secret %q leaked in %q", leaked, got)
		}
	}
	got = logDetail("proxy_url=socks5://us:secret@127.0.0.1:7897 retry=3")
	if !strings.Contains(got, "socks5://127.0.0.1:7897") || !strings.Contains(got, "retry=3") {
		t.Fatalf("proxy endpoint redaction: %q", got)
	}
	if strings.Contains(got, "us:secret") {
		t.Fatalf("proxy credentials leaked: %q", got)
	}
	for _, input := range []string{
		"authorization: Bearer eyJhbGciOi.payload.sig attempt=2",
		"Authorization: Basic dXNlcjpwYXNz",
		"cookie=session=abc; token=def",
		"Cookie: sid=topsecret; theme=dark",
		"password=hunter2 username=alice attempt=3",
		"api_key=keyvalue client_secret=shh",
		"x-amz-signature=deadbeef x-amz-credential=AKIA/2026",
		"token=bare-token password: quoted-pass",
	} {
		redacted := logDetail(input)
		for _, leaked := range []string{"eyJhbGci", "payload", "dXNlcjpwYXNz", "abc", "def", "topsecret", "hunter2", "alice", "keyvalue", "shh", "deadbeef", "AKIA", "bare-token", "quoted-pass"} {
			if strings.Contains(redacted, leaked) {
				t.Fatalf("secret %q leaked from %q -> %q", leaked, input, redacted)
			}
		}
		if !strings.Contains(redacted, "[redacted]") {
			t.Fatalf("redaction marker missing: %q -> %q", input, redacted)
		}
	}
	if got := logDetail("signed=https://bucket.example.com/object?X-Amz-Signature=deadbeef&X-Amz-Credential=abc"); strings.Contains(got, "deadbeef") || !strings.Contains(got, "https://bucket.example.com/[redacted]") {
		t.Fatalf("signed URL redaction: %q", got)
	}
}

func TestTextLogRetentionOnOrderlyExit(t *testing.T) {
	for _, removeInfo := range []bool{true, false} {
		t.Run("remove_info_on_failure", func(t *testing.T) {
			root := t.TempDir()
			p := defaultLog()
			p.RemoveInfoOnFailure = removeInfo
			p.DeleteOnSuccess = false
			tr := trace{root: root, p: p}
			tr.emit("CORE_STARTED", "")
			tr.emit("NETWORK_ERROR", "attempt=1")
			tr.emit("DOWNLOAD_FAILED", "code=NetworkError")

			files, err := os.ReadDir(filepath.Join(root, "logs"))
			if err != nil || len(files) != 1 {
				t.Fatalf("expected one log: %v %v", files, err)
			}
			path := filepath.Join(root, "logs", files[0].Name())
			finalizeLog(root)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			hasInfo := strings.Contains(string(data), "CORE_STARTED")
			if hasInfo == removeInfo {
				t.Fatalf("removeInfo=%v but INFO present=%v: %s", removeInfo, hasInfo, data)
			}
			if !strings.Contains(string(data), "NETWORK_ERROR") || !strings.Contains(string(data), "DOWNLOAD_FAILED") {
				t.Fatalf("WARN/ERROR records lost: %s", data)
			}
			if files, err := os.ReadDir(filepath.Join(root, "logs")); err != nil || len(files) != 1 {
				t.Fatalf("log not retained after failure: %v %v", files, err)
			}
		})
	}
}

func TestTextLogSuccessDeleteAndCrashPreserve(t *testing.T) {
	root := t.TempDir()
	p := defaultLog()
	p.DeleteOnSuccess = true
	trace{root: root, p: p}.emit("CORE_STARTED", "")
	trace{root: root, p: p}.emit("CORE_EXITED", "")

	files, err := os.ReadDir(filepath.Join(root, "logs"))
	if err != nil || len(files) != 1 {
		t.Fatalf("no log written: %v %v", files, err)
	}
	// An orderly exit removes the log; a crash (no finalize) leaves the file.
	finalizeLog(root)
	if files, err := os.ReadDir(filepath.Join(root, "logs")); err != nil || len(files) != 0 {
		t.Fatalf("success log not removed: %v %v", files, err)
	}
}

func TestTextLogWriteFailureIsolation(t *testing.T) {
	root := t.TempDir()
	logs := filepath.Join(root, "logs")
	if err := os.WriteFile(logs, []byte("host"), 0600); err != nil {
		t.Fatal(err)
	}
	tr := trace{root: root, p: defaultLog()}
	tr.emit("DOWNLOAD_FAILED", "code=FileError")

	if b, err := os.ReadFile(logs); err != nil || string(b) != "host" {
		t.Fatalf("log failure modified host file: %q %v", b, err)
	}
	if err := os.Remove(logs); err != nil {
		t.Fatal(err)
	}
	tr.emit("CORE_STARTED", "")

	files, err := os.ReadDir(logs)
	if err != nil || len(files) != 1 {
		t.Fatalf("logging did not recover: %v %v", files, err)
	}
	data, err := os.ReadFile(filepath.Join(logs, files[0].Name()))
	if err != nil || !strings.Contains(string(data), "CORE_STARTED") {
		t.Fatalf("recovery log invalid: %q %v", data, err)
	}
	finalizeLog(root)
}

func TestTextLogConsoleMirror(t *testing.T) {
	root := t.TempDir()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	p := defaultLog()
	p.Console = true
	p.Enabled = false
	trace{root: root, p: p}.emit("CORE_STARTED", "")
	_ = w.Close()
	os.Stderr = old
	out, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil || !strings.Contains(string(out), " | INFO | CORE_STARTED | Core started") {
		t.Fatalf("console mirror missing: %q %v", out, err)
	}
	files, err := os.ReadDir(filepath.Join(root, "logs"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatalf("disabled file logging wrote files: %v", files)
	}
}
