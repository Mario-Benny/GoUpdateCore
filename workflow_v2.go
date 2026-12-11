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
		if err := os.MkdirAll(dir, 0700); err != nil {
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

func runDownloadTaskResolved(ctx context.Context, root string, params taskParams, core map[string]any, policy corePolicy, id string, resolved *resourceInfo, progress progressFn, stage downloadStageFn) (downloadResult, error) {
	var result downloadResult
	if id == "" {
		var err error
		id, err = newTaskID()
		if err != nil {
			return result, err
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
	if filepath.Clean(destination) == filepath.Join(root, "download", "temp") {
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
		if err := updateState(root, map[string]any{"schema_version": 2, "status": "running", "task_id": id, "resource": info, "downloaded_bytes": 0, "total_bytes": info.Size}); err != nil {
			return err
		}
		if stage != nil {
			stage("download_started", 0, info.Size)
		}
		track := func(done, total int64) {
			received.Store(done)
			if progress != nil {
				progress(done, total)
			}
		}
		var path string
		var downloadErr error
		if info.Size < 0 {
			actualThreads = 1
			if params.Threads > 1 {
				downgradeReason = "resource size unknown; streaming uses one connection"
			}
			var size int64
			path, size, downloadErr = streamUnknownSize(ctx, client, a, filepath.Join(root, "download"), destination, policy.MaxSize, policy.ClearTemp, track, stage)
			if downloadErr == nil {
				info.Size = size
			}
		} else {
			path, downloadErr = downloadWithSettingsDetailed(ctx, client, a, filepath.Join(root, "download"), destination, params.Threads, policy.Retries, policy.SHARequired, policy.VerifyETag, policy.ClearTemp, true, track, stage,
				func(n int, reason string) { actualThreads, downgradeReason = n, reason },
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
			logTask(root, id, status, "DownloadError")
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
		if policy.ClearLogs {
			err := os.Remove(filepath.Join(root, "logs", "task_"+id+".jsonl"))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				logRuntime(root, "cleanup_error", "PostPublishLog")
			}
		} else {
			logTask(root, id, "completed", "")
		}
		if stage != nil {
			stage("download_completed", info.Size, info.Size)
		}
		return nil
	})
	return result, err
}

// A narrow seam lets tests use controlled HTTP servers without weakening production URL policy.
var downloadClientFactory = func(core map[string]any, hosts []any) (*http.Client, error) { return downloadClient(core, hosts) }
