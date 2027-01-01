package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"
	"unicode/utf8"
)

const protocolVersion = 4
const maxTaskHistory = 100

var taskIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

type ipcTask struct {
	Request            string             `json:"request_id"`
	Progress           map[string]any     `json:"progress,omitempty"`
	Started            time.Time          `json:"-"`
	Last               time.Time          `json:"-"`
	Bytes              int64              `json:"-"`
	Connections        int                `json:"-"`
	Actual             int                `json:"-"`
	Attempt            int                `json:"-"`
	Reason             string             `json:"-"`
	Status             string             `json:"status"`
	Command            string             `json:"-"`
	TriggerCheckTaskID string             `json:"trigger_check_task_id,omitempty"`
	Result             any                `json:"result,omitempty"`
	Error              map[string]any     `json:"error,omitempty"`
	FinishedAt         int64              `json:"-"`
	Cancel             context.CancelFunc `json:"-"`
}
type ipcServer struct {
	seq          uint64
	lost         chan struct{}
	exit         string
	policy       corePolicy
	hostPID      int
	cleaned      []string
	root         string
	in           io.Reader
	out          io.Writer
	mu           sync.Mutex
	writeMu      sync.Mutex
	tasks        map[string]*ipcTask
	wg           sync.WaitGroup
	closing      bool
	startup      bool
	autoKeys     map[string]bool
	autoOrder    []string
	progressMu   sync.Mutex
	lastProgress map[string]time.Time
}

// write emits one JSON line. The production stdout is a closable pipe, so a
// timed-out write normally unblocks when the pipe is closed on shutdown. A
// custom non-closable Writer that never returns from Write can leave at most
// one blocked goroutine per timed-out write; custom integrations must provide
// a Writer that eventually returns or can be closed (M10 documented limit).
func (s *ipcServer) write(v map[string]any) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.lost != nil {
		select {
		case <-s.lost:
			return
		default:
		}
	}
	s.seq++
	v["seq"] = s.seq
	v["protocol_version"] = protocolVersion
	if id, ok := v["task_id"].(string); ok {
		s.mu.Lock()
		if t := s.tasks[id]; t != nil {
			v["request_id"] = t.Request
		}
		s.mu.Unlock()
	}
	b, err := json.Marshal(v)
	if err == nil {
		done := make(chan error, 1)
		go func() {
			n, e := s.out.Write(append(b, '\n'))
			if n != len(b)+1 && e == nil {
				e = io.ErrShortWrite
			}
			done <- e
		}()
		timer := time.NewTimer(time.Duration(max(1, s.policy.WriteTimeout)) * time.Second)
		defer timer.Stop()
		select {
		case err = <-done:
		case <-timer.C:
			err = io.ErrClosedPipe
		}
	}
	if err != nil && s.lost != nil {
		close(s.lost)
		if c, ok := s.out.(io.Closer); ok {
			go c.Close()
		}
	}
}

// eventForCode maps a stable IPC error code to the LOG event used for the
// diagnostic record. Busy and Cancelled are normal protocol outcomes and do
// not produce an error-level record by themselves.
func eventForCode(code string) string {
	switch code {
	case "ValueError", "ProtocolMismatch":
		return "INVALID_INPUT"
	case "ConfigNotInitialized", "ConfigMissing", "ConfigInvalidJSON", "ConfigInvalid", "ConfigSchemaMismatch", "ConfigReadFailed":
		return "CONFIG_INVALID"
	case "NetworkError", "HTTPError":
		return "NETWORK_ERROR"
	case "RateLimited":
		return "API_RATE_LIMITED"
	case "VerificationFailed":
		return "VERIFICATION_FAILED"
	case "DiskFull":
		return "DISK_FULL"
	case "FileError":
		return "FILE_ERROR"
	case "Internal":
		return "INTERNAL_ERROR"
	default:
		return ""
	}
}

func (s *ipcServer) error(id, code, msg string) {
	s.errorWith(id, code, msg, nil)
}

