//go:build windows

package main

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

func platformName(n string) bool {
	return !strings.ContainsAny(n, ":*?\"<>|") && strings.TrimRight(n, " .") == n && len(utf16.Encode([]rune(n))) <= 255 && filepath.IsLocal(n) && !windowsReservedName(n)
}

// windowsReservedName rejects Windows device names, including names with an
// extension, trailing dots/spaces before the extension, case variants and the
// superscript digit forms recognized by Windows.
func windowsReservedName(n string) bool {
	base := n
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	base = strings.TrimRight(base, " .")
	upper := strings.ToUpper(base)
	switch upper {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	for _, prefix := range []string{"COM", "LPT"} {
		if strings.HasPrefix(upper, prefix) {
			rest := strings.TrimPrefix(upper, prefix)
			switch rest {
			case "1", "2", "3", "4", "5", "6", "7", "8", "9", "\u00b9", "\u00b2", "\u00b3":
				return true
			}
		}
	}
	return false
}

func isNoSpaceError(err error) bool {
	return errors.Is(err, syscall.Errno(112)) || errors.Is(err, syscall.Errno(39))
}

// openRegularNoFollow opens an existing or newly created regular file with
// FILE_FLAG_OPEN_REPARSE_POINT and validates the opened handle. Directory,
// reparse point and multi-link targets are rejected through the handle, so a
// path swap between inspection and open cannot redirect part operations.
// Existing resume parts are opened without O_EXCL so partial data is preserved.
func openRegularNoFollow(path string, create, truncate bool) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	disposition := uint32(windows.OPEN_EXISTING)
	if create {
		disposition = windows.OPEN_ALWAYS
	}
	h, err := windows.CreateFile(p,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, disposition, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 || info.NumberOfLinks != 1 {
		_ = windows.CloseHandle(h)
		return nil, tagErr(errFile, "unsafe cache part file")
	}
	if ft, err := windows.GetFileType(h); err != nil || ft != windows.FILE_TYPE_DISK {
		_ = windows.CloseHandle(h)
		return nil, tagErr(errFile, "unsafe cache part file type")
	}
	f := os.NewFile(uintptr(h), path)
	if f == nil {
		_ = windows.CloseHandle(h)
		return nil, tagErr(errFile, "cannot create part file handle")
	}
	if truncate {
		if err := f.Truncate(0); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
	return f, nil
}

// openReadOnlyNoFollow opens a data file for reading with handle-level type
// validation and refuses reparse points and directories. The file is never
// opened for writing.
func openReadOnlyNoFollow(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		_ = windows.CloseHandle(h)
		return nil, tagErr(errFile, "unsafe data file")
	}
	if ft, err := windows.GetFileType(h); err != nil || ft != windows.FILE_TYPE_DISK {
		_ = windows.CloseHandle(h)
		return nil, tagErr(errFile, "unsafe data file type")
	}
	f := os.NewFile(uintptr(h), path)
	if f == nil {
		_ = windows.CloseHandle(h)
		return nil, tagErr(errFile, "cannot create data file handle")
	}
	return f, nil
}

type hostStatus int

const (
	hostAlive hostStatus = iota
	hostExited
	hostUnknown
)

// hostGone distinguishes a live host, an exited host and an indeterminate
// state (for example access denied). Only hostExited may terminate IPC.
func hostGone(pid int) hostStatus {
	h, e := syscall.OpenProcess(0x100000, false, uint32(pid))
	if e != nil {
		if e == syscall.Errno(87) {
			return hostExited
		}
		return hostUnknown
	}
	defer syscall.CloseHandle(h)
	r, e := syscall.WaitForSingleObject(h, 0)
	if e != nil {
		return hostUnknown
	}
	switch r {
	case 0:
		return hostExited
	case 0x102:
		return hostAlive
	default:
		return hostUnknown
	}
}

func freeBytes(dir string) (uint64, error) {
	p, e := syscall.UTF16PtrFromString(dir)
	if e != nil {
		return 0, e
	}
	var n uint64
	r, _, e := syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW").Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&n)), 0, 0)
	if r == 0 {
		return 0, e
	}
	return n, nil
}

func systemProxy() (func(*http.Request) (*url.URL, error), error) {
	var k syscall.Handle
	e := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, syscall.StringToUTF16Ptr(`Software\Microsoft\Windows\CurrentVersion\Internet Settings`), 0, syscall.KEY_QUERY_VALUE, &k)
	if e != nil {
		return nil, e
	}
	defer syscall.RegCloseKey(k)
	read := func(key string) (string, error) {
		var b [4096]uint16
		size := uint32(len(b) * 2)
		var kind uint32
		e := syscall.RegQueryValueEx(k, syscall.StringToUTF16Ptr(key), nil, &kind, (*byte)(unsafe.Pointer(&b[0])), &size)
		if e == syscall.ERROR_FILE_NOT_FOUND {
			return "", nil
		}
		if e != nil {
			return "", e
		}
		if kind == syscall.REG_DWORD && key == "ProxyEnable" {
			if b[0] == 1 {
				return "1", nil
			}
			return "", nil
		}
		if kind != syscall.REG_SZ {
			return "", errors.New("unexpected registry proxy value")
		}
		return syscall.UTF16ToString(b[:]), nil
	}
	enabled, e := read("ProxyEnable")
	if e != nil {
		return nil, e
	}
	if enabled == "1" {
		server, e := read("ProxyServer")
		if e != nil || server == "" {
			return nil, errors.New("missing Windows proxy")
		}
		override, e := read("ProxyOverride")
		if e != nil {
			return nil, e
		}
		return func(r *http.Request) (*url.URL, error) {
			if bypassProxyURL(r.URL, override) {
				return nil, nil
			}
			raw := server
			if strings.Contains(server, "=") {
				raw = ""
				for _, part := range strings.Split(server, ";") {
					k, v, _ := strings.Cut(part, "=")
					if k == r.URL.Scheme {
						raw = v
					}
				}
			}
			return parseProxy(raw)
		}, nil
	}
	pac, e := read("AutoConfigURL")
	if e != nil {
		return nil, e
	}
	if pac != "" {
		return nil, errors.New("PAC proxy unsupported")
	}
	return nil, nil
}

