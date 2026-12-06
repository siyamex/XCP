package advisor

import (
	"testing"
	"time"
)

func TestRelayOpen(t *testing.T) {
	for _, c := range []struct {
		nets, restr string
		open        bool
	}{
		{"127.0.0.0/8 [::1]/128", "permit_mynetworks, permit_sasl_authenticated, reject_unauth_destination", false},
		{"127.0.0.0/8 [::1]/128", "permit_mynetworks permit_sasl_authenticated defer_unauth_destination", false},
		{"0.0.0.0/0", "reject_unauth_destination", true},
		{"127.0.0.0/8, ::/0", "reject_unauth_destination", true},
		{"[::]/0", "reject_unauth_destination", true},
		{"10.0.0.0/8 192.168.0.0/16", "reject_unauth_destination", false},
		{"127.0.0.0/8", "permit", true},
		{"127.0.0.0/8", "permit_mynetworks, permit", true},
		{"127.0.0.0/8", "permit_mynetworks, reject_unauth_destination, permit", false}, // refused before the permit is read
		{"127.0.0.0/8", "permit_mynetworks, permit_sasl_authenticated", true},          // no decision: let through
		{"127.0.0.0/8", "", true},
	} {
		if open, why := RelayOpen(c.nets, c.restr, ""); open != c.open || (open && why == "") {
			t.Errorf("%q %q: %v %q", c.nets, c.restr, open, why)
		}
	}
}

func TestRelayOpenOldStyle(t *testing.T) {
	// With no relay restrictions, the recipient restrictions are what relay control is.
	if open, _ := RelayOpen("127.0.0.0/8", "", "permit_mynetworks, reject_unauth_destination"); open {
		t.Error("an old style configuration that refuses unknown destinations is open")
	}
	if open, _ := RelayOpen("127.0.0.0/8", "", "permit_mynetworks, permit_sasl_authenticated"); !open {
		t.Error("an old style configuration with no refusal is closed")
	}
	// The relay restrictions win when they are there.
	if open, _ := RelayOpen("127.0.0.0/8", "reject_unauth_destination", "permit"); open {
		t.Error("the recipient restrictions overrode the relay restrictions")
	}
}

func TestPHPSupport(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	for branch, want := range map[string]string{
		"8.6": SupportOK, "8.4": SupportOK, "8.3": SupportOK,
		"8.2": SupportEnding, // security support ends on 31 December 2026
		"8.1": SupportEnded, "7.4": SupportEnded, "5.6": SupportEnded,
		"9.0": SupportUnknown, "": SupportUnknown, "8.2.1": SupportUnknown,
	} {
		if got := PHPSupport(branch, now); got != want {
			t.Errorf("%s: %s, want %s", branch, got, want)
		}
	}
	// The last day counts whole.
	if got := PHPSupport("8.2", time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC)); got != SupportEnding {
		t.Errorf("on the last day: %s", got)
	}
	if got := PHPSupport("8.2", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)); got != SupportEnded {
		t.Errorf("the day after: %s", got)
	}
	if got := PHPSupport("8.2", time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)); got != SupportOK {
		t.Errorf("three months before: %s", got)
	}
}
