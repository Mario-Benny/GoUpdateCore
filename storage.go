package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

func updateState(root string, patch map[string]any) error {
	return withStateLock(root, func() error {
		path := filepath.Join(root, "download", "state.json")
		state := map[string]any{"schema_version": 2}
		b, e := readBounded(path)
		corrupt := false
		if e == nil {
			if e = json.Unmarshal(b, &state); e != nil || state == nil {
				corrupt = true
			}
		} else if errors.Is(e, errTooLarge) {
			corrupt = true
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
		if corrupt {
			if err := quarantineCorruptState(root, path); err != nil {
				return err
			}
			state = map[string]any{"schema_version": 2}
		}
		if state["schema_version"] != float64(2) && state["schema_version"] != 2 {
			return tagErr(errInput, "unsupported state schema")
		}
		if patch["status"] == "running" {
			state = map[string]any{"schema_version": 2}
		}
		for k, v := range patch {
			state[k] = v
		}
		return atomicJSON(path, state)
	})
}

func readDownloadState(root string) (map[string]any, error) {
	path := filepath.Join(root, "download", "state.json")
	if err := checkExistingDir(filepath.Dir(path)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	b, err := readBounded(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{"schema_version": 2, "status": "idle"}, nil
	}
	if errors.Is(err, errTooLarge) {
		return nil, tagErr(errCorruptState, "state file exceeds 1 MiB")
	}
	if err != nil {
		return nil, err
	}
	var state map[string]any
	if err = json.Unmarshal(b, &state); err != nil || state == nil {
		return nil, fmt.Errorf("%w: %v", errCorruptState, err)
	}
	if state["schema_version"] != float64(2) {
		return nil, tagErr(errInput, "unsupported download state schema")
	}
	return state, nil
}

func clearDownloadState(root string) error {
	return withStateLock(root, func() error {
		err := os.Remove(filepath.Join(root, "download", "state.json"))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	})
}

func withStateLock(root string, fn func() error) error {
	dir := filepath.Join(root, "download")
	if e := safeDir(dir); e != nil {
		return e
	}
	return withFileLock(context.Background(), filepath.Join(dir, ".state.lock"), fn)
}

func withFileLock(ctx context.Context, path string, fn func() error) error {
	if fn == nil {
		return inputErr("nil state transaction")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := withTryFileLock(path, fn)
		if !errors.Is(err, errBusy) {
			return err
		}
		if time.Now().After(deadline) {
			return tagErr(errBusy, "file lock timeout")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

const maxDataFileBytes = 1 << 20

// quarantineCorruptState isolates a confirmed corrupt state file while the
// caller holds the state lock. Unsafe paths are refused rather than moved.
func quarantineCorruptState(root, path string) error {
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || redirected(st) {
		return tagErr(errFile, "unsafe state path")
	}
	quarantine := fmt.Sprintf("%s.corrupt.%d", path, time.Now().UnixNano())
	if err := os.Rename(path, quarantine); err != nil {
		return fmt.Errorf("%w: corrupt state quarantine failed: %v", errCorruptState, err)
	}
	logRuntime(root, "STATE_CORRUPTED", "quarantined="+filepath.Base(quarantine))
	return nil
}

// readBounded reads an internal data file through a read-only, no-follow
// handle whose type is validated. It never opens the path for writing.
func readBounded(path string) ([]byte, error) {
	f, e := openReadOnlyNoFollow(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, maxDataFileBytes+1))
	if len(b) > maxDataFileBytes {
		return nil, fmt.Errorf("%w: %w", errFile, errTooLarge)
	}
	if e != nil {
		return nil, e
	}
	return b, nil
}

func safeDir(path string) error {
	path = filepath.Clean(path)
	parent := filepath.Dir(path)
	if parent != path {
		if e := safeDir(parent); e != nil {
			return e
		}
	}
	st, e := os.Lstat(path)
	if os.IsNotExist(e) {
		if e = os.Mkdir(path, 0700); e != nil && !os.IsExist(e) {
			return e
		}
		st, e = os.Lstat(path)
	}
	if e != nil {
		return e
	}
	if !st.IsDir() || redirected(st) {
		return tagErr(errFile, "unsafe directory")
	}
	return nil
}

var checkSpace = space

func space(path string, n int64) error {
	free, e := freeBytes(path)
	if e != nil {
		return tagErr(errFile, "cannot determine free disk space: %v", e)
	}
	if n < 0 || uint64(n) > free {
		return errSpace
	}
	return nil
}

// observedState reports a running state as interrupted only when no live
// download lock owner exists.
func observedState(root string) (map[string]any, error) {
	state, err := readDownloadState(root)
	if err != nil || state["status"] != "running" {
		return state, err
	}
	err = withTryFileLock(filepath.Join(root, "download", ".download.lock"), func() error {
		current, e := readDownloadState(root)
		if e != nil {
			return e
		}
		if current["status"] == "running" {
			current["status"] = "interrupted"
		}
		state = current
		return nil
	})
	if errors.Is(err, errBusy) {
		return state, nil
	}
	return state, err
}

func withTryFileLock(path string, fn func() error) error {
	st, e := os.Lstat(path)
	if e == nil {
		if !st.Mode().IsRegular() || !singleLink(path) {
			return tagErr(errFile, "unsafe lock file")
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	return platformTryLock(path, fn)
}

// checkExistingDir validates each existing ancestor without creating directories.
func checkExistingDir(path string) error {
	path = filepath.Clean(path)
	if parent := filepath.Dir(path); parent != path {
		if err := checkExistingDir(parent); err != nil {
			return err
		}
	}
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.IsDir() || redirected(st) {
		return tagErr(errFile, "unsafe runtime directory: %s", path)
	}
	return nil
}
