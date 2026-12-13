// Package netguard keeps outgoing requests to addresses a customer names (a webhook, a page to
// watch) from reaching the server's own network: only public addresses may be connected to.
package netguard

import (
	"fmt"
	"net"
	"net/netip"
	"syscall"
)

var special = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{"100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "0.0.0.0/8", "64:ff9b::/96", "2001:db8::/32", "fc00::/7"} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// Public reports whether an address is a public one: not loopback, private, link-local, shared
// (100.64/10), documentation, multicast, unspecified or reserved. An IPv4 address inside an IPv6
// one is judged as the IPv4 address.
func Public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, p := range special {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// Control is a net.Dialer Control function that refuses a connection to an address for which allow
// returns false (nil allow: Public). It runs for every address tried, redirects included.
func Control(allow func(netip.Addr) bool) func(network, address string, c syscall.RawConn) error {
	if allow == nil {
		allow = Public
	}
	return func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip, err := netip.ParseAddr(host)
		if err != nil {
			return err
		}
		if !allow(ip) {
			return fmt.Errorf("%s is not a public address", ip)
		}
		return nil
	}
}
