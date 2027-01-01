package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"
)

type httpFailure struct {
	status int
	retry  bool
	delay  time.Duration
}

func (h *httpFailure) Error() string { return fmt.Sprintf("HTTP %d", h.status) }

func responseError(r *http.Response) *httpFailure {
	n := r.StatusCode
	h := r.Header
	v := h.Get("Retry-After")
	limited := n == 429 || n == 403 && (v != "" || h.Get("X-RateLimit-Remaining") == "0")
	var d time.Duration
	if s, e := strconv.ParseInt(v, 10, 32); e == nil {
		d = time.Duration(s) * time.Second
	} else if t, e := http.ParseTime(v); e == nil {
		d = time.Until(t)
	}
	if limited {
		if s, e := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); e == nil {
			d = max(d, time.Until(time.Unix(s, 0)))
		}
	}
	return &httpFailure{n, limited || n == 408 || n == 500 || n == 502 || n == 503 || n == 504, min(60*time.Second, max(0, d))}
}

// taggedError keeps a human-readable message while attaching a typed
// classification. Classification never depends on the message text.
type taggedError struct {
	kind error
	msg  string
}

func (e *taggedError) Error() string { return e.msg }
func (e *taggedError) Unwrap() error { return e.kind }

func tagErr(kind error, format string, args ...any) error {
	return &taggedError{kind: kind, msg: fmt.Sprintf(format, args...)}
}

func inputErr(format string, args ...any) error {
	return tagErr(errInput, format, args...)
}

// Typed sentinel errors are the only input to diagnostic classification.
// External message text (paths, URLs, headers, filenames) is never inspected.
var (
	errBusy          = errors.New("busy: another download or clean is active")
	errSpace         = errors.New("insufficient disk space")
	errInput         = errors.New("invalid input")
	errProtocol      = errors.New("ipc protocol mismatch")
	errConfig        = errors.New("configuration error")
	errNotInit       = tagErr(errConfig, "configuration not initialized")
	errCfgMissing    = tagErr(errConfig, "configuration file missing")
	errCfgJSON       = tagErr(errConfig, "configuration JSON invalid")
	errCfgInvalid    = tagErr(errConfig, "configuration value invalid")
	errCfgSchema     = tagErr(errConfig, "configuration schema mismatch")
	errCfgRead       = tagErr(errConfig, "configuration read failed")
	errFile          = errors.New("file operation failed")
	errVerification  = errors.New("verification failed")
	errSignature     = tagErr(errVerification, "signature verification failed")
	errTargetExists  = tagErr(errFile, "output file already exists")
	errProxy         = errors.New("proxy connection failed")
	errNetwork       = errors.New("network request failed")
	errInternal      = errors.New("internal task error")
	errCorruptState  = tagErr(errInput, "corrupt download state")
	errCorruptResume = tagErr(errInput, "corrupt resume state")
	errTooLarge      = errors.New("data file exceeds 1 MiB")
)

// configError wraps a validation error from configuration loading without
// turning it into an IPC request parameter error.
func configError(kind error, err error) error {
	if err == nil {
		return nil
	}
	return tagErr(kind, "%v", err)
}

// diagnostic maps typed errors to the stable IPC v4 error contract. It must
// never inspect message wording: message text can be influenced externally.
func diagnostic(e error) map[string]any {
	if e == nil {
		e = errInternal
	}
	code, cat, retry := "Internal", "internal", false
	var status any
	msg := e.Error()
	var h *httpFailure
	var pe *os.PathError
	var ne net.Error
	switch {
	case errors.Is(e, context.Canceled):
		code, cat, retry = "Cancelled", "cancelled", false
	case errors.Is(e, context.DeadlineExceeded):
		code, cat, retry = "NetworkError", "network", true
		msg = "network request failed"
	case errors.Is(e, errBusy):
		code, cat, retry = "Busy", "busy", true
	case errors.Is(e, errProtocol):
		code, cat, retry = "ProtocolMismatch", "protocol", false
	case errors.Is(e, errNotInit):
		code, cat, retry = "ConfigNotInitialized", "config", false
	case errors.Is(e, errCfgMissing):
		code, cat, retry = "ConfigMissing", "config", false
	case errors.Is(e, errCfgJSON):
		code, cat, retry = "ConfigInvalidJSON", "config", false
	case errors.Is(e, errCfgSchema):
		code, cat, retry = "ConfigSchemaMismatch", "config", false
	case errors.Is(e, errCfgInvalid):
		code, cat, retry = "ConfigInvalid", "config", false
	case errors.Is(e, errCfgRead):
		code, cat, retry = "ConfigReadFailed", "config", false
	case errors.Is(e, errSpace):
		code, cat, retry = "DiskFull", "filesystem", false
	case errors.Is(e, errSignature), errors.Is(e, errVerification):
		code, cat, retry = "VerificationFailed", "verification", false
	case errors.Is(e, errTargetExists), errors.Is(e, errFile):
		code, cat, retry = "FileError", "filesystem", false
	case errors.Is(e, errProxy):
		code, cat, retry = "NetworkError", "network", false
	case errors.As(e, &h):
		code, cat, retry, status = "HTTPError", "http", h.retry, h.status
		if h.status == 429 || h.status == 403 && h.retry {
			code = "RateLimited"
		}
	case errors.Is(e, errInput):
		code, cat, retry = "ValueError", "config", false
	case errors.Is(e, errNetwork):
		code, cat, retry = "NetworkError", "network", retryable(e)
		msg = "network request failed"
	case errors.As(e, &pe):
		code, cat, retry = "FileError", "filesystem", false
	case errors.As(e, &ne) || errors.Is(e, io.ErrUnexpectedEOF) || errors.Is(e, io.EOF):
		code, cat, retry = "NetworkError", "network", retryable(e)
		msg = "network request failed"
	default:
		code, cat, retry = "Internal", "internal", false
	}
	return map[string]any{"category": cat, "code": code, "retryable": retry, "http_status": status, "message": safeField(msg)}
}

// errorCategories is the static code-to-category table used when the IPC
// layer already knows the stable error code it must return. The message is
// carried only for display and never influences classification.
var errorCategories = map[string]struct {
	category  string
	retryable bool
}{
	"ValueError":           {"config", false},
	"ProtocolMismatch":     {"protocol", false},
	"ConfigNotInitialized": {"config", false},
	"ConfigMissing":        {"config", false},
	"ConfigInvalidJSON":    {"config", false},
	"ConfigInvalid":        {"config", false},
	"ConfigSchemaMismatch": {"config", false},
	"ConfigReadFailed":     {"config", false},
	"Busy":                 {"busy", true},
	"Cancelled":            {"cancelled", false},
	"NetworkError":         {"network", false},
	"HTTPError":            {"http", false},
	"RateLimited":          {"http", true},
	"VerificationFailed":   {"verification", false},
	"DiskFull":             {"filesystem", false},
	"FileError":            {"filesystem", false},
	"Internal":             {"internal", false},
}

func diagnosticForCode(code, msg string) map[string]any {
	meta, ok := errorCategories[code]
	if !ok {
		code, meta = "Internal", errorCategories["Internal"]
	}
	return map[string]any{"category": meta.category, "code": code, "retryable": meta.retryable, "http_status": nil, "message": safeField(msg)}
}

// safeField redacts credential-shaped text, repairs invalid UTF-8, escapes
// control characters and limits the length of diagnostic text.
func safeField(s string) string {
	return escapeLogText(redactText(s, 512))
}