func (s *ipcServer) errorWith(id, code, msg string, extra map[string]any) {
	d := diagnosticForCode(code, msg)
	for k, v := range extra {
		d[k] = v
	}
	if ev := eventForCode(code); ev != "" {
		trace{root: s.root, p: s.policy.Log}.emit(ev, "code="+code+" message="+msg)
	}
	s.write(map[string]any{"type": "response", "request_id": id, "success": false, "error": d})
}
func (s *ipcServer) progress(id, status string, done, total int64) {
	if status == "download_progress" && (total <= 0 || done < total) {
		s.progressMu.Lock()
		if s.lastProgress == nil {
			s.lastProgress = make(map[string]time.Time)
		}
		if time.Since(s.lastProgress[id]) < 150*time.Millisecond {
			s.progressMu.Unlock()
			return
		}
		s.lastProgress[id] = time.Now()
		s.progressMu.Unlock()
	}
	data := map[string]any{"status": status, "stage": status, "downloaded_bytes": done, "total_bytes": nil, "bytes_per_second": nil, "eta_seconds": nil, "actual_connections": nil, "attempt": nil}
	if total > 0 {
		data["total_bytes"] = total
	}
	s.mu.Lock()
	if t := s.tasks[id]; t != nil {
		if status == "download_failed" || status == "download_cancelled" {
			data["downloaded_bytes"] = t.Bytes
			if t.Progress != nil {
				data["total_bytes"] = t.Progress["total_bytes"]
			}
		}
		if t.Actual > 0 {
			data["actual_connections"] = t.Actual
		}
		if t.Attempt > 0 {
			data["attempt"] = t.Attempt
		}
		if t.Reason != "" {
			data["downgrade_reason"] = t.Reason
		}
		data["requested_connections"] = t.Connections
		now := time.Now()
		if !t.Last.IsZero() && done > t.Bytes {
			rate := float64(done-t.Bytes) / now.Sub(t.Last).Seconds()
			if rate > 0 {
				data["bytes_per_second"] = rate
				if total >= done {
					data["eta_seconds"] = float64(total-done) / rate
				}
			}
		}
		t.Progress = data
		t.Last = now
		t.Bytes = done
	}
	s.mu.Unlock()
	s.write(map[string]any{"type": "event", "event": "progress", "task_id": id, "data": data})
}
func (s *ipcServer) finish(id string, err error, result any) {
	s.progressMu.Lock()
	delete(s.lastProgress, id)
	s.progressMu.Unlock()
	s.mu.Lock()
	task := s.tasks[id]
	if task == nil || task.FinishedAt != 0 {
		s.mu.Unlock()
		return
	}
	if task.Cancel != nil {
		task.Cancel()
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			task.Status = "cancelled"
		} else {
			task.Status = "failed"
		}
		task.Error = diagnostic(err)
	} else {
		task.Status = "completed"
		task.Result = result
	}
	task.FinishedAt = time.Now().UnixNano()
	snapshot := *task
	s.cleanupTasksLocked()
	s.mu.Unlock()
	s.write(map[string]any{"type": "event", "event": "task_finished", "task_id": id, "data": snapshot})
}
func (s *ipcServer) task(ctx context.Context, id, command string, params taskParams, core map[string]any, policy corePolicy) {
	s.taskWithInfo(ctx, id, command, params, core, policy, nil)
}

