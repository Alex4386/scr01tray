package model

import (
	"net"
	"net/url"
	"strings"
)

// NormalizeAddress turns what the user typed ("192.168.1.1", "https://scr01.local")
// into a base URL. https is assumed when no scheme is given.
func NormalizeAddress(text string) (baseURL, host string, ok bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", "", false
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "https" && scheme != "http") || parsed.Hostname() == "" {
		return "", "", false
	}
	return scheme + "://" + parsed.Host, parsed.Hostname(), true
}

// IsLocalNetworkHost says whether a host is on the local network: an RFC 1918,
// link-local or .local address. The SCR01's self-signed certificate is trusted only
// for such a host.
func IsLocalNetworkHost(host string) bool {
	lower := strings.ToLower(host)
	if strings.HasSuffix(lower, ".local") {
		return true
	}
	ip := net.ParseIP(lower)
	if ip == nil {
		return false
	}
	return ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLoopback()
}
