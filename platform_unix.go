//go:build linux || darwin

package main

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"syscall"
)

func platformName(name string) bool                               { return len(name) <= 255 }
func systemProxy() (func(*http.Request) (*url.URL, error), error) { return nil, nil }
func hostGone(pid int) bool                                       { return syscall.Kill(pid, 0) == syscall.ESRCH }
func freeBytes(dir string) (uint64, error) {
	var s syscall.Statfs_t
	if e := syscall.Statfs(dir, &s); e != nil {
		return 0, e
	}
	return uint64(s.Bavail) * uint64(s.Bsize), nil
}
func platformTryLock(path string, fn func() error) error {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if e == syscall.EWOULDBLOCK {
		return errBusy
	}
	if e != nil {
		return e
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}

func singleLink(path string) bool {
	var s syscall.Stat_t
	return syscall.Lstat(path, &s) == nil && s.Nlink == 1 && s.Mode&syscall.S_IFMT == syscall.S_IFREG
}

// Plain rename may replace a concurrently created target, even under
// our data-root lock. Refuse publication when destination links fail.
func publishMove(from, to string) error {
	return errors.New("destination requires hard-link support on Unix")
}
