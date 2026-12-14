package agent

import (
	"context"
	"encoding/json"
	"path"

	"github.com/siyamex/XCP/internal/fsx"
	"github.com/siyamex/XCP/internal/validate"
)

// CalendarRoot is where Radicale keeps each mailbox's calendars and address books, one folder per address (ADR-0111).
const CalendarRoot = "/var/lib/radicale/collections/collection-root"

// addresses lists the mailbox addresses of an account's mail.
func (a MailAccount) addresses() map[string]bool {
	out := map[string]bool{}
	for _, d := range a.Domains {
		for _, mb := range d.Mailboxes {
			out[mb.Local+"@"+d.Name] = true
		}
	}
	return out
}

// storedAccount reads the fragment last applied for an account, or nil when there is none.
func (m *Mail) storedAccount(username string) *MailAccount {
	root, err := fsx.OpenRoot(m.FragmentDir)
	if err != nil {
		return nil
	}
	defer root.Close()
	b, err := root.ReadFile(username+".json", 64<<20)
	if err != nil {
		return nil
	}
	var a MailAccount
	if json.Unmarshal(b, &a) != nil {
		return nil
	}
	return &a
}

// purgeCalendars removes the calendars and address books of mailboxes that are gone. It is best effort: where Radicale
// is not installed there is nothing to remove, and a failure never stops the mail change it follows.
func (m *Mail) purgeCalendars(addrs map[string]bool) {
	if m.CalendarDir == "" || len(addrs) == 0 {
		return
	}
	root, err := fsx.OpenRoot(m.CalendarDir)
	if err != nil {
		return
	}
	defer root.Close()
	for a := range addrs {
		if e, err := validate.Email(a); err != nil || e != a || path.Base(a) != a {
			continue
		}
		var n int64
		if fi, err := root.Lstat(a); err == nil && fi.IsDir() { // a folder of the mailbox, never something else
			_ = removeTree(context.Background(), root, a, &n)
		}
	}
}
