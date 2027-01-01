package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const logSchema = 1

// logPolicy is the text-log configuration. There is no queue, no
// rotation and no per-task log file: one process owns at most one log file.
type logPolicy struct {
	Enabled             bool
	DeleteOnSuccess     bool
	RemoveInfoOnFailure bool
	RecordHeartbeat     bool
	Console             bool
}

func defaultLog() logPolicy {
	return logPolicy{Enabled: true, DeleteOnSuccess: true, RemoveInfoOnFailure: true, RecordHeartbeat: true, Console: false}
}

type logEventDef struct {
	Level   string
	Message string
}

// logEvents is the single source of truth for the text LOG contract.
var logEvents = map[string]logEventDef{
	"CORE_STARTED":             {"INFO", "Core started"},
	"CONFIG_LOADED":            {"INFO", "Configuration loaded"},
	"HOST_CONNECTED":           {"INFO", "Host connected"},
	"CHECK_STARTED":            {"INFO", "Checking for updates"},
	"UPDATE_AVAILABLE":         {"INFO", "Update available"},
	"NO_UPDATE":                {"INFO", "No update available"},
	"DOWNLOAD_STARTED":         {"INFO", "Download started"},
	"DOWNLOAD_RESUMED":         {"INFO", "Download resumed"},
	"DOWNLOAD_PAUSED":          {"INFO", "Download paused"},
	"DOWNLOAD_COMPLETED":       {"INFO", "Download completed"},
	"VERIFICATION_PASSED":      {"INFO", "Verification passed"},
	"CACHE_CLEANED":            {"INFO", "Cache cleaned"},
	"HEARTBEAT_RECEIVED":       {"INFO", "Heartbeat received"},
	"HEARTBEAT_SENT":           {"INFO", "Heartbeat response sent"},
	"HOST_DISCONNECTED":        {"INFO", "Host disconnected normally"},
	"CORE_EXITED":              {"INFO", "Core exited normally"},
	"INVALID_INPUT":            {"WARN", "Invalid input received"},
	"DOWNLOAD_INTERRUPTED":     {"WARN", "Download interrupted"},
	"NETWORK_ERROR":            {"WARN", "Network error"},
	"HEARTBEAT_TIMEOUT":        {"WARN", "Heartbeat timeout"},
	"API_RATE_LIMITED":         {"WARN", "API rate limit reached"},
	"DOWNLOAD_RETRY":           {"WARN", "Retrying download"},
	"CONNECTION_DOWNGRADED":    {"WARN", "Download connections reduced"},
	"STATE_CORRUPTED":          {"WARN", "Download state corrupted"},
	"HOST_MONITOR_UNAVAILABLE": {"WARN", "Host monitoring unavailable"},
	"CLEANUP_FAILED":           {"WARN", "Cleanup failed"},
	"VERSION_UNAVAILABLE":      {"WARN", "Version information unavailable"},
	"VERSION_NOT_COMPARABLE":   {"WARN", "Version comparison failed"},
	"CORE_START_FAILED":        {"ERROR", "Core startup failed"},
	"HOST_CONNECTION_FAILED":   {"ERROR", "Host connection failed"},
	"HOST_LOST":                {"ERROR", "Host unexpectedly disconnected"},
	"INVALID_DATA":             {"ERROR", "Invalid data caused operation failure"},
	"CONFIG_INVALID":           {"ERROR", "Invalid configuration"},
	"CHECK_FAILED":             {"ERROR", "Update check failed"},
	"DOWNLOAD_FAILED":          {"ERROR", "Download failed"},
	"VERIFICATION_FAILED":      {"ERROR", "Verification failed"},
	"SIGNATURE_FAILED":         {"ERROR", "Signature verification failed"},
	"PROXY_FAILED":             {"ERROR", "Proxy connection failed"},
	"DISK_FULL":                {"ERROR", "Insufficient disk space"},
	"FILE_ERROR":               {"ERROR", "File operation failed"},
	"INTERNAL_ERROR":           {"ERROR", "Internal core error"},
	"TARGET_ALREADY_EXISTS":    {"ERROR", "Target file already exists"},
}

