package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"syscall"

	"strings"
	"time"
)

func parseProxy(raw string) (*url.URL, error) {
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, e := url.Parse(raw)
	if e != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5" {
		return nil, errors.New("invalid proxy URL")
	}
	return u, nil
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
			return nil, errors.New("invalid custom proxy URL")
		}
		return http.ProxyURL(u), nil
	case "system":
		for _, name := range []string{"HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "HTTP_PROXY", "http_proxy"} {
			if os.Getenv(name) != "" {
				return func(r *http.Request) (*url.URL, error) {
					for _, key := range []string{strings.ToUpper(r.URL.Scheme) + "_PROXY", r.URL.Scheme + "_proxy", "ALL_PROXY", "all_proxy", "HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
						if val := os.Getenv(key); val != "" {
							return parseProxy(val)
						}
					}
					return nil, errors.New("system proxy unavailable")
				}, nil
			}
		}
		return systemProxy()
	default:
		return nil, errors.New("invalid proxy mode")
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
		if proxy == nil && !policy.AllowPrivate {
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
			return nil, errors.New("private or local destination not allowed")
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
	return &http.Client{Transport: &policyTransport{transport, policy, large}, Timeout: total, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		r.Header.Del("Referer")
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return safeURLPolicy(r.URL.String(), hosts, policy.HTTPS, policy.AllowPrivate)
	}}, nil
}

func blockedIP(ip net.IP) bool {
	return ip == nil || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

type policyTransport struct {
	*http.Transport
	p     corePolicy
	large bool
}

func (t *policyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	tr := tracing(r.Context())
	tr.emit("DEBUG", "proxy_selected", "", map[string]any{"detail": t.Proxy != nil})
	r = r.Clone(r.Context())
	r.Header.Set("User-Agent", t.p.Agent)
	for i := 0; ; i++ {
		resp, e := t.Transport.RoundTrip(r)
		fields := map[string]any{"attempt": i + 1}
		if resp != nil {
			fields["http_status"] = resp.StatusCode
		}
		tr.emit("DEBUG", "network_request", "", fields)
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
			if h.status == 429 || h.status == 403 {
				tr.emit("WARN", "api_rate_limited", "RateLimited", fields)
			}
		} else if !retryable(e) {
			return nil, e
		}
		tr.emit("WARN", "network_retry", "Retry", fields)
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
