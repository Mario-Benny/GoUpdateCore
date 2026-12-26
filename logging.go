package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const logSchema = 1

// The PID prefix lets peer processes conservatively protect live sessions.
// The remaining 96 random bits distinguish sessions even after PID reuse.
var sessionID = func() string {
	id, e := newTaskID()
	if e != nil {
		return ""
	}
	return fmt.Sprintf("%08x", os.Getpid()) + id[8:]
}()
var columns = strings.Fields("schema_version timestamp seq level core_version session_id task_id request_id module event code message stage duration_ms downloaded_bytes total_bytes bytes_per_second eta_seconds requested_connections actual_connections attempt http_status retryable detail")
var levels = map[string]int{"DEBUG": 1, "INFO": 2, "WARN": 3, "ERROR": 4, "FATAL": 5}
var logFilePattern = regexp.MustCompile(`^core_[0-9a-f]{32}_(runtime|[0-9a-f]{32})(\.[0-9]+)?\.csv$`)

type logPolicy struct {
	Enabled, File, Console, ClearOK, ClearFail bool
	Level                                      string
	Bytes, TotalBytes                          int64
	Count                                      int
}

func defaultLog() logPolicy {
	return logPolicy{true, true, false, true, false, "INFO", 10 << 20, 100 << 20, 5}
}

type trace struct {
	root, id, req string
	retries       int
	p             logPolicy
	notify        func(string, map[string]any)
}
type traceKey struct{}

func tracing(ctx context.Context) trace { v, _ := ctx.Value(traceKey{}).(trace); return v }

type record struct {
	t                  trace
	level, event, code string
	fields             map[string]any
	done               chan struct{}
	remove             bool
	skipRetention      bool
}

var records = make(chan record, 512)
var urgent = make(chan record, 64)
var console = make(chan []byte, 32)
var dropped, writeFailures atomic.Uint64
var activeLogs sync.Map
var retentionMu sync.Mutex
var lastRetentionWarn atomic.Int64

func init() {
	go func() {
		for b := range console {
			_, _ = os.Stderr.Write(b)
		}
	}()
	go func() {
		var seq uint64
		process := func(r record) {
			if r.done != nil {
				close(r.done)
				return
			}
			seq++
			if !writeRecord(r, seq) {
				writeFailures.Add(1)
				return
			}
			if r.remove || !r.t.p.File {
				return
			}
			n, w := dropped.Swap(0), writeFailures.Swap(0)
			if n+w == 0 {
				return
			}
			seq++
			notice := record{t: r.t, level: "WARN", event: "log_diagnostics_lost", skipRetention: true, fields: map[string]any{"detail": fmt.Sprintf("dropped %d diagnostic records, write failures %d", n, w)}}
			if !writeRecord(notice, seq) {
				dropped.Add(n)
				writeFailures.Add(w + 1)
			}
		}
		for {
			select {
			case r := <-urgent:
				process(r)
				continue
			default:
			}
			select {
			case r := <-urgent:
				process(r)
			case r := <-records:
				// Drain earlier priority overflow before acknowledging a barrier or cleanup.
				if r.done != nil || r.remove {
					for n := len(urgent); n > 0; n-- {
						process(<-urgent)
					}
				}
				process(r)
			}
		}
	}()
}
func flushLogs() {
	c := make(chan struct{})
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	r := record{done: c}
	select {
	case records <- r:
	case <-timer.C:
		return
	}
	select {
	case <-c:
	case <-timer.C:
	}
}
func logName(id string) string {
	if !taskIDPattern.MatchString(id) {
		id = "runtime"
	}
	return "core_" + sessionID + "_" + id + ".csv"
}

var secret = regexp.MustCompile("(?i)https?://|socks5://|authorization|bearer |token|password|://|[?&][^=]+=")

func safeField(s string) string {
	if len(s) > 512 || secret.MatchString(s) {
		return "[redacted]"
	}
	return s
}

// Terminal outcomes and severe levels get a separate small queue so a burst of
// progress records cannot push them out of the 512-slot buffer.
func urgentLog(level, event string) bool {
	if levels[level] >= levels["ERROR"] {
		return true
	}
	switch event {
	case "download_completed", "download_failed", "download_cancelled", "download_paused",
		"publish_completed", "cache_clean_completed", "core_stopped", "shutdown", "host_lost":
		return true
	}
	return false
}
func (t trace) emit(level, event, code string, fields map[string]any) {
	if !t.p.Enabled || t.root == "" || levels[level] < levels[t.p.Level] {
		return
	}
	r := record{t: t, level: level, event: event, code: code, fields: fields}
	select {
	case records <- r:
		return
	default:
	}
	if urgentLog(level, event) {
		select {
		case urgent <- r:
			return
		default:
		}
	}
	dropped.Add(1)
}
func (t trace) remove() {
	// Removal stays in the FIFO queue so earlier records of the same task are
	// written first and cannot recreate the log after cleanup.
	select {
	case records <- record{t: t, remove: true}:
	case <-time.After(time.Second):
	}
}
func logRuntime(root, event, code string) {
	defer flushLogs()
	trace{root: root, p: defaultLog()}.emit("ERROR", event, code, nil)
}

