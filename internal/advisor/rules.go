package advisor

import (
	"net/netip"
	"strings"
	"time"
)

// RelayOpen says whether Postfix would relay mail for anyone, from its
// mynetworks and smtpd_relay_restrictions, and why. Where the relay
// restrictions are empty, as in a configuration older than Postfix 2.10,
// smtpd_recipient_restrictions is what controls relaying.
func RelayOpen(mynetworks, relay, recipient string) (bool, string) {
	restrictions := relay
	if strings.TrimSpace(relay) == "" {
		restrictions = recipient
	}
	for _, n := range strings.FieldsFunc(mynetworks, func(r rune) bool { return r == ' ' || r == ',' || r == '\t' || r == '\n' }) {
		n = strings.Trim(n, "[]")
		n = strings.Replace(n, "]/", "/", 1) // [::]/0 is ::/0
		if p, err := netip.ParsePrefix(n); err == nil && p.Bits() == 0 {
			return true, "mynetworks " + n
		}
	}
	// The list is read in order. The last word decides when nothing before it does, and a list that
	// ends without any decision lets the mail through.
	for _, t := range strings.FieldsFunc(restrictions, func(r rune) bool { return r == ' ' || r == ',' || r == '\t' || r == '\n' }) {
		switch t {
		case "permit":
			return true, "smtpd_relay_restrictions: permit"
		case "reject_unauth_destination", "defer_unauth_destination", "reject", "defer":
			return false, ""
		}
	}
	return true, "smtpd_relay_restrictions: nothing refuses unknown destinations"
}

// Support of a PHP branch.
const (
	SupportOK      = "ok"
	SupportEnding  = "ending" // security fixes end within 60 days
	SupportEnded   = "ended"
	SupportUnknown = "unknown"
)

// phpEnd is the last day of security support of a PHP branch, or for
// the old ones its end of life. From https://www.php.net/supported-versions.php
// and https://www.php.net/eol.php, read on 2026-12-06.
var phpEnd = map[string]time.Time{
	"8.6": date(2030, 12, 31), "8.5": date(2029, 12, 31), "8.4": date(2028, 12, 31), "8.3": date(2027, 12, 31), "8.2": date(2026, 12, 31),
	"8.1": date(2025, 12, 31), "8.0": date(2023, 11, 26), "7.4": date(2022, 11, 28), "7.3": date(2021, 12, 6), "7.2": date(2020, 11, 30),
	"7.1": date(2019, 12, 1), "7.0": date(2019, 1, 10), "5.6": date(2018, 12, 31),
}

func date(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

// PHPSupport says how long a PHP branch ("8.3") gets security fixes, at now.
// A branch the table does not know (newer than it) is unknown, not fine.
func PHPSupport(branch string, now time.Time) string {
	end, ok := phpEnd[branch]
	if !ok {
		return SupportUnknown
	}
	end = end.Add(24 * time.Hour) // the whole last day
	switch {
	case !now.Before(end):
		return SupportEnded
	case end.Sub(now) <= 60*24*time.Hour:
		return SupportEnding
	}
	return SupportOK
}
