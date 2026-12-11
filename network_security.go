package main

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

func safeURL(raw string, hosts []any) error { return safeURLPolicy(raw, hosts, true) }

func safeURLPolicy(raw string, hosts []any, requireHTTPS bool, allowPrivate ...bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" ||
		(u.Scheme != "https" && u.Scheme != "http") || (requireHTTPS && u.Scheme != "https") {
		return errors.New("invalid HTTP(S) URL")
	}
	if u.Port() != "" {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return errors.New("invalid URL port")
		}
	}
	privateAllowed := len(allowPrivate) > 0 && allowPrivate[0]
	if !privateAllowed && (strings.EqualFold(u.Hostname(), "localhost") || strings.HasSuffix(strings.ToLower(u.Hostname()), ".localhost")) {
		return errors.New("private or local address not allowed")
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && !privateAllowed && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast()) {
		return errors.New("private or local address not allowed")
	}
	for _, h := range hosts {
		if strings.EqualFold(u.Hostname(), fmt.Sprint(h)) {
			return nil
		}
	}
	return errors.New("host not allowed")
}
