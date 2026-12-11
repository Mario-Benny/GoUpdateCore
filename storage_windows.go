//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"
)

var lockProc = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")
var unlockProc = syscall.NewLazyDLL("kernel32.dll").NewProc("UnlockFileEx")
var errBusy = errors.New("busy: another download or clean is active")

// withTryFileLock never waits: competing work returns errBusy so the caller can
// report a single active task instead of queueing an implicit second download.
func withTryFileLock(path string, fn func() error) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	var overlapped syscall.Overlapped
	result, _, _ := lockProc.Call(f.Fd(), 3, 0, 1, 0, uintptr(unsafe.Pointer(&overlapped)))
	if result == 0 {
		return errBusy
	}
	defer unlockProc.Call(f.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(&overlapped)))
	return fn()
}

// withStateLock waits up to five seconds: state writes are short transactions
// that must serialize with the killed-owner recovery case, unlike task locks.
func withStateLock(root string, fn func() error) error {
	dir := filepath.Join(root, "download")
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	return withFileLock(context.Background(), filepath.Join(dir, ".state.lock"), fn)
}
func withFileLock(ctx context.Context, path string, fn func() error) error {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	var overlapped syscall.Overlapped
	deadline := time.Now().Add(5 * time.Second)
	for {
		r, _, callErr := lockProc.Call(f.Fd(), 3, 0, 1, 0, uintptr(unsafe.Pointer(&overlapped)))
		if r != 0 {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("file lock timeout: %v", callErr)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
	defer unlockProc.Call(f.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(&overlapped)))
	if fn == nil {
		return errors.New("nil state transaction")
	}
	return fn()
}
