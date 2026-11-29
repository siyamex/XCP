package agent

import (
	"errors"
	"testing"
)

func TestNTPServersAndTimedatectl(t *testing.T) {
	if err := CheckNTPServers([]string{"ntp.ubuntu.com", "time.cloudflare.com", "192.0.2.123"}); err != nil {
		t.Error(err)
	}
	for _, bad := range [][]string{{"a b"}, {"ntp.example\nFallbackNTP=x"}, {"a", "b", "c", "d", "e"}, {"-x"}} {
		if err := CheckNTPServers(bad); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	m := keyValues("Timezone=Europe/Berlin\nNTP=yes\nNTPSynchronized=no\nNTPMessage={ Leap=0, Mode=4 }\n")
	if m["NTP"] != "yes" || m["NTPSynchronized"] != "no" || m["Timezone"] != "Europe/Berlin" || m["NTPMessage"] != "{ Leap=0, Mode=4 }" {
		t.Errorf("%v", m)
	}
}
