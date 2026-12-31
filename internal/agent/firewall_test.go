package agent

import (
	"strings"
	"testing"
)

func TestFirewallRender(t *testing.T) {
	r := FirewallRules{
		Enabled: true, Closed: true,
		OpenPorts: []FWPort{{"22", "tcp"}, {"443", "tcp"}, {"30000-30999", "tcp"}, {"53", "udp"}},
		Allow:     []string{"192.0.2.10/32", "2001:db8:1::/48"},
		Deny:      []string{"198.51.100.0/24"},
		Bans:      []FWBan{{"203.0.113.9", 3600}, {"203.0.113.10", 0}, {"2001:db8::9", 60}},
		Restrictions: []FWRestriction{
			{Name: "panel", Ports: []FWPort{{"2443", "tcp"}}, Allowed: []string{"192.0.2.0/24", "2001:db8:2::/48"}},
		},
		RateEnabled: true, RatePerMin: 100, RatePorts: []FWPort{{"22", "tcp"}},
	}
	if err := r.Check(); err != nil {
		t.Fatal(err)
	}
	got := r.Render()
	for _, want := range []string{
		"table inet xcp",
		"delete table inet xcp",
		"192.0.2.10/32", "2001:db8:1::/48", "198.51.100.0/24",
		"203.0.113.9 timeout 3600s", "203.0.113.10", "2001:db8::9 timeout 60s",
		"30000-30999", "2443",
		"hook input priority -10",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("script lacks %q:\n%s", want, got)
		}
	}
	// A permanent ban has no timeout.
	if strings.Contains(got, "203.0.113.10 timeout") {
		t.Error("a permanent ban got a timeout")
	}
	// Closed ends with a drop; open does not.
	if !strings.Contains(got, "drop") {
		t.Error("closed policy never drops")
	}
	open := FirewallRules{Enabled: true, OpenPorts: r.OpenPorts}
	if strings.Contains(open.Render(), "\n\t\tdrop\n") {
		t.Errorf("open policy ends with a catch-all drop:\n%s", open.Render())
	}
}

func TestFirewallCheckRefuses(t *testing.T) {
	bad := []FirewallRules{
		{Enabled: true, OpenPorts: []FWPort{{"0; flush ruleset", "tcp"}}},
		{Enabled: true, OpenPorts: []FWPort{{"22", "icmp"}}},
		{Enabled: true, Allow: []string{"203.0.113.1; drop"}},
		{Enabled: true, Deny: []string{"not-an-address"}},
		{Enabled: true, Bans: []FWBan{{"203.0.113.1\nflush ruleset", 10}}},
		{Enabled: true, Bans: []FWBan{{"203.0.113.1", -5}}},
		{Enabled: true, Restrictions: []FWRestriction{{Name: "x y", Ports: []FWPort{{"22", "tcp"}}, Allowed: []string{"192.0.2.1"}}}},
		{Enabled: true, RateEnabled: true, RatePerMin: 0},
	}
	for i, r := range bad {
		if err := r.Check(); err == nil {
			t.Errorf("rules %d accepted: %+v", i, r)
		}
	}
}

func TestFirewallSMTPOnlyMTA(t *testing.T) {
	// The firewall off: only the SMTP rule.
	r := FirewallRules{SMTPOnlyMTA: true, SMTPUIDs: []int{108}}
	got := r.Render()
	if !strings.Contains(got, "\tchain output {\n\t\ttype filter hook output priority 0; policy accept;\n\t\toifname \"lo\" accept\n\t\ttcp dport 25 meta skuid != { 0, 108 } counter name smtp_blocked reject with tcp reset\n") ||
		strings.Contains(got, "chain input") {
		t.Errorf("smtp only:\n%s", got)
	}
	r.Enabled = true
	if got := r.Render(); !strings.Contains(got, "chain output") || !strings.Contains(got, "chain input") {
		t.Errorf("both:\n%s", got)
	}
	if got := (FirewallRules{Enabled: true}).Render(); strings.Contains(got, "chain output") {
		t.Errorf("no smtp rule asked:\n%s", got)
	}
}

func TestFirewallGeo(t *testing.T) {
	r := FirewallRules{Enabled: true, GeoMode: "block", Geo4: []string{"192.0.2.0/24"}, Geo6: []string{"2001:db8::/32"}}
	if err := r.Check(); err != nil {
		t.Fatal(err)
	}
	got := r.Render()
	for _, want := range []string{
		"\tset geo4 {\n\t\ttype ipv4_addr\n\t\tflags interval\n\t\tauto-merge\n\t\telements = { 192.0.2.0/24 }\n",
		"\t\tct state established,related accept\n\t\tmeta l4proto { tcp, udp } ip saddr @geo4 drop\n\t\tmeta l4proto { tcp, udp } ip6 saddr @geo6 drop\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("block: missing %q in\n%s", want, got)
		}
	}
	r.GeoMode, r.GeoPorts = "allow", []FWPort{{Port: "22", Proto: "tcp"}, {Port: "2083", Proto: "tcp"}}
	got = r.Render()
	if !strings.Contains(got, "\t\ttcp dport { 22, 2083 } ip saddr != @geo4 ip saddr != { 10.0.0.0/8,") || !strings.Contains(got, "ip6 saddr != @geo6 ip6 saddr != { fc00::/7, fe80::/10 } drop") {
		t.Errorf("allow:\n%s", got)
	}
	for _, bad := range []FirewallRules{{GeoMode: "deny"}, {GeoMode: "block", Geo4: []string{"192.0.2.0/24\ndrop"}}} {
		if err := bad.Check(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if strings.Contains((FirewallRules{Enabled: true}).Render(), "geo4") {
		t.Error("geo sets without country blocking")
	}
}

// With the firewall off the bans still hold, after the allow list, and nothing else is refused (ADR-0268).
func TestFirewallBansOnly(t *testing.T) {
	r := FirewallRules{Allow: []string{"192.0.2.10/32"}, Deny: []string{"198.51.100.0/24"}, Bans: []FWBan{{"203.0.113.9", 3600}}, Closed: true}
	got := r.Render()
	want := "\tchain input {\n\t\ttype filter hook input priority -10; policy accept;\n\t\tiifname \"lo\" accept\n\t\tip saddr @allow4 accept\n\t\tip6 saddr @allow6 accept\n" +
		"\t\tip saddr @ban4 drop\n\t\tip6 saddr @ban6 drop\n\t}\n}\n"
	if !strings.HasSuffix(got, want) || !strings.Contains(got, "203.0.113.9 timeout 3600s") {
		t.Errorf("bans only:\n%s", got)
	}
}
