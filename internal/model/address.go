package model

import (
	"net"
	"net/url"
	"strconv"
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

// CompanionPort is the companion's TCP port.
const CompanionPort = 50551

// NormalizeCompanionAddress reads a companion address as typed: host, host:port,
// [v6]:port, a bare IPv6 address or a DNS name, with an optional https:// or grpc://.
// The port defaults to CompanionPort. address is host:port with IPv6 in brackets;
// local says whether the host is on the local network (IsLocalNetworkHost).
func NormalizeCompanionAddress(text string) (address, host string, port int, local, ok bool) {
	return NormalizeCompanionAddressWithPort(text, CompanionPort)
}

// NormalizeCompanionAddressWithPort is NormalizeCompanionAddress with defaultPort used
// when the text has no port (CompanionPort when defaultPort is not 1–65535).
func NormalizeCompanionAddressWithPort(text string, defaultPort int) (address, host string, port int, local, ok bool) {
	if defaultPort < 1 || defaultPort > 65535 {
		defaultPort = CompanionPort
	}
	trimmed := strings.TrimSpace(text)
	lower := strings.ToLower(trimmed)
	for _, scheme := range []string{"https://", "grpc://"} {
		if strings.HasPrefix(lower, scheme) {
			trimmed = trimmed[len(scheme):]
			break
		}
	}
	if trimmed == "" || strings.ContainsAny(trimmed, "/?#@ \t") || strings.Contains(trimmed, "://") {
		return "", "", 0, false, false
	}
	port = defaultPort
	switch {
	case net.ParseIP(trimmed) != nil:
		// A bare address; IPv6 has colons of its own.
		host = trimmed
	case strings.HasPrefix(trimmed, "["):
		end := strings.Index(trimmed, "]")
		if end < 0 {
			return "", "", 0, false, false
		}
		host = trimmed[1:end]
		rest := trimmed[end+1:]
		if rest != "" {
			if !strings.HasPrefix(rest, ":") {
				return "", "", 0, false, false
			}
			if port, ok = parsePort(rest[1:]); !ok {
				return "", "", 0, false, false
			}
		}
		if ip := net.ParseIP(host); ip == nil || ip.To4() != nil {
			return "", "", 0, false, false
		}
	case strings.Count(trimmed, ":") == 1:
		var portText string
		host, portText, _ = strings.Cut(trimmed, ":")
		if port, ok = parsePort(portText); !ok {
			return "", "", 0, false, false
		}
	case strings.Contains(trimmed, ":"):
		return "", "", 0, false, false
	default:
		host = trimmed
	}
	if ip := net.ParseIP(host); ip != nil {
		host = ip.String()
	} else if host, ok = dnsName(host); !ok {
		return "", "", 0, false, false
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), host, port, companionHostLocal(host), true
}

// companionHostLocal is IsLocalNetworkHost without IPv6 unique local addresses: those
// are VPNs such as Tailscale (fd7a:115c:a1e0::/48), not the SCR01's Wi‑Fi.
func companionHostLocal(host string) bool {
	if ip := net.ParseIP(host); ip != nil && ip.To4() == nil && ip.IsPrivate() {
		return false
	}
	return IsLocalNetworkHost(host)
}

func parsePort(text string) (int, bool) {
	if text == "" || len(text) > 5 {
		return 0, false
	}
	port, err := strconv.Atoi(text)
	if err != nil || port < 1 || port > 65535 || strings.HasPrefix(text, "+") {
		return 0, false
	}
	return port, true
}

// dnsName lowercases a host name and drops a trailing dot; letters, digits, '-' and '.'.
func dnsName(text string) (string, bool) {
	name := strings.TrimSuffix(strings.ToLower(text), ".")
	if name == "" || len(name) > 253 {
		return "", false
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return "", false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return "", false
			}
		}
	}
	return name, true
}
