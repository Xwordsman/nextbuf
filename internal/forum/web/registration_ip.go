package web

import (
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
)

func configuredTrustedProxies() []netip.Prefix {
	var prefixes []netip.Prefix
	for _, value := range strings.Split(os.Getenv("NEXTBUF_TRUSTED_PROXIES"), ",") {
		if prefix, err := netip.ParsePrefix(strings.TrimSpace(value)); err == nil {
			prefixes = append(prefixes, prefix)
		}
	}
	return prefixes
}

func connectionIP(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	ip, _ := netip.ParseAddr(host)
	return ip.WithZone("").Unmap()
}

func (app *web) isTrustedProxy(ip netip.Addr) bool {
	return slices.ContainsFunc(app.trustedProxies, func(prefix netip.Prefix) bool { return prefix.Contains(ip) })
}

func (app *web) clientIP(r *http.Request) netip.Addr {
	ip := connectionIP(r)
	if !app.isTrustedProxy(ip) {
		return ip
	}
	values := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(values) - 1; i >= 0; i-- {
		forwarded, err := netip.ParseAddr(strings.TrimSpace(values[i]))
		if err != nil || forwarded.Zone() != "" {
			return netip.Addr{}
		}
		ip = forwarded.Unmap()
		if !app.isTrustedProxy(ip) {
			break
		}
	}
	return ip
}
