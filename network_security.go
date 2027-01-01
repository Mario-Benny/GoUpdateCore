package main

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

var specialPurposeNetworks = mustSpecialNetworks()

func mustSpecialNetworks() []*net.IPNet {
	var networks []*net.IPNet
	for _, cidr := range []string{
		"100.64.0.0/10", // RFC 6598 shared address space (CGNAT)
		"198.18.0.0/15", // RFC 2544 benchmarking
		"192.0.0.0/24",  // RFC 6890 IETF protocol assignments
	} {
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			panic(err)
		}
		networks = append(networks, network)
	}
	return networks
}

// blockedIP is the single address policy used for URL literal hosts and for
// every resolved address before a direct connection is opened. Shared,
// benchmarking and IETF protocol-assignment ranges are treated like private
// destinations; the globally reachable anycast addresses 192.0.0.9 and
// 192.0.0.10 inside 192.0.0.0/24 remain allowed. Proxy endpoints are not
// checked here, so local proxies keep working, and allow_private_hosts
// bypasses this policy for trusted private environments.
func blockedIP(ip net.IP) bool {
	if ip == nil || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	if v4.Equal(net.IPv4(192, 0, 0, 9)) || v4.Equal(net.IPv4(192, 0, 0, 10)) {
		return false
	}
	for _, network := range specialPurposeNetworks {
		if network.Contains(v4) {
			return true
		}
	}
	return false
}

func safeURL(raw string, hosts []any) error { return safeURLPolicy(raw, hosts, true) }

func safeURLPolicy(raw string, hosts []any, requireHTTPS bool, allowPrivate ...bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" ||
		(u.Scheme != "https" && u.Scheme != "http") || (requireHTTPS && u.Scheme != "https") {
		return inputErr("invalid HTTP(S) URL")
	}
	if u.Port() != "" {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return inputErr("invalid URL port")
		}
	}
	privateAllowed := len(allowPrivate) > 0 && allowPrivate[0]
	if !privateAllowed && (strings.EqualFold(u.Hostname(), "localhost") || strings.HasSuffix(strings.ToLower(u.Hostname()), ".localhost")) {
		return inputErr("private or local address not allowed")
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && !privateAllowed && blockedIP(ip) {
		return inputErr("private or local address not allowed")
	}
	for _, h := range hosts {
		if strings.EqualFold(u.Hostname(), fmt.Sprint(h)) {
			return nil
		}
	}
	return inputErr("host not allowed")
}
