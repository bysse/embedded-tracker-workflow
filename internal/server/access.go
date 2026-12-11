package server

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
)

// DefaultAllow lists the client IP prefixes trusted by default: loopback and
// standard Docker bridge / Desktop ranges.
var DefaultAllow = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.65.0/24"),
}

type unixConnKey struct{}

// ConnContext tags connections accepted over a Unix domain socket so the
// server skips TCP IP allowlist and Host header validation for them.
func ConnContext(ctx context.Context, c net.Conn) context.Context {
	if _, ok := c.(*net.UnixConn); ok {
		return context.WithValue(ctx, unixConnKey{}, true)
	}
	return ctx
}

func viaUnixSocket(r *http.Request) bool {
	return r.Context().Value(unixConnKey{}) != nil
}

func (s *Server) allowlist(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if viaUnixSocket(r) {
			next.ServeHTTP(w, r)
			return
		}
		ap, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil {
			writeErr(w, http.StatusForbidden, "forbidden: unparseable peer address "+r.RemoteAddr)
			return
		}
		ip := ap.Addr().Unmap()
		for _, p := range s.allow {
			if p.Contains(ip) {
				next.ServeHTTP(w, r)
				return
			}
		}
		writeErr(w, http.StatusForbidden, "forbidden: "+ip.String()+" not in allowlist (see serve --allow)")
	})
}

// ParseAllow parses a comma-separated list of CIDRs, bare IPs, or "all".
func ParseAllow(spec string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for entry := range strings.SplitSeq(spec, ",") {
		entry = strings.TrimSpace(entry)
		switch {
		case entry == "":
			continue
		case entry == "all":
			out = append(out, netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0"))
		case strings.Contains(entry, "/"):
			p, err := netip.ParsePrefix(entry)
			if err != nil {
				return nil, fmt.Errorf("allow entry %q: %w", entry, err)
			}
			out = append(out, p.Masked())
		default:
			a, err := netip.ParseAddr(entry)
			if err != nil {
				return nil, fmt.Errorf("allow entry %q: %w", entry, err)
			}
			out = append(out, netip.PrefixFrom(a, a.BitLen()))
		}
	}
	return out, nil
}

func hostCheck(hosts []string, next http.Handler) http.Handler {
	trusted := map[string]bool{"host.docker.internal": true}
	if hostname, _ := os.Hostname(); hostname != "" {
		trusted[normHost(hostname)] = true
	}
	for _, h := range hosts {
		trusted[normHost(h)] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if viaUnixSocket(r) || trustedHost(r.Host, trusted) {
			next.ServeHTTP(w, r)
			return
		}
		writeErr(w, http.StatusForbidden, "forbidden: host "+r.Host+" not accepted (use an IP address, localhost or host.docker.internal, or add the name with --host)")
	})
}

func trustedHost(host string, trusted map[string]bool) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = normHost(strings.Trim(host, "[]"))
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || trusted[host]
}

func normHost(h string) string {
	return strings.ToLower(strings.TrimSuffix(h, "."))
}

// ParseHosts parses a comma-separated list of additional trusted DNS host
// names without ports or wildcards.
func ParseHosts(spec string) ([]string, error) {
	var out []string
	for entry := range strings.SplitSeq(spec, ",") {
		entry = normHost(strings.TrimSpace(entry))
		if entry == "" {
			continue
		}
		for _, c := range entry {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_') {
				return nil, fmt.Errorf("host entry %q: want a DNS name, without port or wildcard", entry)
			}
		}
		out = append(out, entry)
	}
	return out, nil
}

func crossOrigin(next http.Handler) http.Handler {
	cop := http.NewCrossOriginProtection()
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusForbidden, "forbidden: cross-origin request")
	}))
	return cop.Handler(next)
}