func (s *ipcServer) taskWithInfo(ctx context.Context, id, command string, params taskParams, core map[string]any, policy corePolicy, resolved *resourceInfo) {
	s.mu.Lock()
	task := s.tasks[id]
	if task == nil {
		s.mu.Unlock()
		return
	}
	task.Connections = params.Threads
	task.Started = time.Now()
	tr := trace{root: s.root, p: policy.Log}
	s.mu.Unlock()
	tr.notify = func(event string, data map[string]any) {
		s.mu.Lock()
		if n, ok := data["actual_connections"].(int); ok {
			task.Actual = n
			task.Reason, _ = data["detail"].(string)
		}
		if n, ok := data["attempt"].(int); ok {
			task.Attempt = max(task.Attempt, n)
		}
		s.mu.Unlock()
		if event != "download_attempt" {
			s.write(map[string]any{"type": "event", "task_id": id, "event": event, "data": data})
		}
	}
	ctx = context.WithValue(ctx, traceKey{}, tr)
	if command == "check" {
		result, err := runVersionCheck(ctx, s.root, params, core, policy)
		if err != nil {
			s.finish(id, err, nil)
			return
		}
		autoID, autoCtx, reason := s.reserveAutoDownload(id, result, policy)
		result.DownloadStarted = autoID != ""
		result.DownloadAttempted = autoID != ""
		s.finish(id, nil, result)
		s.write(map[string]any{"type": "event", "event": "version_check_result", "task_id": id, "data": result})
		if reason != "" {
			s.write(map[string]any{"type": "event", "event": "auto_download_skipped", "task_id": id, "data": map[string]any{"reason": reason}})
		}
		if autoID != "" {
			s.write(map[string]any{"type": "event", "event": "auto_download_started", "task_id": autoID, "data": map[string]any{"trigger_check_task_id": id}})
			go s.runGuarded(autoID, func() { s.taskWithInfo(autoCtx, autoID, "download", params, core, policy, result.Resource) })
		}
		return
	}
	result, err := runDownloadTaskResolved(ctx, s.root, params, core, policy, id, resolved,
		func(done, total int64) { s.progress(id, "download_progress", done, total) },
		func(status string, done, total int64) { s.progress(id, status, done, total) })
	if err != nil {
		status := "download_failed"
		if errors.Is(err, context.Canceled) {
			status = "download_cancelled"
		}
		s.progress(id, status, 0, 0)
		s.finish(id, err, nil)
		return
	}
	s.finish(id, nil, result)
}

// admitLocked applies the shared H2 admission rules. It must be called with
// s.mu held. At most one active check per IPC session and one active download
// per runtime root are allowed; status, cancel, heartbeat and shutdown are not
// subject to these limits.
func (s *ipcServer) admitLocked(command string) error {
	if s.closing {
		return tagErr(errBusy, "server closing")
	}
	if len(s.tasks) >= maxTaskHistory+16 {
		return tagErr(errBusy, "task capacity reached")
	}
	for _, task := range s.tasks {
		if task == nil || task.Status != "running" && task.Status != "cancelling" {
			continue
		}
		if command == "check" && task.Command == "check" {
			return tagErr(errBusy, "another check is already active")
		}
		if command == "download" && task.Command == "download" {
			return tagErr(errBusy, "another download is active")
		}
	}
	return nil
}

