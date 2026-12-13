package uptime

import (
	"net/netip"
	"testing"
)

// AllowForTest makes the given addresses count as the server's own until the test ends.
func AllowForTest(t *testing.T, ips ...string) {
	t.Helper()
	old := serverIPs
	serverIPs = func() []string { return ips }
	t.Cleanup(func() { serverIPs = old })
}

// PublicOrOwn exposes the address check.
func PublicOrOwn(addr string, own []string) bool {
	return publicOrOwn(netip.MustParseAddr(addr), own)
}
