package firewall

import (
	"net/netip"
	"slices"
	"testing"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// A node gets the bans, the deny list and the port 25 rule only, never this server's ports, restrictions, rate limit or countries, and always lets the panel in (ADR-0166).
func TestNodeRequest(t *testing.T) {
	full := &agentv1.FirewallApplyRequest{
		Enabled: true, Closed: true, OpenPorts: []*agentv1.FirewallPort{{Port: "22", Proto: "tcp"}},
		Allow: []string{"192.0.2.0/24"}, Deny: []string{"198.51.100.0/24"}, Bans: []*agentv1.FirewallBan{{Ip: "203.0.113.9", Seconds: 600}},
		Restrictions: []*agentv1.FirewallRestriction{{Name: "ssh"}}, RateLimit: true, RatePerMinute: 10, SmtpOnlyMta: true,
		GeoMode: "block", Geo4: []string{"10.0.0.0/8"},
	}
	n := NodeRequest(full, []netip.Addr{netip.MustParseAddr("203.0.113.1"), netip.MustParseAddr("2001:db8::1")})
	if !n.GetEnabled() || n.GetClosed() || len(n.GetOpenPorts()) != 0 || len(n.GetRestrictions()) != 0 || n.GetRateLimit() || !n.GetSmtpOnlyMta() || n.GetGeoMode() != "" {
		t.Fatalf("more than bans went to the node: %v", n)
	}
	if !slices.Equal(n.GetAllow(), []string{"192.0.2.0/24", "203.0.113.1/32", "2001:db8::1/128"}) || !slices.Equal(n.GetDeny(), full.GetDeny()) || len(n.GetBans()) != 1 {
		t.Fatalf("allow, deny, bans: %v", n)
	}
	if len(full.GetAllow()) != 1 {
		t.Fatal("the server's own request was changed")
	}
	if off := NodeRequest(&agentv1.FirewallApplyRequest{}, nil); off.GetEnabled() {
		t.Fatal("a firewall that is off is on on the nodes")
	}
}
