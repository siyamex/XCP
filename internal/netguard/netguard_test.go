package netguard_test

import (
	"net"
	"net/netip"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/netguard"
)

func TestPublic(t *testing.T) {
	for addr, want := range map[string]bool{
		"93.184.216.34": true, "8.8.8.8": true, "2606:4700::1111": true, "::ffff:8.8.8.8": true,
		"127.0.0.1": false, "::1": false, "10.1.2.3": false, "172.16.0.9": false, "192.168.1.1": false, "169.254.169.254": false,
		"100.64.0.1": false, "0.0.0.0": false, "224.0.0.1": false, "198.18.0.5": false, "203.0.113.9": false, "240.0.0.1": false,
		"fe80::1": false, "fd00::1": false, "::ffff:10.0.0.1": false, "::": false,
	} {
		if got := netguard.Public(netip.MustParseAddr(addr)); got != want {
			t.Errorf("%s: %v, want %v", addr, got, want)
		}
	}
}

func TestControlRefusesBeforeConnecting(t *testing.T) {
	d := net.Dialer{Control: netguard.Control(nil)}
	_, err := d.Dial("tcp", "127.0.0.1:9")
	if err == nil || !strings.Contains(err.Error(), "not a public address") {
		t.Errorf("dialled a loopback address: %v", err)
	}
	// A custom rule can open one address.
	d = net.Dialer{Control: netguard.Control(func(ip netip.Addr) bool { return ip.IsLoopback() })}
	if _, err := d.Dial("tcp", "127.0.0.1:1"); err != nil && strings.Contains(err.Error(), "not a public address") {
		t.Errorf("the rule was not used: %v", err)
	}
}