func singleLink(path string) bool {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || redirected(st) {
		return false
	}
	f, e := os.Open(path)
	if e != nil {
		return false
	}
	defer f.Close()
	var info syscall.ByHandleFileInformation
	return syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &info) == nil && info.NumberOfLinks == 1 && info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT == 0
}

func redirected(info os.FileInfo) bool {
	attrs, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return info.Mode()&os.ModeSymlink != 0 || ok && attrs.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

var moveFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("MoveFileExW")

// publishMove atomically publishes a verified temporary file on the destination
// volume without overwrite support. MoveFileExW with flags=0 refuses to replace
// an existing target; there is deliberately no plain-rename fallback.
func publishMove(from, to string) error {
	oldPtr, e := syscall.UTF16PtrFromString(from)
	if e != nil {
		return tagErr(errFile, "invalid publish path: %v", e)
	}
	newPtr, e := syscall.UTF16PtrFromString(to)
	if e != nil {
		return tagErr(errFile, "invalid publish path: %v", e)
	}
	r, _, callErr := moveFileEx.Call(uintptr(unsafe.Pointer(oldPtr)), uintptr(unsafe.Pointer(newPtr)), 0)
	if r == 0 {
		switch callErr {
		case syscall.ERROR_ALREADY_EXISTS, syscall.ERROR_FILE_EXISTS:
			return errTargetExists
		case syscall.Errno(17):
			return tagErr(errFile, "MoveFileExW cannot publish across volumes: %v", callErr)
		case syscall.Errno(112), syscall.Errno(39):
			return errSpace
		}
		if _, statErr := os.Lstat(to); statErr == nil {
			return errTargetExists
		}
		return tagErr(errFile, "MoveFileExW no-replace publish failed: %v", callErr)
	}
	return nil
}
