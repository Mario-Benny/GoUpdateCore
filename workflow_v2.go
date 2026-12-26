package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

type downloadResult struct {
	TaskID              string       `json:"task_id"`
	Status              string       `json:"status"`
	Path                string       `json:"path"`
	Size                int64        `json:"size"`
	SHA256              string       `json:"sha256"`
	ExpectedSHA256      string       `json:"expected_sha256,omitempty"`
	ExpectedHashPresent bool         `json:"expected_hash_present"`
	ExpectedHashMatched bool         `json:"expected_hash_matched"`
	Resource            resourceInfo `json:"resource"`
	RequestedThreads    int          `json:"requested_threads"`
	ActualThreads       int          `json:"actual_threads"`
	DowngradeReason     string       `json:"downgrade_reason,omitempty"`
	ResumeResetReason   string       `json:"resume_reset_reason,omitempty"`
}

func newTaskID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}
func hashFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	h := sha256.New()
	if _, err = io.Copy(h, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func destinationPath(root, selected string) (string, error) {
	if selected == "" {
		return filepath.Join(root, "download"), nil
	}
	if filepath.IsAbs(selected) {
		return filepath.Clean(selected), nil
	}
	if filepath.VolumeName(selected) != "" {
		return "", errors.New("destination has an invalid volume prefix")
	}
	clean := filepath.Clean(selected)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("destination escapes data root")
	}
	return filepath.Join(root, clean), nil
}
func ensureDownloadDirs(root string) error {
	for _, dir := range []string{filepath.Join(root, "download"), filepath.Join(root, "download", "temp")} {
		if err := safeDir(dir); err != nil {
			return err
		}
		info, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("download directory is a link")
		}
	}
	return nil
}
func runDownloadTask(ctx context.Context, root string, params taskParams, core map[string]any, policy corePolicy, id string, progress progressFn, stage downloadStageFn) (downloadResult, error) {
	return runDownloadTaskResolved(ctx, root, params, core, policy, id, nil, progress, stage)
}