// trace is the lightweight logging handle passed through context and callbacks.
type trace struct {
	root    string
	p       logPolicy
	retries int
	notify  func(string, map[string]any)
}

type traceKey struct{}

func tracing(ctx context.Context) trace {
	v, _ := ctx.Value(traceKey{}).(trace)
	return v
}

type logSession struct {
	path        string
	p           logPolicy
	hasWarn     bool
	hasError    bool
	writeFailed bool
	announced   bool
	finalized   bool
}

var (
	logMu         sync.Mutex
	logSessions   = map[string]*logSession{}
	logRootPolicy = map[string]logPolicy{}
)

// Structured redaction keeps protocol, safe host names and diagnostic fields
// while removing credentials, URL userinfo, paths and query strings. Sensitive
// values are handled before any text escaping so pipes, quotes and spaces
// inside a credential cannot truncate its redaction.
var (
	urlPattern          = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.\-]*://[^\s]*`)
	sensitivePattern    = regexp.MustCompile(`(?i)\b(proxy[-_]?authorization|proxy[-_]?auth|set-cookie|cookie|authorization|access[-_]?token|refresh[-_]?token|id[-_]?token|token|api[-_]?key|apikey|client[-_]?secret|secret|password|passwd|pwd|passphrase|x-amz-signature|x-amz-credential|x-amz-security-token|x-goog-signature|x-goog-credential|credential|signature|sig|user(?:name)?)\b(\s*(?::|=|\bis\b)\s*)`)
	standaloneBearer    = regexp.MustCompile(`(?i)\b(bearer)\b(\s+)`)
	authSchemePrefix    = regexp.MustCompile(`(?i)^(bearer|basic|digest|token)\s+`)
	safeLogFieldKeyList = []string{
		"action", "actual", "actual_connections", "attempt", "bytes", "category", "code",
		"command", "connections", "downloaded_bytes", "dry_run", "downgrade_reason", "duration",
		"error", "expected_hash_matched", "expected_hash_present", "expected_sha256", "field",
		"filename", "host", "http_status", "id", "message", "method", "name", "orphaned",
		"path", "paths", "pid", "quarantined", "reason", "remote", "requested",
		"requested_threads", "resume_reset_reason", "retry", "retryable", "reused_bytes", "sha256",
		"signature", "size", "source", "stage", "status", "task_id", "target", "timeout",
		"total_bytes", "url", "version",
	}
	safeLogFieldKeys = func() map[string]bool {
		set := make(map[string]bool, len(safeLogFieldKeyList))
		for _, key := range safeLogFieldKeyList {
			set[key] = true
		}
		return set
	}()
)

func isLogSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

func redactURLMatch(raw string) string {
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return "[redacted]"
	}
	cut := len(rest)
	for i, r := range rest {
		if r == '/' || r == '?' || r == '#' {
			cut = i
			break
		}
	}
	authority, tail := rest[:cut], rest[cut:]
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		authority = authority[at+1:]
	}
	hostport := strings.TrimRight(authority, ".,;!?)]}>\"'")
	if hostport == "" || !safeLogHostPort(hostport) {
		return scheme + "://[redacted]"
	}
	if tail != "" || hostport != authority {
		return scheme + "://" + hostport + "/[redacted]"
	}
	return scheme + "://" + hostport
}

func safeLogHostPort(hostport string) bool {
	if len(hostport) > 255 {
		return false
	}
	for _, r := range hostport {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.' || r == '-' || r == '_' || r == ':' || r == '[' || r == ']':
		default:
			return false
		}
	}
	return true
}

func quotedSecretEnd(s string, start int) int {
	quote := s[start]
	for i := start + 1; i < len(s); i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == quote {
			return i + 1
		}
	}
	return len(s)
}

