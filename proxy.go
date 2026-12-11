package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

func registryValue(name string) string {
	out, e := exec.Command("reg", "query", `HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings`, "/v", name).Output()
	if e != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[0] == name {
			return strings.Join(fields[2:], " ")
		}
	}
	return ""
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
		if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, errors.New("invalid custom proxy URL")
		}
		return http.ProxyURL(u), nil
	case "system":
		for _, name := range []string{"HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "HTTP_PROXY", "http_proxy"} {
			if os.Getenv(name) != "" {
				return http.ProxyFromEnvironment, nil
			}
		}
		if runtime.GOOS == "windows" {
			enabled := registryValue("ProxyEnable")
			server := registryValue("ProxyServer")
			pac := registryValue("AutoConfigURL")
			if enabled == "0x1" && server != "" {
				if strings.Contains(server, ";") {
					for _, part := range strings.Split(server, ";") {
						if strings.HasPrefix(part, "https=") {
							server = strings.TrimPrefix(part, "https=")
							break
						}
					}
				}
				if strings.Contains(server, "=") {
					server = strings.SplitN(server, "=", 2)[1]
				}
				if !strings.Contains(server, "://") {
					server = "http://" + server
				}
				u, e := url.Parse(server)
				if e != nil || u.Host == "" {
					return nil, errors.New("invalid Windows proxy")
				}
				return http.ProxyURL(u), nil
			}
			if pac != "" {
				return nil, errors.New("PAC proxy unsupported")
			}
		}
		return nil, nil
	default:
		return nil, errors.New("invalid proxy mode")
	}
}
func secureClient(core map[string]any, hosts []any) (*http.Client, error) {
	return makeClient(core, hosts, false, 15*time.Second)
}
func downloadClient(core map[string]any, hosts []any) (*http.Client, error) {
	return makeClient(core, hosts, true, 15*time.Second)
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
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = proxy
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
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
	transport.TLSHandshakeTimeout = 10 * time.Second
	transport.ResponseHeaderTimeout = 15 * time.Second
	total := 30 * time.Second
	if large {
		total = 0
	}
	return &http.Client{Transport: transport, Timeout: total, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return safeURLPolicy(r.URL.String(), hosts, policy.HTTPS, policy.AllowPrivate)
	}}, nil
}

func blockedIP(ip net.IP) bool {
	return ip == nil || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}
