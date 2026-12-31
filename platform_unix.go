//go:build linux || darwin

package main

import (
	"errors"
	"golang.org/x/sys/unix"
	"net/http"
	"net/url"
	"os"
	"syscall"
)

func platformName(name string) bool                               { return len(name) <= 255 }
func systemProxy() (func(*http.Request) (*url.URL, error), error) { return nil, nil }

type hostStatus int

const (
	hostAlive hostStatus = iota
	hostExited
	hostUnknown
)

func hostGone(pid int) hostStatus {
	e := syscall.Kill(pid, 0)
	switch e {
	case nil:
		return hostAlive
	case syscall.ESRCH:
		return hostExited
	case syscall.EPERM:
		return hostUnknown
	default:
		return hostUnknown
	}
}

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

func redirected(info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }

func unixPublishError(operation string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, unix.EEXIST), errors.Is(err, unix.ENOTEMPTY):
		return errTargetExists
	case errors.Is(err, unix.ENOSPC), errors.Is(err, unix.EDQUOT):
		return errSpace
	case errors.Is(err, unix.EXDEV), errors.Is(err, unix.ENOSYS), errors.Is(err, unix.EOPNOTSUPP), errors.Is(err, unix.EINVAL):
		return tagErr(errFile, "%s unavailable on this kernel or filesystem: %v", operation, err)
	default:
		return tagErr(errFile, "%s failed: %v", operation, err)
	}
}