// safeLogFieldBoundary reports whether position i starts whitespace followed
// by a recognized diagnostic field, which ends an unquoted credential value.
func safeLogFieldBoundary(s string, i int) bool {
	j := i
	for j < len(s) && isLogSpace(s[j]) {
		j++
	}
	keyStart := j
	for j < len(s) {
		c := s[j]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' {
			j++
			continue
		}
		break
	}
	if j == keyStart || !safeLogFieldKeys[strings.ToLower(s[keyStart:j])] {
		return false
	}
	for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
		j++
	}
	if j < len(s) && (s[j] == '=' || s[j] == ':') {
		return true
	}
	if j+2 < len(s) && strings.EqualFold(s[j:j+2], "is") && isLogSpace(s[j+2]) {
		return true
	}
	return false
}

func scanUnquotedSecret(s string, start int) int {
	firstSpace := -1
	for i := start; i < len(s); i++ {
		if isLogSpace(s[i]) {
			if firstSpace < 0 {
				firstSpace = i
			}
			if safeLogFieldBoundary(s, i) {
				return i
			}
		}
	}
	if firstSpace < 0 {
		return len(s)
	}
	// Preserve a long unbroken non-ASCII trailing message after a plain
	// credential token (legacy log details such as "token=... <message>"),
	// while continuing to redact credentials that contain spaces.
	after := strings.TrimLeft(s[firstSpace:], " \t\r\n")
	if after != "" && !strings.ContainsAny(after, " \t\r\n") && utf8.RuneCountInString(after) > 128 && hasNonASCII(after) {
		return firstSpace
	}
	return len(s)
}

func secretValueEnd(s string, start int) int {
	if start >= len(s) {
		return len(s)
	}
	if s[start] == '"' || s[start] == '\'' {
		end := quotedSecretEnd(s, start)
		if end >= len(s) || isLogSpace(s[end]) {
			return end
		}
		return scanUnquotedSecret(s, end)
	}
	return scanUnquotedSecret(s, start)
}

func hasNonASCII(s string) bool {
	for _, r := range s {
		if r > 127 {
			return true
		}
	}
	return false
}

// redactSensitive replaces sensitive field values with [redacted] after
// parsing them as fields, before escapeLogText turns the result into one safe
// log field. Quotes, pipes, semicolons and spaces inside values are consumed.
func redactSensitive(s string) string {
	var b strings.Builder
	pos := 0
	for pos < len(s) {
		loc := sensitivePattern.FindStringSubmatchIndex(s[pos:])
		bearerLoc := standaloneBearer.FindStringSubmatchIndex(s[pos:])
		if loc == nil && bearerLoc == nil {
			b.WriteString(s[pos:])
			break
		}
		if loc != nil && (bearerLoc == nil || loc[0] <= bearerLoc[0]) {
			start := pos + loc[0]
			key := s[pos+loc[2] : pos+loc[3]]
			sep := s[pos+loc[4] : pos+loc[5]]
			valueStart := pos + loc[1]
			b.WriteString(s[pos:start])
			b.WriteString(key)
			b.WriteString(sep)
			if m := authSchemePrefix.FindStringSubmatchIndex(s[valueStart:]); m != nil && m[0] == 0 {
				b.WriteString(s[valueStart+m[2] : valueStart+m[3]])
				b.WriteByte(' ')
				valueStart += m[1]
			}
			b.WriteString("[redacted]")
			pos = secretValueEnd(s, valueStart)
			if pos < valueStart {
				pos = valueStart
			}
			continue
		}
		start := pos + bearerLoc[0]
		b.WriteString(s[pos:start])
		b.WriteString(s[pos+bearerLoc[2] : pos+bearerLoc[3]])
		b.WriteByte(' ')
		valueStart := pos + bearerLoc[1]
		b.WriteString("[redacted]")
		pos = secretValueEnd(s, valueStart)
		if pos < valueStart {
			pos = valueStart
		}
	}
	return b.String()
}