func (s *ipcServer) reserveAutoDownload(checkID string, result checkResult, policy corePolicy) (string, context.Context, string) {
	if !policy.AutoDownload || result.Status != "update_available" {
		return "", nil, ""
	}
	if result.Resource == nil {
		return "", nil, "no unique download resource"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	checkTask := s.tasks[checkID]
	if checkTask == nil {
		return "", nil, "unknown check task"
	}
	if s.closing {
		return "", nil, "server closing"
	}
	if checkTask.Status == "cancelling" {
		return "", nil, "check cancelled"
	}
	if len(s.tasks) >= maxTaskHistory+16 {
		return "", nil, "task capacity reached"
	}
	for _, task := range s.tasks {
		if task != nil && (task.Status == "running" || task.Status == "cancelling") && task.Command == "download" {
			return "", nil, "busy"
		}
	}
	if s.autoKeys == nil {
		s.autoKeys = map[string]bool{}
	}
	key := result.Resource.URL + "\x00" + result.LatestVersion
	if s.autoKeys[key] {
		return "", nil, "already submitted"
	}
	id, err := newTaskID()
	if err != nil {
		return "", nil, err.Error()
	}
	ctx, cancel := context.WithCancel(context.Background())
	// M12: deterministic insertion-order eviction of the oldest auto key.
	for len(s.autoOrder) >= maxTaskHistory {
		oldest := s.autoOrder[0]
		s.autoOrder = s.autoOrder[1:]
		delete(s.autoKeys, oldest)
	}
	s.autoKeys[key] = true
	s.autoOrder = append(s.autoOrder, key)
	s.tasks[id] = &ipcTask{Request: checkTask.Request, Status: "running", Command: "download", TriggerCheckTaskID: checkID, Cancel: cancel}
	s.wg.Add(1)
	return id, ctx, ""
}

// failStartup emits one structured ready failure and marks the IPC process
// for a consistent configuration-failure exit.
func (s *ipcServer) failStartup(err error) {
	tr := trace{root: s.root, p: s.policy.Log}
	tr.emit("CONFIG_INVALID", errorDetail(err))
	tr.emit("CORE_START_FAILED", errorDetail(err))
	finalizeLog(s.root)
	s.write(map[string]any{"type": "event", "event": "ready", "data": map[string]any{"ready": false, "error": diagnostic(err)}})
	s.exit = "config_error"
}

func (s *ipcServer) startConfiguredCheck(core map[string]any, policy corePolicy, params taskParams) {
	if !policy.AutoCheck {
		return
	}
	id, err := newTaskID()
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	if admitErr := s.admitLocked("check"); admitErr != nil {
		s.mu.Unlock()
		cancel()
		return
	}
	s.tasks[id] = &ipcTask{Status: "running", Command: "check", Cancel: cancel}
	s.wg.Add(1)
	s.mu.Unlock()
	s.write(map[string]any{"type": "event", "event": "auto_check_started", "task_id": id})
	go s.runGuarded(id, func() { s.task(ctx, id, "check", params, core, policy) })
}

func (s *ipcServer) serve() {
	if s.tasks == nil {
		s.tasks = map[string]*ipcTask{}
	}
	s.lost = make(chan struct{})
	s.policy, _ = parsePolicy(nil)
	var core map[string]any
	var policy corePolicy
	var params taskParams
	if s.startup {
		user, loaded, err := loadConfig(s.root)
		core = loaded
		if err == nil {
			policy, err = parsePolicy(core)
			if err == nil {
				s.policy = policy
				params, err = resolveParams(user, nil, policy)
			}
		}
		if err != nil {
			s.failStartup(err)
			return
		}
	}
	tr := trace{root: s.root, p: s.policy.Log}
	tr.emit("CORE_STARTED", "")
	tr.emit("CONFIG_LOADED", "")
	defer func() {
		switch s.exit {
		case "shutdown", "stdin_eof":
			tr.emit("HOST_DISCONNECTED", "reason="+s.exit)
			tr.emit("CORE_EXITED", "reason="+s.exit)
		default:
			tr.emit("HOST_LOST", "reason="+s.exit)
		}
		finalizeLog(s.root)
	}()
	if s.startup {
		s.write(map[string]any{"type": "event", "event": "ready", "data": map[string]any{"ready": true, "auto_check": policy.AutoCheck, "engine_name": engineName, "engine_version": version, "protocol_version": protocolVersion, "config_schema": configSchema, "log_schema": logSchema, "commands": []string{"get_version", "heartbeat", "get_status", "check", "download", "cancel", "clean", "shutdown"}, "capabilities": []string{"range", "resume", "sha256", "ed25519", "release_notes", "log_v1"}}})
		s.startConfiguredCheck(core, policy, params)
	}
	type input struct {
		line []byte
		err  error
	}
	lines := make(chan input)
	stop := make(chan struct{})
	defer close(stop)
	if c, ok := s.in.(io.Closer); ok {
		defer func() { go c.Close() }()
	}
	go func() {
		reader := bufio.NewReader(s.in)
		for {
			b, e := readLimitedLine(reader, 1<<20)
			select {
			case lines <- input{b, e}:
			case <-stop:
				return
			}
			if e != nil && e != errLineTooLong {
				return
			}
		}
	}()
	interval := time.Duration(s.policy.Heartbeat) * time.Second
	timer := time.NewTimer(interval)
	defer timer.Stop()
	var heartbeat <-chan time.Time
	if interval > 0 {
		heartbeat = timer.C
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	lastHost := hostAlive
loop:
	for {
		var line []byte
		var readErr error
		select {
		case <-s.lost:
			s.exit = "stdout_failure"
			break loop
		case <-heartbeat:
			tr.emit("HEARTBEAT_TIMEOUT", "")
			s.exit = "heartbeat_timeout"
			break loop
		case <-tick.C:
			if s.hostPID > 0 {
				switch hostGone(s.hostPID) {
				case hostExited:
					s.exit = "host_exited"
					break loop
				case hostUnknown:
					if lastHost != hostUnknown {
						tr.emit("HOST_MONITOR_UNAVAILABLE", "host process state cannot be determined")
					}
					lastHost = hostUnknown
				default:
					lastHost = hostAlive
				}
			}
			continue
		case in := <-lines:
			line, readErr = in.line, in.err
		}
		if errors.Is(readErr, errLineTooLong) {
			s.error("", "ValueError", "IPC request too large")
			continue
		}
		if readErr != nil {
			s.exit = "stdin_error"
			if readErr == io.EOF {
				s.exit = "stdin_eof"
			}
			break
		}
		var request struct {
			Protocol int            `json:"protocol_version"`
			Type     string         `json:"type"`
			ID       string         `json:"request_id"`
			Command  string         `json:"command"`
			Params   map[string]any `json:"params"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(line), &request); err != nil || !utf8.Valid(line) {
			s.error("", "ValueError", "invalid JSON frame or parameter types")
			continue
		}
		if request.Protocol != protocolVersion {
			s.errorWith(request.ID, "ProtocolMismatch", fmt.Sprintf("unsupported protocol_version %d; supported protocol_version is %d", request.Protocol, protocolVersion), map[string]any{"supported_protocol_version": protocolVersion})
			continue
		}
		if request.Type != "request" || request.ID == "" || len(request.ID) > 128 {
			s.error(request.ID, "ValueError", "invalid IPC request fields")
			continue
		}
		if request.Params == nil {
			request.Params = map[string]any{}
		}
		var result map[string]any
		var err error
		var startGate chan struct{}
		switch request.Command {
		case "get_version":
			result = versionInfo()
		case "heartbeat":
			if interval > 0 {
				timer.Reset(interval)
			}
			tr.emit("HEARTBEAT_RECEIVED", "")
			result = map[string]any{"alive": true}
		case "get_status":
			state, readErr := observedState(s.root)
			if readErr != nil {
				err = readErr
				break
			}
			s.mu.Lock()
			snapshot := map[string]ipcTask{}
			for id, task := range s.tasks {
				snapshot[id] = *task
			}
			s.mu.Unlock()
			result = map[string]any{"tasks": snapshot, "state": state}
		case "check", "download":
			var user, core map[string]any
			user, core, err = loadConfig(s.root)
			if err != nil {
				break
			}
			policy, policyErr := parsePolicy(core)
			if policyErr != nil {
				err = policyErr
				break
			}
			params, paramErr := resolveParams(user, request.Params, policy)
			if paramErr != nil {
				err = paramErr
				break
			}
			if request.Command == "download" && params.URL == "" && params.ManifestURL == "" {
				err = inputErr("URL or manifest_url required")
				break
			}
			s.mu.Lock()
			if admitErr := s.admitLocked(request.Command); admitErr != nil {
				err = admitErr
			} else {
				var id string
				id, err = newTaskID()
				if err == nil {
					ctx, cancel := context.WithCancel(context.Background())
					s.tasks[id] = &ipcTask{Request: request.ID, Status: "running", Command: request.Command, Cancel: cancel}
					s.wg.Add(1)
					startGate = make(chan struct{})
					go s.runGuarded(id, func() { <-startGate; s.task(ctx, id, request.Command, params, core, policy) })
					result = map[string]any{"task_id": id, "accepted": true}
				}
			}
			s.mu.Unlock()
		case "cancel":
			id, ok := request.Params["task_id"].(string)
			if !ok || !taskIDPattern.MatchString(id) {
				err = inputErr("invalid task_id")
				break
			}
			s.mu.Lock()
			task := s.tasks[id]
			if task == nil {
				err = inputErr("unknown task_id")
			} else if task.Status == "running" || task.Status == "cancelling" {
				task.Status = "cancelling"
				task.Cancel()
				result = map[string]any{"task_id": id, "status": "cancelling", "cancel_requested": true}
			} else {
				result = map[string]any{"task_id": id, "status": task.Status, "cancel_requested": false}
			}
			s.mu.Unlock()
		case "clean":
			all, ok := request.Params["all"].(bool)
			if !ok && request.Params["all"] != nil {
				err = inputErr("all must be boolean")
				break
			}
			dry, ok := request.Params["dry_run"].(bool)
			if !ok && request.Params["dry_run"] != nil {
				err = inputErr("dry_run must be boolean")
				break
			}
			s.mu.Lock()
			busy := false
			for _, task := range s.tasks {
				if task != nil && (task.Status == "running" || task.Status == "cancelling") && task.Command == "download" {
					busy = true
				}
			}
			s.mu.Unlock()
			if busy {
				err = errBusy
				break
			}
			var cleaned cleanResult
			cleaned, err = runCleanWithPolicy(s.root, all, dry, s.policy.ClearTemp)
			if err == nil {
				tr.emit("CACHE_CLEANED", fmt.Sprintf("paths=%d bytes=%d dry_run=%v", len(cleaned.Paths), cleaned.Bytes, dry))
				if !dry {
					s.cleaned = append(s.cleaned, cleaned.Paths...)
				}
				result = map[string]any{"paths": cleaned.Paths, "bytes": cleaned.Bytes, "dry_run": cleaned.DryRun}
			}
		case "shutdown":
			s.mu.Lock()
			s.closing = true
			for _, task := range s.tasks {
				if task != nil && (task.Status == "running" || task.Status == "cancelling") {
					task.Status = "cancelling"
					task.Cancel()
				}
			}
			s.mu.Unlock()
			s.wg.Wait()
			s.exit = "shutdown"
			result = s.summary()
		default:
			err = inputErr("unknown command")
		}
		if err != nil {
			code := "ValueError"
			if d := diagnostic(err); d["code"] != nil {
				code = d["code"].(string)
			}
			s.error(request.ID, code, err.Error())
		} else {
			s.write(map[string]any{"type": "response", "request_id": request.ID, "success": true, "result": result})
			if request.Command == "heartbeat" {
				tr.emit("HEARTBEAT_SENT", "")
			}
			if startGate != nil {
				close(startGate)
			}
		}
		if request.Command == "shutdown" && err == nil {
			return
		}
	}
	s.mu.Lock()
	s.closing = true
	for _, task := range s.tasks {
		if task != nil && (task.Status == "running" || task.Status == "cancelling") {
			task.Cancel()
		}
	}
	s.mu.Unlock()
	s.wg.Wait()
	s.write(map[string]any{"type": "event", "event": "shutdown", "data": s.summary()})
}
func (s *ipcServer) runGuarded(id string, fn func()) { defer s.wg.Done(); s.guardTask(id, fn) }
func (s *ipcServer) summary() map[string]any {
	var cancelled, kept, resume []string
	for id, t := range s.tasks {
		if t.Status == "cancelled" {
			cancelled = append(cancelled, id)
		}
		if r, ok := t.Result.(downloadResult); ok {
			kept = append(kept, r.Path)
		}
	}
	paths, _ := filepath.Glob(filepath.Join(s.root, "download", "temp", "task_*"))
	for _, p := range paths {
		if ok, _ := validTaskCache(p); ok {
			resume = append(resume, p)
		}
	}
	return map[string]any{"shutdown_completed": true, "reason": s.exit, "cancelled": cancelled, "retained": kept, "resumable": resume, "cleaned": s.cleaned}
}

var errLineTooLong = errors.New("line too long")

func readLimitedLine(r *bufio.Reader, limit int) ([]byte, error) {
	var b bytes.Buffer
	tooLong := false
	for {
		part, err := r.ReadSlice('\n')
		if !tooLong {
			if b.Len()+len(part) > limit {
				tooLong = true
			} else {
				b.Write(part)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if tooLong {
			return nil, errLineTooLong
		}
		return b.Bytes(), err
	}
}
func (s *ipcServer) guardTask(id string, fn func()) {
	defer func() {
		if recover() != nil {
			trace{root: s.root, p: s.policy.Log}.emit("INTERNAL_ERROR", "panic recovered in IPC task")
			s.finish(id, tagErr(errInternal, "internal task error"), nil)
		}
	}()
	fn()
}
func (s *ipcServer) cleanupTasksLocked() {
	type item struct {
		id string
		at int64
	}
	var old []item
	for id, task := range s.tasks {
		if task.Status == "completed" || task.Status == "cancelled" || task.Status == "failed" {
			old = append(old, item{id, task.FinishedAt})
		}
	}
	if len(old) <= maxTaskHistory {
		return
	}
	sort.Slice(old, func(i, j int) bool { return old[i].at < old[j].at })
	for _, v := range old[:len(old)-maxTaskHistory] {
		delete(s.tasks, v.id)
	}
}
