package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"sync/atomic"
)

type downloadResult struct {
	TaskID              string               `json:"task_id"`
	Status              string               `json:"status"`
	Path                string               `json:"path"`
	Size                int64                `json:"size"`
	SHA256              string               `json:"sha256"`
	ExpectedSHA256      string               `json:"expected_sha256,omitempty"`
	ExpectedHashPresent bool                 `json:"expected_hash_present"`
	Verification        downloadVerification `json:"verification"`
	Warnings            []string             `json:"warnings,omitempty"`
	ExpectedHashMatched bool                 `json:"expected_hash_matched"`
	Resource            resourceInfo         `json:"resource"`
	RequestedThreads    int                  `json:"requested_threads"`
	ActualThreads       int                  `json:"actual_threads"`
	DowngradeReason     string               `json:"downgrade_reason,omitempty"`
	ResumeResetReason   string               `json:"resume_reset_reason,omitempty"`
}

type downloadVerification struct {
	Size              string `json:"size"`
	SHA256            string `json:"sha256"`
	ManifestSignature string `json:"manifest_signature"`
}

func newTaskID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", tagErr(errInternal, "cannot generate task id: %v", err)
	}
	return hex.EncodeToString(id[:]), nil
}
func ensureDownloadDirs(root string) error {
	for _, dir := range []string{filepath.Join(root, "download"), filepath.Join(root, "download", "temp")} {
		if err := safeDir(dir); err != nil {
			return err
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
	tr.p = policy.Log
	tr.retries = policy.Retries
	ctx = context.WithValue(ctx, traceKey{}, tr)
	defer func() {
		if v := recover(); v != nil {
			tr.emit("INTERNAL_ERROR", "panic during download task")
			panic(v)
		}
		if failure != nil {
			tr.emit(eventForError(failure, "DOWNLOAD_FAILED"), errorDetail(failure))
		} else {
			tr.emit("DOWNLOAD_COMPLETED", "")
		}
	}()
	prev := stage
	stage = func(s string, d, n int64) {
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
	// Re-check the digest requirement for pre-resolved resources and for the
	// unknown-length streaming branch, which both skip resolveResource here.
	if err := validateExpectedHash(info.ExpectedSHA256, policy.SHARequired); err != nil {
		return result, err
	}
	if err := ensureDownloadDirs(root); err != nil {
		return result, err
	}
	downloadDir := filepath.Join(root, "download")
	if _, err := downloadTarget(downloadDir, info.Name); err != nil {
		return result, err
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
		if info.Size > policy.MaxSize {
			return inputErr("resource exceeds max_file_size_mb")
		}
		if policy.ClearTemp {
			if cleaned, cleanErr := sweepDeliveredTaskCaches(root); cleanErr != nil {
				tr.emit("CLEANUP_FAILED", "orphaned cache cleanup failed: "+cleanErr.Error())
			} else if len(cleaned) > 0 {
				tr.emit("CACHE_CLEANED", fmt.Sprintf("paths=%d orphaned=true", len(cleaned)))
			}
		}
		if err := updateState(root, map[string]any{"schema_version": 2, "status": "running", "task_id": id, "resource": info, "downloaded_bytes": 0, "total_bytes": info.Size}); err != nil {
			return err
		}
		tr.emit("DOWNLOAD_STARTED", "name="+info.Name)
		if stage != nil {
			stage("download_started", 0, info.Size)
		}
		track := func(done, total int64) {
			received.Store(done)
			if progress != nil {
				progress(done, total)
			}
		}
		reported := false
		lastDowngrade := ""
		report := func(n int, reason string) {
			if reason == "" && downgradeReason != "" {
				return
			}
			if reason == "" && reported && n == actualThreads {
				return
			}
			actualThreads, downgradeReason = n, reason
			fields := map[string]any{"actual_connections": n, "detail": reason}
			if reason != "" && reason != lastDowngrade {
				lastDowngrade = reason
				tr.emit("CONNECTION_DOWNGRADED", fmt.Sprintf("requested=%d actual=%d reason=%s", params.Threads, n, reason))
			}
			if tr.notify != nil {
				tr.notify("download_connections", fields)
			}
			reported = true
		}
		var published publishedFile
		var downloadErr error
		if info.Size < 0 {
			actualThreads = 1
			if params.Threads > 1 {
				downgradeReason = "resource size unknown; streaming uses one connection"
			}
			report(1, downgradeReason)
			published, downloadErr = streamUnknownSize(ctx, client, a, downloadDir, policy.MaxSize, policy.ClearTemp, track, stage)
		} else {
			published, downloadErr = downloadWithSettingsDetailed(ctx, client, a, downloadDir, params.Threads, policy.Retries, policy.SHARequired, policy.VerifyETag, policy.ClearTemp, true, track, stage,
				report,
				func(reason string) { resumeResetReason = reason })
		}
		if downloadErr != nil {
			status := "failed"
			if errors.Is(downloadErr, context.Canceled) {
				status = "cancelled"
			}
			if stateErr := updateState(root, map[string]any{"status": status, "error": safeField(downloadErr.Error()), "downloaded_bytes": received.Load()}); stateErr != nil {
				logRuntime(root, "CLEANUP_FAILED", "download failure state update failed: "+stateErr.Error())
				return fmt.Errorf("%w; state: %v", downloadErr, stateErr)
			}
			return downloadErr
		}
		info.Size = published.size
		verification := downloadVerification{Size: "passed", SHA256: "skipped", ManifestSignature: "skipped"}
		if info.ExpectedSHA256 != "" {
			verification.SHA256 = "passed"
		}
		if info.Signed {
			verification.ManifestSignature = "passed"
		}
		result = downloadResult{TaskID: id, Status: "completed", Path: published.path, Size: published.size, SHA256: published.digest,
			ExpectedSHA256: info.ExpectedSHA256, ExpectedHashPresent: info.ExpectedSHA256 != "", ExpectedHashMatched: verification.SHA256 == "passed",
			Verification: verification, Warnings: published.warnings, Resource: info, RequestedThreads: params.Threads, ActualThreads: actualThreads,
			DowngradeReason: downgradeReason, ResumeResetReason: resumeResetReason}
		if err := updateState(root, map[string]any{"status": "completed", "result": result, "downloaded_bytes": info.Size}); err != nil {
			result.Warnings = append(result.Warnings, "state_update_failed")
			tr.emit("CLEANUP_FAILED", "post-publish state update failed: "+err.Error())
		}
		if policy.ClearState {
			if err := clearDownloadState(root); err != nil {
				result.Warnings = append(result.Warnings, "state_cleanup_failed")
				tr.emit("CLEANUP_FAILED", "post-publish state cleanup failed: "+err.Error())
			}
		}
		if stage != nil {
			stage("download_completed", info.Size, info.Size)
		}
		return nil
	})
	if err != nil {
		failure = err
	}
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