func redactText(s string, maxRunes int) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	s = urlPattern.ReplaceAllStringFunc(s, redactURLMatch)
	s = redactSensitive(s)
	r := []rune(s)
	if len(r) > maxRunes {
		return string(r[:maxRunes]) + "..."
	}
	return s
}

// escapeLogText keeps every record on one physical line and prevents pipes or
// line breaks in external text from imitating fields.
func escapeLogText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '|':
			b.WriteString(`\u007c`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\u2028':
			b.WriteString(`\u2028`)
		case '\u2029':
			b.WriteString(`\u2029`)
		default:
			if r < 0x20 || r == 0x7f || r >= 0x80 && r <= 0x9f {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

func logDetail(s string) string {
	if s == "" {
		return ""
	}
	return escapeLogText(redactText(s, 1024))
}

func logLine(now time.Time, level, event, detail string) string {
	if detail != "" {
		return fmt.Sprintf("%s | %s | %s | %s | %s\n", now.Format("2006-01-02T15:04:05.000-07:00"), level, event, logEvents[event].Message, logDetail(detail))
	}
	return fmt.Sprintf("%s | %s | %s | %s\n", now.Format("2006-01-02T15:04:05.000-07:00"), level, event, logEvents[event].Message)
}

func (t trace) emit(event, detail string) {
	if t.root == "" {
		return
	}
	def, ok := logEvents[event]
	if !ok {
		event = "INTERNAL_ERROR"
		def = logEvents[event]
	}
	if (event == "HEARTBEAT_RECEIVED" || event == "HEARTBEAT_SENT") && !t.p.RecordHeartbeat {
		return
	}
	root := filepath.Clean(t.root)
	line := logLine(time.Now(), def.Level, event, detail)
	logMu.Lock()
	defer logMu.Unlock()
	logRootPolicy[root] = t.p
	if t.p.Console {
		_, _ = os.Stderr.WriteString(line)
	}
	if !t.p.Enabled {
		return
	}
	s := logSessions[root]
	if s == nil {
		s = &logSession{p: t.p}
		logSessions[root] = s
	}
	s.p = t.p
	if s.path == "" {
		if err := openLogFileLocked(root, s); err != nil {
			s.writeFailed = true
			if !s.announced {
				fmt.Fprintf(os.Stderr, "GoUpdateCore: logging unavailable: %v\n", safeField(err.Error()))
				s.announced = true
			}
		}
	}
	if s.path == "" {
		// Logging failed: keep the diagnostic visible on stderr without
		// blocking or failing the task. A later emit retries the open.
		_, _ = os.Stderr.WriteString(line)
		return
	}
	if err := checkExistingDir(filepath.Dir(s.path)); err != nil || !singleLink(s.path) {
		s.writeFailed = true
		return
	}
	f, err := os.OpenFile(s.path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		s.writeFailed = true
		fmt.Fprintf(os.Stderr, "GoUpdateCore: log write failed: %v\n", safeField(err.Error()))
		_, _ = os.Stderr.WriteString(line)
		return
	}
	_, writeErr := f.WriteString(line)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		s.writeFailed = true
		e := writeErr
		if e == nil {
			e = closeErr
		}
		fmt.Fprintf(os.Stderr, "GoUpdateCore: log write failed: %v\n", safeField(e.Error()))
		_, _ = os.Stderr.WriteString(line)
		return
	}
	s.writeFailed = false
	if def.Level == "WARN" {
		s.hasWarn = true
	} else if def.Level == "ERROR" {
		s.hasError = true
	}
}

func logFileName(now time.Time, i int) string {
	base := strings.ReplaceAll(now.Format("20060102150405.000"), ".", "")
	if i > 0 {
		return fmt.Sprintf("%s-%d.log", base, i)
	}
	return base + ".log"
}

// openLogFileLocked reserves a unique, empty .log file and immediately closes
// it. Every emit opens, appends and closes, so no long-lived Windows handle
// blocks log removal or compaction on orderly exit.
func openLogFileLocked(root string, s *logSession) error {
	dir := filepath.Join(root, "logs")
	if err := safeDir(dir); err != nil {
		return err
	}
	now := time.Now()
	for i := 0; i < 10000; i++ {
		path := filepath.Join(dir, logFileName(now, i))
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0600)
		if err == nil {
			if closeErr := f.Close(); closeErr != nil {
				_ = os.Remove(path)
				return closeErr
			}
			s.path = path
			return nil
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	return errors.New("log file name collision limit reached")
}

// finalizeLogs applies process-exit retention to every log owned by this
// process. It is only called on orderly exits; crashes keep their log file.
func finalizeLogs() {
	logMu.Lock()
	defer logMu.Unlock()
	for root, s := range logSessions {
		finalizeSessionLocked(s)
		delete(logSessions, root)
	}
}

// finalizeLog applies retention to the log owned by root in this process.
func finalizeLog(root string) {
	root = filepath.Clean(root)
	logMu.Lock()
	defer logMu.Unlock()
	if s := logSessions[root]; s != nil {
		finalizeSessionLocked(s)
		delete(logSessions, root)
	}
}

func finalizeSessionLocked(s *logSession) {
	if s == nil || s.finalized {
		return
	}
	s.finalized = true
	if s.path == "" || s.writeFailed || !s.p.Enabled || checkExistingDir(filepath.Dir(s.path)) != nil || !singleLink(s.path) {
		return
	}
	if !s.hasWarn && !s.hasError {
		if s.p.DeleteOnSuccess {
			_ = os.Remove(s.path)
		}
		return
	}
	if s.p.RemoveInfoOnFailure {
		// On failure leave the original file intact if compaction fails.
		_ = rewriteWithoutInfo(s.path)
	}
}

// rewriteWithoutInfo writes a temp file in the same directory and replaces the
// log only after the complete non-INFO content has been synced.
func rewriteWithoutInfo(path string) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || redirected(st) {
		return errors.New("log file is not a regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var out bytes.Buffer
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		parts := strings.SplitN(line, " | ", 5)
		if len(parts) >= 2 && parts[1] == "INFO" {
			continue
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if out.Len() == 0 {
		return errors.New("no retained records")
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".goupdate-log-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(name)
		}
	}()
	if _, err := tmp.Write(out.Bytes()); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func logRuntime(root, event, detail string) {
	if root == "" {
		return
	}
	root = filepath.Clean(root)
	logMu.Lock()
	p, ok := logRootPolicy[root]
	logMu.Unlock()
	if !ok {
		p = defaultLog()
	}
	trace{root: root, p: p}.emit(event, detail)
}

// eventForError maps typed error classes to stable LOG event codes. It never
// inspects external message text.
func eventForError(err error, fallback string) string {
	if err == nil {
		return fallback
	}
	switch {
	case errors.Is(err, context.Canceled) && fallback == "DOWNLOAD_FAILED":
		return "DOWNLOAD_INTERRUPTED"
	case errors.Is(err, context.Canceled):
		return fallback
	case errors.Is(err, errSignature):
		return "SIGNATURE_FAILED"
	case errors.Is(err, errVerification):
		return "VERIFICATION_FAILED"
	case errors.Is(err, errSpace):
		return "DISK_FULL"
	case errors.Is(err, errTargetExists):
		return "TARGET_ALREADY_EXISTS"
	case errors.Is(err, errProxy):
		return "PROXY_FAILED"
	case errors.Is(err, errFile):
		return "FILE_ERROR"
	case errors.Is(err, errInput) && fallback == "CHECK_FAILED":
		return "INVALID_DATA"
	default:
		return fallback
	}
}

func errorDetail(err error) string {
	if err == nil {
		return ""
	}
	d := diagnostic(err)
	return fmt.Sprintf("code=%v retryable=%v message=%v", d["code"], d["retryable"], d["message"])
}
