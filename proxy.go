package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"
	"unicode"
)

func parseProxy(raw string) (*url.URL, error) {
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, e := url.Parse(raw)
	if e != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5" {
		return nil, inputErr("invalid proxy URL")
	}
	return u, nil
}

// bypassProxyURL implements the documented NO_PROXY/no_proxy/ProxyOverride
// matching rules: exact host name (case-insensitive), IP address, CIDR,
// localhost, * wildcard, leading-dot or *. domain suffixes, optional ports and
// the Windows <local> token. It never performs DNS resolution.
func bypassProxyURL(u *url.URL, list string) bool {
	if u == nil || strings.TrimSpace(list) == "" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return false
	}
	port := u.Port()
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	targetIP := net.ParseIP(host)
	for _, entry := range strings.FieldsFunc(list, func(r rune) bool {
		return r == ',' || r == ';' || unicode.IsSpace(r)
	}) {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if entry == "*" {
			return true
		}
		if strings.Contains(entry, "://") {
			if parsed, err := url.Parse(entry); err == nil && parsed.Hostname() != "" {
				entry = parsed.Host
			}
		}
		entry = strings.ToLower(strings.TrimSuffix(entry, "."))
		if entry == "<local>" {
			if !strings.Contains(host, ".") {
				return true
			}
			continue
		}
		if strings.Contains(entry, "/") {
			_, network, err := net.ParseCIDR(entry)
			if err == nil && targetIP != nil && network.Contains(targetIP) {
				return true
			}
			continue
		}
		patternHost, patternPort := splitNoProxyHostPort(entry)
		if patternHost == "" {
			continue
		}
		if patternPort != "" && patternPort != port {
			continue
		}
		patternHost = strings.TrimSuffix(patternHost, ".")
		if patternHost == "*" {
			return true
		}
		if strings.HasPrefix(patternHost, "*.") {
			base := strings.TrimPrefix(patternHost, "*.")
			if host == base || strings.HasSuffix(host, "."+base) {
				return true
			}
			continue
		}
		if strings.HasPrefix(patternHost, ".") {
			base := strings.TrimPrefix(patternHost, ".")
			if host == base || strings.HasSuffix(host, "."+base) {
				return true
			}
			continue
		}
		if host == patternHost {
			return true
		}
		if ip := net.ParseIP(patternHost); ip != nil && targetIP != nil && ip.Equal(targetIP) {
			return true
		}
	}
	return false
}

func splitNoProxyHostPort(entry string) (string, string) {
	if strings.HasPrefix(entry, "[") {
		if h, p, err := net.SplitHostPort(entry); err == nil {
			return h, p
		}
		return strings.Trim(entry, "[]"), ""
	}
	if strings.Count(entry, ":") == 1 {
		if h, p, err := net.SplitHostPort(entry); err == nil {
			return h, p
		}
	}
	return entry, ""
}

func systemProxyBypassList() string {
	if v := strings.TrimSpace(os.Getenv("NO_PROXY")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("no_proxy")); v != "" {
		return v
	}
	return ""
}

func wrapNoProxy(base func(*http.Request) (*url.URL, error)) func(*http.Request) (*url.URL, error) {
	if base == nil {
		return nil
	}
	return func(r *http.Request) (*url.URL, error) {
		if bypassProxyURL(r.URL, systemProxyBypassList()) {
			return nil, nil
		}
		return base(r)
	}
}

func proxyFunction(core map[string]any) (func(*http.Request) (*url.URL, error), error) {
	n := section(core, "network")
	mode := str(n, "proxy_mode")
	if mode == "" {
		mode = "system"
	}
	switch mode {
	case "direct":
		return nil, nil
	case "custom":
		raw := str(n, "proxy_url")
		u, e := url.Parse(raw)
		if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5") {
			return nil, inputErr("invalid custom proxy URL")
		}
		return http.ProxyURL(u), nil
	case "system":
		for _, name := range []string{"HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "HTTP_PROXY", "http_proxy"} {
			if os.Getenv(name) != "" {
				return wrapNoProxy(func(r *http.Request) (*url.URL, error) {
					for _, key := range []string{strings.ToUpper(r.URL.Scheme) + "_PROXY", r.URL.Scheme + "_proxy", "ALL_PROXY", "all_proxy", "HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
						if val := os.Getenv(key); val != "" {
							return parseProxy(val)
						}
					}
					return nil, errors.New("system proxy unavailable")
				}), nil
			}
		}
		base, e := systemProxy()
		if e != nil {
			return nil, e
		}
		return wrapNoProxy(base), nil
	default:
		return nil, inputErr("invalid proxy mode")
	}
}

func secureClient(core map[string]any, hosts []any) (*http.Client, error) {
	return makeClient(core, hosts, false, 0)
}
func downloadClient(core map[string]any, hosts []any) (*http.Client, error) {
	return makeClient(core, hosts, true, 0)
}

