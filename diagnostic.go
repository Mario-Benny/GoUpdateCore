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
	"strings"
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

var errSpace = errors.New("insufficient disk space")

func diagnostic(e error) map[string]any {
	code, cat, retry := "Internal", "internal", false
	var status any
	var h *httpFailure
	var pe *os.PathError
	var ne net.Error
	msg := e.Error()
	switch {
	case errors.Is(e, context.Canceled):
		code, cat = "Cancelled", "cancelled"
	case errors.Is(e, errBusy):
		code, cat, retry = "Busy", "busy", true
	case errors.Is(e, errSpace):
		code, cat = "DiskFull", "filesystem"
	case errors.As(e, &h):
		code, cat, retry, status = "HTTPError", "http", h.retry, h.status
		if h.status == 429 || h.status == 403 && retry {
			code = "RateLimited"
		}
	case errors.As(e, &pe):
		code, cat = "FileError", "filesystem"
	case errors.As(e, &ne) || errors.Is(e, io.ErrUnexpectedEOF) || errors.Is(e, io.EOF):
		code, cat, retry = "NetworkError", "network", retryable(e)
		msg = "network request failed"
	case strings.Contains(msg, "SHA-256") || strings.Contains(msg, "signature") || strings.Contains(msg, "ETag") || strings.Contains(msg, "mismatch") || strings.Contains(msg, "Content-Range"):
		code, cat = "VerificationFailed", "verification"
	case strings.Contains(msg, "output file") || strings.Contains(msg, "unsafe") || strings.Contains(msg, "link"):
		code, cat = "FileError", "filesystem"
	case msg != "internal task error":
		code, cat = "ValueError", "config"
	}
	return map[string]any{"category": cat, "code": code, "retryable": retry, "http_status": status, "message": safeField(msg)}
}