func writeRecord(r record, seq uint64) bool {
	t := r.t
	p := t.p
	dir := filepath.Join(t.root, "logs")
	row := make([]string, len(columns))
	copy(row, []string{"1", time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z"), fmt.Sprint(seq), r.level, version, sessionID, t.id, safeField(t.req), strings.SplitN(r.event, "_", 2)[0], r.event, r.code})
	for i := 11; i < len(row); i++ {
		if v := r.fields[columns[i]]; v != nil {
			row[i] = safeField(fmt.Sprint(v))
		}
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write(columns)
	w.Flush()
	header := buf.Len()
	_ = w.Write(row)
	w.Flush()
	if !r.remove && p.Console {
		select {
		case console <- buf.Bytes()[header:]:
		default:
		}
	}
	if !p.Enabled || !p.File || sessionID == "" {
		return true
	}
	if info, e := os.Lstat(dir); os.IsNotExist(e) {
		if r.remove {
			return true
		}
		if safeDir(dir) != nil {
			return false
		}
	} else if e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	path := filepath.Join(dir, logName(t.id))
	slot := func(i int) string {
		if i == 0 {
			return path
		}
		return strings.TrimSuffix(path, ".csv") + fmt.Sprintf(".%d.csv", i)
	}
	if r.remove {
		activeLogs.Delete(path)
		if taskIDPattern.MatchString(t.id) {
			for i := 0; i < p.Count; i++ {
				_ = os.Remove(slot(i))
			}
		}
		return true
	}
	data := buf.Bytes()
	if int64(len(data)) > p.Bytes {
		return false
	}
	if st, e := os.Lstat(path); e == nil {
		if !st.Mode().IsRegular() || !singleLink(path) {
			return false
		}
		if st.Size()+int64(len(data)-header) > p.Bytes {
			for i := p.Count - 1; i > 0; i-- {
				if e := os.Rename(slot(i-1), slot(i)); e != nil && !os.IsNotExist(e) {
					return false
				}
			}
			if p.Count == 1 && os.Remove(path) != nil {
				return false
			}
		} else if st.Size() > 0 {
			data = data[header:]
		}
	}
	file, e := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return false
	}
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		return false
	}
	switch r.event {
	case "download_completed", "download_failed", "download_cancelled", "version_compared", "internal_panic", "core_stopped", "cli_error":
		activeLogs.Delete(path)
	default:
		if !r.skipRetention {
			activeLogs.Store(path, struct{}{})
		}
	}
	if !r.skipRetention && enforceLogTotal(t.root, p) && time.Since(time.Unix(0, lastRetentionWarn.Load())) > time.Minute {
		lastRetentionWarn.Store(time.Now().UnixNano())
		trace{root: t.root, id: t.id, p: p}.emit("WARN", "log_retention_exceeded", "FileError",
			map[string]any{"detail": "active logs exceed max_total_mb; active files preserved"})
	}
	return true
}

type logEntry struct {
	path  string
	size  int64
	mtime time.Time
}

// enforceLogTotal removes the oldest inactive log series when the total exceeds
// max_total_mb. The cross-process try-lock prevents overlapping pruning, and
// only core_<session>_<series>.csv files are eligible. Active files and files
// belonging to other programs are never removed. It returns true only when the
// active logs themselves already exceed the limit, so the caller can warn once.
func enforceLogTotal(root string, p logPolicy) bool {
	if !p.Enabled || !p.File || p.TotalBytes <= 0 || root == "" {
		return false
	}
	retentionMu.Lock()
	defer retentionMu.Unlock()
	dir := filepath.Join(root, "logs")
	exceeded := false
	lock := filepath.Join(root, ".goupdate-logs.lock")
	_ = withTryFileLock(lock, func() error {
		entries, e := os.ReadDir(dir)
		if e != nil {
			return e
		}
		var candidates []logEntry
		var activeTotal int64
		for _, entry := range entries {
			name := entry.Name()
			if !logFilePattern.MatchString(name) {
				continue
			}
			path := filepath.Join(dir, name)
			st, e := os.Lstat(path)
			if e != nil || !st.Mode().IsRegular() || !singleLink(path) {
				continue
			}
			sid := name[5:37]
			pid, _ := strconv.ParseUint(sid[:8], 16, 32)
			if _, active := activeLogs.Load(path); active || sid != sessionID && pid > 0 && pid <= 0x7fffffff && !hostGone(int(pid)) {
				activeTotal += st.Size()
				continue
			}
			candidates = append(candidates, logEntry{path, st.Size(), st.ModTime()})
		}
		total := activeTotal
		for _, c := range candidates {
			total += c.size
		}
		if total <= p.TotalBytes {
			return nil
		}
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].mtime.Equal(candidates[j].mtime) {
				return candidates[i].path < candidates[j].path
			}
			return candidates[i].mtime.Before(candidates[j].mtime)
		})
		for _, c := range candidates {
			if total <= p.TotalBytes {
				break
			}
			if !ownedCSV(c.path) {
				continue
			}
			if e := os.Remove(c.path); e == nil {
				total -= c.size
			}
		}
		exceeded = activeTotal > p.TotalBytes
		return nil
	})
	return exceeded
}

func ownedCSV(path string) bool {
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || !singleLink(path) {
		return false
	}
	f, e := os.Open(path)
	if e != nil {
		return false
	}
	defer f.Close()
	header := strings.Join(columns, ",") + "\n"
	b := make([]byte, len(header))
	_, e = io.ReadFull(f, b)
	return e == nil && string(b) == header
}
