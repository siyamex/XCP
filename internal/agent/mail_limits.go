package agent

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/siyamex/XCP/internal/fsx"
	"github.com/siyamex/XCP/internal/mailpolicy"
	"github.com/siyamex/XCP/internal/osinfo"
)

// MailLimitsDir is where the sending limits files are (ADR-0160).
const MailLimitsDir = mailpolicy.LimitsDir

// limitsOf is what the account's limits file says.
func limitsOf(a MailAccount) mailpolicy.Limits {
	l := mailpolicy.Limits{Account: a.Username, PerHour: a.MailPerHour, Held: a.MailHeld, Logins: []string{}, Domains: []string{}}
	for _, d := range a.Domains {
		l.Domains = append(l.Domains, strings.ToLower(d.Name))
		if d.Routing != MailLocal || d.AliasOf != "" {
			continue
		}
		for _, b := range d.Mailboxes {
			if b.Login {
				l.Logins = append(l.Logins, strings.ToLower(b.Local+"@"+d.Name))
			}
		}
	}
	slices.Sort(l.Logins)
	slices.Sort(l.Domains)
	return l
}

// writeLimits keeps the account's limits file; a server without the folder (set up before ADR-0160) has none.
func (m *Mail) writeLimits(a MailAccount) error {
	if m.LimitsDir == "" {
		return nil
	}
	if _, err := os.Stat(m.LimitsDir); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	b, err := json.Marshal(limitsOf(a))
	if err != nil {
		return err
	}
	_, err = writeFile(m.LimitsDir, a.Username+".json", string(b), 0o640, m.LimitsGroup)
	return err
}

// removeLimits drops the account's limits file.
func (m *Mail) removeLimits(username string) error {
	if m.LimitsDir == "" {
		return nil
	}
	root, err := fsx.OpenRoot(m.LimitsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Remove(username + ".json"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// legacyPostfix tells whether this machine's Postfix predates 3.6 (RHEL 9's 3.5): compatibility_level 3.6 and the ">=TLSv1.2" form are refused there.
// A variable so tests can render either.
var legacyPostfix = osinfo.RHEL

// newDovecot tells whether this machine's Dovecot is 2.4 (Debian 13, ADR-0169): its TLS files and a mailbox's limit have other names there.
var newDovecot = osinfo.NewDovecot
