package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"sync"
	"time"
)

const protocolVersion = 2
const maxTaskHistory = 100

// A task is admitted under mu before its goroutine starts; startGate ensures
// the accepted response is written before any task event can overtake it.
var taskIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

type ipcTask struct {
	Status             string             `json:"status"`
	Command            string             `json:"-"`
	TriggerCheckTaskID string             `json:"trigger_check_task_id,omitempty"`
	Result             any                `json:"result,omitempty"`
	Error              map[string]string  `json:"error,omitempty"`
	FinishedAt         int64              `json:"-"`
	Cancel             context.CancelFunc `json:"-"`
}
type ipcServer struct {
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
	progressMu   sync.Mutex
	lastProgress map[string]time.Time
}

func (s *ipcServer) write(v map[string]any) {
	v["protocol_version"] = protocolVersion
	b, _ := json.Marshal(v)
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	fmt.Fprintln(s.out, string(b))
}
func (s *ipcServer) error(id, code, msg string) {
	logRuntime(s.root, "ipc_error", code)
	s.write(map[string]any{"type": "response", "request_id": id, "success": false, "error": map[string]string{"code": code, "message": msg}})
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
	s.write(map[string]any{"type": "event", "event": "progress", "task_id": id, "data": map[string]any{"status": status, "downloaded_bytes": done, "total_bytes": total}})
}
func (s *ipcServer) finish(id string, err error, result any) {
	s.progressMu.Lock()
	delete(s.lastProgress, id)
	s.progressMu.Unlock()
	s.mu.Lock()
	task := s.tasks[id]
	if err != nil {
		if errors.Is(err, context.Canceled) {
			task.Status = "cancelled"
		} else {
			task.Status = "failed"
		}
		code := "DownloadError"
		if task.Command == "check" {
			code = "CheckError"
		}
		task.Error = map[string]string{"code": code, "message": err.Error()}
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
	defer s.wg.Done()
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
			go s.guardTask(autoID, func() { s.taskWithInfo(autoCtx, autoID, "download", params, core, policy, result.Resource) })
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

func (s *ipcServer) reserveAutoDownload(checkID string, result checkResult, policy corePolicy) (string, context.Context, string) {
	if !policy.AutoDownload || result.Status != "update_available" {
		return "", nil, ""
	}
	if result.Resource == nil {
		return "", nil, "no unique download resource"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return "", nil, "server closing"
	}
	for _, task := range s.tasks {
		if (task.Status == "running" || task.Status == "cancelling") && task.Command == "download" {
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
	s.autoKeys[key] = true
	s.tasks[id] = &ipcTask{Status: "running", Command: "download", TriggerCheckTaskID: checkID, Cancel: cancel}
	s.wg.Add(1)
	return id, ctx, ""
}

func (s *ipcServer) startConfiguredCheck() {
	user, core, err := loadConfig(s.root)
	if err != nil {
		s.write(map[string]any{"type": "event", "event": "ready", "data": map[string]any{"ready": false, "reason": err.Error()}})
		return
	}
	policy, err := parsePolicy(core)
	if err != nil {
		s.write(map[string]any{"type": "event", "event": "ready", "data": map[string]any{"ready": false, "reason": err.Error()}})
		return
	}
	params, err := resolveParams(user, nil, policy)
	if err != nil {
		s.write(map[string]any{"type": "event", "event": "ready", "data": map[string]any{"ready": false, "reason": err.Error()}})
		return
	}
	s.write(map[string]any{"type": "event", "event": "ready", "data": map[string]any{"ready": true, "auto_check": policy.AutoCheck}})
	if !policy.AutoCheck {
		return
	}
	id, err := newTaskID()
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.tasks[id] = &ipcTask{Status: "running", Command: "check", Cancel: cancel}
	s.wg.Add(1)
	s.mu.Unlock()
	s.write(map[string]any{"type": "event", "event": "auto_check_started", "task_id": id})
	go s.guardTask(id, func() { s.task(ctx, id, "check", params, core, policy) })
}
func (s *ipcServer) serve() {
	if s.tasks == nil {
		s.tasks = map[string]*ipcTask{}
	}
	if s.startup {
		s.startConfiguredCheck()
	}
	reader := bufio.NewReader(s.in)
	for {
		line, readErr := readLimitedLine(reader, 1024*1024)
		if errors.Is(readErr, errLineTooLong) {
			s.error("", "ValueError", "IPC request too large")
			continue
		}
		if len(line) == 0 && readErr != nil {
			break
		}
		var request struct {
			Protocol int            `json:"protocol_version"`
			Type     string         `json:"type"`
			ID       string         `json:"request_id"`
			Command  string         `json:"command"`
			Params   map[string]any `json:"params"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(line), &request); err != nil {
			s.error("", "ValueError", "invalid JSON or parameter types")
			continue
		}
		if request.Protocol != protocolVersion || request.Type != "request" || request.ID == "" {
			s.error(request.ID, "ValueError", "invalid protocol request")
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
			result = map[string]any{"engine_name": "GoUpdateCore", "engine_version": version, "protocol_version": protocolVersion}
		case "initialize":
			_, _, loadErr := loadConfig(s.root)
			result = map[string]any{"data_root": s.root, "ready": loadErr == nil}
			if loadErr != nil {
				result["reason"] = loadErr.Error()
			}
		case "get_status":
			state, readErr := readDownloadState(s.root)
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
				err = errors.New("URL or manifest_url required")
				break
			}
			s.mu.Lock()
			if s.closing {
				err = errors.New("server closing")
			} else {
				activeDownload := false
				for _, task := range s.tasks {
					if (task.Status == "running" || task.Status == "cancelling") && task.Command != "check" {
						if request.Command == "download" {
							activeDownload = true
						}
					}
				}
				if request.Command == "download" && activeDownload {
					err = errBusy
				}
			}
			if err == nil {
				var id string
				id, err = newTaskID()
				if err == nil {
					ctx, cancel := context.WithCancel(context.Background())
					s.tasks[id] = &ipcTask{Status: "running", Command: request.Command, Cancel: cancel}
					s.wg.Add(1)
					startGate = make(chan struct{})
					go s.guardTask(id, func() { <-startGate; s.task(ctx, id, request.Command, params, core, policy) })
					result = map[string]any{"task_id": id, "accepted": true}
				}
			}
			s.mu.Unlock()
		case "cancel":
			id, ok := request.Params["task_id"].(string)
			if !ok || !taskIDPattern.MatchString(id) {
				err = errors.New("invalid task_id")
				break
			}
			s.mu.Lock()
			task := s.tasks[id]
			if task == nil {
				err = errors.New("unknown task_id")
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
				err = errors.New("all must be boolean")
				break
			}
			dry, ok := request.Params["dry_run"].(bool)
			if !ok && request.Params["dry_run"] != nil {
				err = errors.New("dry_run must be boolean")
				break
			}
			s.mu.Lock()
			busy := false
			for _, task := range s.tasks {
				if (task.Status == "running" || task.Status == "cancelling") && task.Command != "check" {
					busy = true
				}
			}
			s.mu.Unlock()
			if busy {
				err = errBusy
				break
			}
			var cleaned cleanResult
			cleaned, err = runClean(s.root, all, dry)
			if err == nil {
				result = map[string]any{"paths": cleaned.Paths, "bytes": cleaned.Bytes, "dry_run": cleaned.DryRun}
			}
		case "shutdown":
			s.mu.Lock()
			s.closing = true
			for _, task := range s.tasks {
				if task.Status == "running" || task.Status == "cancelling" {
					task.Status = "cancelling"
					task.Cancel()
				}
			}
			s.mu.Unlock()
			s.wg.Wait()
			result = map[string]any{"shutdown_completed": true}
		default:
			err = errors.New("unknown command")
		}
		if err != nil {
			code := "ValueError"
			if errors.Is(err, errBusy) {
				code = "Busy"
			}
			s.error(request.ID, code, err.Error())
		} else {
			s.write(map[string]any{"type": "response", "request_id": request.ID, "success": true, "result": result})
			if startGate != nil {
				close(startGate)
			}
		}
		if request.Command == "shutdown" && err == nil {
			return
		}
	}
	s.mu.Lock()
	for _, task := range s.tasks {
		if task.Status == "running" || task.Status == "cancelling" {
			task.Cancel()
		}
	}
	s.mu.Unlock()
	s.wg.Wait()
}
func serve(root string) {
	(&ipcServer{root: root, in: os.Stdin, out: os.Stdout, startup: true}).serve()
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
			s.finish(id, errors.New("internal task error"), nil)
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
