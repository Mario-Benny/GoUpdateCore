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
		if e == nil {
			if e = json.Unmarshal(b, &state); e != nil || state == nil {
				quarantine := fmt.Sprintf("%s.corrupt.%d", path, time.Now().UnixNano())
				if moveErr := os.Rename(path, quarantine); moveErr != nil {
					return fmt.Errorf("corrupt state: %w; quarantine: %v", e, moveErr)
				}
				state = map[string]any{"schema_version": 2}
				logRuntime(root, "state_recovered", "CorruptState")
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
		if state["schema_version"] != float64(2) && state["schema_version"] != 2 {
			return errors.New("unsupported state schema")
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
	b, err := readBounded(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{"schema_version": 2, "status": "idle"}, nil
	}
	if err != nil {
		return nil, err
	}
	var state map[string]any
	if err = json.Unmarshal(b, &state); err != nil {
		return nil, fmt.Errorf("%w: %w", errCorruptState, err)
	}
	if state["schema_version"] != float64(2) {
		return nil, errors.New("unsupported download state schema")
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

var errBusy = errors.New("busy: another download or clean is active")

func withStateLock(root string, fn func() error) error {
	dir := filepath.Join(root, "download")
	if e := safeDir(dir); e != nil {
		return e
	}
	return withFileLock(context.Background(), filepath.Join(dir, ".state.lock"), fn)
}

func withFileLock(ctx context.Context, path string, fn func() error) error {
	if fn == nil {
		return errors.New("nil state transaction")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := withTryFileLock(path, fn)
		if err != errBusy {
			return err
		}
		if time.Now().After(deadline) {
			return errors.New("file lock timeout")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}
func readBounded(path string) ([]byte, error) {
	st, e := os.Lstat(path)
	if e != nil {
		return nil, e
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("unsafe data file")
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if len(b) > 1<<20 {
		return nil, errors.New("data file exceeds 1 MiB")
	}
	return b, e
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
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return errors.New("unsafe directory")
	}
	return nil
}
func space(path string, n int64) error {
	free, e := freeBytes(path)
	if e != nil {
		return e
	}
	if n < 0 || uint64(n) > free {
		return errSpace
	}
	return nil
}

var errCorruptState = errors.New("corrupt download state")
var errCorruptResume = errors.New("corrupt resume state")

// Report an abandoned snapshot only after confirming there is no current owner.
// Re-read under the download lock to avoid labelling a newly finished task stale.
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
			return errors.New("unsafe lock file")
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	return platformTryLock(path, fn)
}
