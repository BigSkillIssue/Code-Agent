package wire

import (
	"net/netip"
	"net/url"
	"strings"
)

// ServerURLProblem says why a worker must not speak to the Forge Web server at raw ("" when it may): its
// token travels with every request, so only https will do, or plain http to a server on this machine. The
// text never repeats the address, which may hold a password.
func ServerURLProblem(raw string) string {
	const onlyHTTPS = "--server must be an https:// address (http:// only for this machine: 127.0.0.1, [::1] or localhost)"
	server, err := url.Parse(raw)
	if err != nil {
		return onlyHTTPS
	}
	host := server.Hostname()
	switch {
	case server.User != nil:
		return "--server must not hold a user name or a password"
	case host != "" && server.Scheme == "https":
		return ""
	case server.Scheme == "http" && isLoopback(host):
		return ""
	}
	return onlyHTTPS
}

// isLoopback says whether host is this machine by its text alone: a name that only resolves to it today
// could lead elsewhere tomorrow.
func isLoopback(host string) bool {
	if strings.ToLower(host) == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && (addr == netip.IPv6Loopback() || addr.Is4() && addr.IsLoopback())
}