func runDownloadTaskResolved(ctx context.Context, root string, params taskParams, core map[string]any, policy corePolicy, id string, resolved *resourceInfo, progress progressFn, stage downloadStageFn) (result downloadResult, failure error) {
	if id == "" {
		var err error
		id, err = newTaskID()
		if err != nil {
			return result, err
		}
	}
	tr := tracing(ctx)
	tr.root = root
	tr.id = id
	tr.p = policy.Log
	tr.retries = policy.Retries
	ctx = context.WithValue(ctx, traceKey{}, tr)
	start := time.Now()
	tr.emit("INFO", "download_requested", "", map[string]any{"requested_connections": params.Threads})
	defer func() {
		if v := recover(); v != nil {
			tr.emit("FATAL", "internal_panic", "Internal", nil)
			flushLogs()
			panic(v)
		}
		fields := map[string]any{"duration_ms": time.Since(start).Milliseconds()}
		if failure != nil {
			d := diagnostic(failure)
			d["duration_ms"] = fields["duration_ms"]
			event := "download_failed"
			if errors.Is(failure, context.Canceled) {
				event = "download_cancelled"
			}
			tr.emit("ERROR", event, d["code"].(string), d)
			if policy.Log.ClearFail {
				tr.remove()
			}
		} else {
			tr.emit("INFO", "download_completed", "", fields)
			if policy.Log.ClearOK {
				tr.remove()
			}
		}
		flushLogs()
	}()
	prev := stage
	stage = func(s string, d, n int64) {
		if s != "download_completed" {
			tr.emit("INFO", s, "", map[string]any{"stage": s, "downloaded_bytes": d, "total_bytes": known(n)})
		}
		if prev != nil {
			prev(s, d, n)
		}
	}
	var info resourceInfo
	if resolved != nil {
		info = *resolved
	} else {
		var err error
		info, err = resolveResource(ctx, params, core, policy)
		if err != nil {
			return result, err
		}
	}
	if err := ensureDownloadDirs(root); err != nil {
		return result, err
	}
	destination, err := destinationPath(root, params.Destination)
	if err != nil {
		return result, err
	}
	for _, reserved := range []string{"download/temp", "data", "logs"} {
		rel, e := filepath.Rel(filepath.Join(root, reserved), destination)
		if e == nil && (rel == "." || filepath.IsLocal(rel)) {
			return result, errors.New("unsafe destination")
		}
	}
	if strings.EqualFold(destination, filepath.Join(root, "download")) && (strings.EqualFold(info.Name, "state.json") || strings.EqualFold(info.Name, ".download.lock") || strings.EqualFold(info.Name, ".state.lock")) {
		return result, errors.New("destination cannot be download/temp")
	}
	client, err := downloadClientFactory(core, policy.Hosts)
	if err != nil {
		return result, err
	}
	defer client.CloseIdleConnections()
	a := asset{Name: info.Name, URL: info.URL, Size: info.Size, SHA256: info.ExpectedSHA256}
	actualThreads := params.Threads
	downgradeReason := ""
	resumeResetReason := ""
	var received atomic.Int64
	err = withTryFileLock(filepath.Join(root, "download", ".download.lock"), func() error {
		tr.emit("INFO", "lock_acquired", "", nil)
		defer tr.emit("INFO", "lock_releasing", "", nil)
		if info.Size > policy.MaxSize {
			return errors.New("resource exceeds max_file_size_mb")
		}
		if err := updateState(root, map[string]any{"schema_version": 2, "status": "running", "task_id": id, "resource": info, "downloaded_bytes": 0, "total_bytes": info.Size}); err != nil {
			return err
		}
		if stage != nil {
			stage("download_started", 0, info.Size)
		}
		last := time.Time{}
		var previous int64
		track := func(done, total int64) {
			received.Store(done)
			if time.Since(last) >= time.Second {
				metrics := map[string]any{"downloaded_bytes": done, "total_bytes": known(total), "requested_connections": params.Threads, "actual_connections": actualThreads}
				if !last.IsZero() && done > previous {
					speed := float64(done-previous) / time.Since(last).Seconds()
					metrics["bytes_per_second"] = speed
					if total >= done {
						metrics["eta_seconds"] = float64(total-done) / speed
					}
				}
				last = time.Now()
				previous = done
				tr.emit("INFO", "download_progress", "", metrics)
			}
			if progress != nil {
				progress(done, total)
			}
		}
		report := func(n int, reason string) {
			if reason == "" && downgradeReason != "" {
				return
			}
			actualThreads, downgradeReason = n, reason
			fields := map[string]any{"actual_connections": n, "detail": reason}
			event := "download_connections"
			if reason != "" {
				event = "download_downgraded"
			}
			tr.emit("INFO", event, "", fields)
			if tr.notify != nil {
				tr.notify(event, fields)
			}
		}
		var path string
		var downloadErr error
		if info.Size < 0 {
			actualThreads = 1
			if params.Threads > 1 {
				downgradeReason = "resource size unknown; streaming uses one connection"
			}
			report(1, downgradeReason)
			var size int64
			path, size, downloadErr = streamUnknownSize(ctx, client, a, filepath.Join(root, "download"), destination, policy.MaxSize, policy.ClearTemp, track, stage)
			if downloadErr == nil {
				info.Size = size
			}
		} else {
			path, downloadErr = downloadWithSettingsDetailed(ctx, client, a, filepath.Join(root, "download"), destination, params.Threads, policy.Retries, policy.SHARequired, policy.VerifyETag, policy.ClearTemp, true, track, stage,
				report,
				func(reason string) { resumeResetReason = reason })
		}
		if downloadErr != nil {
			status := "failed"
			if errors.Is(downloadErr, context.Canceled) {
				status = "cancelled"
			}
			if stateErr := updateState(root, map[string]any{"status": status, "error": downloadErr.Error(), "downloaded_bytes": received.Load()}); stateErr != nil {
				return fmt.Errorf("%w; state: %v", downloadErr, stateErr)
			}

			return downloadErr
		}
		digest, hashErr := hashFile(path)
		if hashErr != nil {
			_ = updateState(root, map[string]any{"status": "failed", "error": hashErr.Error()})
			return hashErr
		}
		result = downloadResult{TaskID: id, Status: "completed", Path: path, Size: info.Size, SHA256: digest,
			ExpectedSHA256: info.ExpectedSHA256, ExpectedHashPresent: info.ExpectedSHA256 != "",
			ExpectedHashMatched: info.ExpectedSHA256 != "" && strings.EqualFold(digest, info.ExpectedSHA256), Resource: info,
			RequestedThreads: params.Threads, ActualThreads: actualThreads, DowngradeReason: downgradeReason, ResumeResetReason: resumeResetReason}
		if err := updateState(root, map[string]any{"status": "completed", "result": result, "downloaded_bytes": info.Size}); err != nil {
			logRuntime(root, "state_error", "PostPublishState")
		}
		if policy.ClearState {
			if err := clearDownloadState(root); err != nil {
				logRuntime(root, "state_error", "PostPublishCleanup")
			}
		}
		tr.emit("INFO", "publish_completed", "", nil)
		if stage != nil {
			stage("download_completed", info.Size, info.Size)
		}
		return nil
	})
	return result, err
}
func known(n int64) any {
	if n < 0 {
		return nil
	}
	return n
}

// A narrow seam lets tests use controlled HTTP servers without weakening production URL policy.
var downloadClientFactory = func(core map[string]any, hosts []any) (*http.Client, error) { return downloadClient(core, hosts) }
