package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCalendarsGoWithTheirMailbox(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{"ann@alice.example/cal1", "ann@alice.example/book/sub", "bob@alice.example/cal1", "stranger@other.example/cal1"} {
		if err := os.MkdirAll(filepath.Join(root, p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, p, "ev.ics"), []byte("BEGIN:VCALENDAR"), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "plainfile@alice.example"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "keep.txt"), []byte("keep"), 0o640)
	linked := os.Symlink(outside, filepath.Join(root, "link@alice.example")) == nil

	m := &Mail{CalendarDir: root}
	acct := MailAccount{Username: "alice", Domains: []MailDomain{{Name: "alice.example", Mailboxes: []Mailbox{{Local: "ann"}, {Local: "bob"}}}}}
	if got := acct.addresses(); len(got) != 2 || !got["ann@alice.example"] || !got["bob@alice.example"] {
		t.Fatalf("addresses: %v", got)
	}
	// Ann's mailbox is removed; Bob's stays.
	m.purgeCalendars(map[string]bool{"ann@alice.example": true})
	if _, err := os.Stat(filepath.Join(root, "ann@alice.example")); !os.IsNotExist(err) {
		t.Errorf("Ann's calendars are still there: %v", err)
	}
	for _, p := range []string{"bob@alice.example/cal1/ev.ics", "stranger@other.example/cal1/ev.ics"} {
		if _, err := os.Stat(filepath.Join(root, p)); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
	// Names that are not mailbox addresses, a plain file and a link are not followed or removed.
	bad := map[string]bool{"../outside": true, "bob@alice.example/cal1": true, "plainfile@alice.example": true, "not an address": true, "": true}
	if linked {
		bad["link@alice.example"] = true
	}
	m.purgeCalendars(bad)
	for _, p := range []string{"bob@alice.example/cal1/ev.ics", "plainfile@alice.example"} {
		if _, err := os.Stat(filepath.Join(root, p)); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "keep.txt")); err != nil {
		t.Errorf("a link was followed: %v", err)
	}
	// Without a calendar folder configured nothing happens.
	(&Mail{}).purgeCalendars(map[string]bool{"bob@alice.example": true})
	if _, err := os.Stat(filepath.Join(root, "bob@alice.example")); err != nil {
		t.Errorf("removed with no calendar folder set: %v", err)
	}
	// The whole account goes.
	m.purgeCalendars(acct.addresses())
	if _, err := os.Stat(filepath.Join(root, "bob@alice.example")); !os.IsNotExist(err) {
		t.Errorf("Bob's calendars are still there: %v", err)
	}
}