type idleConn struct {
	net.Conn
	timeout time.Duration
}

func (c *idleConn) Read(p []byte) (int, error) {
	if e := c.Conn.SetReadDeadline(time.Now().Add(c.timeout)); e != nil {
		return 0, e
	}
	return c.Conn.Read(p)
}

type directDialKey struct{}

func dialSafely(ctx context.Context, dialer *net.Dialer, network, address string, stall time.Duration, policy corePolicy) (net.Conn, error) {
	host, port, splitErr := net.SplitHostPort(address)
	if splitErr != nil {
		return nil, splitErr
	}
	ips, lookupErr := net.DefaultResolver.LookupIPAddr(ctx, host)
	if lookupErr != nil {
		return nil, lookupErr
	}
	var lastErr error
	for _, resolved := range ips {
		if blockedIP(resolved.IP) {
			continue
		}
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(resolved.IP.String(), port))
		if dialErr == nil {
			return &idleConn{Conn: conn, timeout: stall}, nil
		}
		lastErr = dialErr
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, tagErr(errNetwork, "private or local destination not allowed")
}

func makeClient(core map[string]any, hosts []any, large bool, stall time.Duration) (*http.Client, error) {
	policy, e := parsePolicy(core)
	if e != nil {
		return nil, e
	}
	proxy, e := proxyFunction(core)
	if e != nil {
		return nil, e
	}
	if stall == 0 {
		stall = time.Duration(policy.Stall) * time.Second
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = proxy
	dialer := &net.Dialer{Timeout: time.Duration(policy.Connect) * time.Second, KeepAlive: 30 * time.Second}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		direct := proxy == nil || ctx.Value(directDialKey{}) == true
		if direct && !policy.AllowPrivate {
			return dialSafely(ctx, dialer, network, address, stall, policy)
		}
		conn, e := dialer.DialContext(ctx, network, address)
		if e != nil {
			return nil, e
		}
		return &idleConn{Conn: conn, timeout: stall}, nil
	}
	transport.TLSHandshakeTimeout = time.Duration(policy.Connect) * time.Second
	transport.ResponseHeaderTimeout = time.Duration(policy.Header) * time.Second
	total := time.Duration(policy.Metadata) * time.Second
	if large {
		total = 0
	}
	direct := func(r *http.Request) bool {
		if proxy == nil {
			return true
		}
		u, err := proxy(r)
		return err == nil && u == nil
	}
	return &http.Client{Transport: &policyTransport{transport, policy, large, direct}, Timeout: total, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		r.Header.Del("Referer")
		if len(via) >= 5 {
			return inputErr("too many redirects")
		}
		return safeURLPolicy(r.URL.String(), hosts, policy.HTTPS, policy.AllowPrivate)
	}}, nil
}

func blockedIP(ip net.IP) bool {
	return ip == nil || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

type policyTransport struct {
	*http.Transport
	p      corePolicy
	large  bool
	direct func(*http.Request) bool
}

func (t *policyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	tr := tracing(r.Context())
	ctx := r.Context()
	if t.direct != nil && t.direct(r) {
		ctx = context.WithValue(ctx, directDialKey{}, true)
	}
	r = r.Clone(ctx)
	r.Header.Set("User-Agent", t.p.Agent)
	for i := 0; ; i++ {
		resp, e := t.Transport.RoundTrip(r)
		if t.large || i >= t.p.Retries {
			return resp, e
		}
		delay := retryDelay(i)
		if e == nil {
			h := responseError(resp)
			if !h.retry {
				return resp, nil
			}
			resp.Body.Close()
			delay = max(delay, h.delay)
			if h.status == 429 || h.status == 403 && h.retry {
				tr.emit("API_RATE_LIMITED", fmt.Sprintf("status=%d attempt=%d", h.status, i+1))
			} else {
				tr.emit("NETWORK_ERROR", fmt.Sprintf("status=%d attempt=%d", h.status, i+1))
			}
		} else {
			if errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) && r.Context().Err() != nil {
				return nil, r.Context().Err()
			}
			if !retryable(e) {
				return nil, e
			}
			tr.emit("NETWORK_ERROR", fmt.Sprintf("attempt=%d code=%v", i+1, diagnostic(e)["code"]))
		}
		tr.emit("DOWNLOAD_RETRY", fmt.Sprintf("attempt=%d", i+2))
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-time.After(delay):
		}
	}
}

func retryable(e error) bool {
	var h *httpFailure
	if errors.As(e, &h) {
		return h.retry
	}
	var ne net.Error
	return errors.Is(e, io.ErrUnexpectedEOF) || errors.Is(e, io.EOF) || errors.As(e, &ne) && (ne.Timeout() || ne.Temporary()) || errors.Is(e, syscall.ECONNRESET) || errors.Is(e, syscall.ECONNREFUSED)
}
