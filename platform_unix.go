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

func isNoSpaceError(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}

// openRegularNoFollow opens an existing or newly created regular file without
// following symlinks. It validates the opened handle before any truncation so
// a rejected file (link, directory, special file) is never modified. Existing
// resume parts are opened without O_EXCL so valid partial data is preserved.
func openRegularNoFollow(path string, create, truncate bool) (*os.File, error) {
	flags := unix.O_RDWR | unix.O_NOFOLLOW | unix.O_CLOEXEC
	if create {
		flags |= unix.O_CREAT
	}
	fd, err := unix.Open(path, flags, 0600)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		_ = unix.Close(fd)
		return nil, tagErr(errFile, "unsafe cache part file")
	}
	f := os.NewFile(uintptr(fd), path)
	if truncate {
		if err := f.Truncate(0); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
	return f, nil
}

// openReadOnlyNoFollow opens a regular data file for reading without following
// symlinks. The opened handle is validated before the caller reads it, and the
// file is never opened for writing.
func openReadOnlyNoFollow(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		_ = unix.Close(fd)
		return nil, tagErr(errFile, "unsafe data file")
	}
	return os.NewFile(uintptr(fd), path), nil
}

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
