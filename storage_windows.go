//go:build windows

package main

import (
	"os"

	"syscall"

	"unsafe"
)

var lockProc = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")
var unlockProc = syscall.NewLazyDLL("kernel32.dll").NewProc("UnlockFileEx")

func platformTryLock(path string, fn func() error) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	var overlapped syscall.Overlapped
	result, _, callErr := lockProc.Call(f.Fd(), 3, 0, 1, 0, uintptr(unsafe.Pointer(&overlapped)))
	if result == 0 {
		if callErr != syscall.Errno(33) {
			return callErr
		}
		return errBusy
	}
	defer unlockProc.Call(f.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(&overlapped)))
	return fn()
}
