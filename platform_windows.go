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
)

func platformName(n string) bool {
	return !strings.ContainsAny(n, ":*?\"<>|") && strings.TrimRight(n, " .") == n && len(utf16.Encode([]rune(n))) <= 255 && filepath.IsLocal(n)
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
