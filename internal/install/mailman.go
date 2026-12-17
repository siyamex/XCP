package install

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"regexp"
	"strings"
)

// Mailing lists (ADM-MAIL-13, ADR-0117): Mailman 3's core from the distribution, with its REST API on 127.0.0.1:8001 and its LMTP
// server on 127.0.0.1:8024. The panel talks to the API with a password that only it and Mailman have; Postfix reads Mailman's map of list
// addresses (main.cf names it when it is there).
const (
	MailmanConf   = "/etc/mailman3/mailman.cfg"
	MailmanSecret = SecretsDir + "/mailman-rest" //nolint:gosec // G101: a file path, not a credential
	mailmanUser   = "restadmin"
)

// setINI sets key in section of an INI text (lazr.config style, "key: value"), adding the key at the end of the section when it
// has none. The rest of the text, comments included, is kept.
func setINI(text, section, key, value string) string {
	lines := strings.Split(text, "\n")
	in := false
	last := -1 // the last line of the section
	keyRe := regexp.MustCompile(`^` + regexp.QuoteMeta(key) + `\s*[:=]`)
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			if in {
				break
			}
			in = t == "["+section+"]"
			if in {
				last = i
			}
			continue
		}
		if !in {
			continue
		}
		if keyRe.MatchString(t) {
			lines[i] = key + ": " + value
			return strings.Join(lines, "\n")
		}
		if t != "" {
			last = i
		}
	}
	if last < 0 { // no such section: add it
		return strings.TrimRight(text, "\n") + "\n\n[" + section + "]\n" + key + ": " + value + "\n"
	}
	out := append(append(append([]string{}, lines[:last+1]...), key+": "+value), lines[last+1:]...)
	return strings.Join(out, "\n")
}

func (in *installer) mailmanWanted() bool {
	if in.o.MailingLists {
		return true
	}
	_, err := os.Stat(in.path(MailmanSecret))
	return err == nil // set up by us before: keep it so
}

// mailman installs Mailman and sets it up for the panel. It reports whether Mailman is there (main.cf then lists its map).
func (in *installer) mailman(ctx context.Context) (bool, error) {
	if !in.mailmanWanted() {
		return false, nil
	}
	if in.o.DryRun {
		in.logf("    would install mailman3, give the panel its REST password and let Postfix read its list map")
		return true, nil
	}
	installed, err := in.o.Sys.InstallMailman(ctx)
	if err != nil {
		return false, err
	}
	if installed {
		in.changed("installed mailman3")
	}
	_, listGID, err := in.o.Sys.LookupIDs("list")
	if err != nil {
		return false, err
	}
	in.mailGIDs[rootList] = listGID
	secret := ""
	if b, err := os.ReadFile(in.path(MailmanSecret)); err == nil {
		if _, pw, ok := strings.Cut(strings.TrimSpace(string(b)), ":"); ok && len(pw) >= 32 {
			secret = pw
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if secret == "" {
		b, err := newSecret()
		if err != nil {
			return false, err
		}
		// Mailman takes a password that looks like a hash (64 hex digits is one) for the hash itself, so it never matches: a prefix keeps it a password.
		secret = "xcp_" + strings.TrimSpace(string(b))[:40]
	}
	wroteSecret, err := in.writeFile(MailmanSecret, []byte(mailmanUser+":"+secret+"\n"), 0o640, rootSvc, false)
	if err != nil {
		return false, err
	}
	cur, err := os.ReadFile(in.path(MailmanConf))
	if err != nil {
		return false, err
	}
	want := string(cur)
	want = setINI(want, "mailman", "site_owner", "postmaster@"+strings.ToLower(in.o.Hostname))
	want = setINI(want, "webservice", "admin_user", mailmanUser)
	want = setINI(want, "webservice", "admin_pass", secret)
	// the archiver that keeps each list's posts as a maildir, read by the agent for the panel (ADR-0158); a list archives only when its owner chooses
	want = setINI(want, "archiver.prototype", "enable", "yes")
	wrote, err := in.writeFile(MailmanConf, []byte(want), 0o640, rootList, false)
	if err != nil {
		return false, err
	}
	if err := in.o.Sys.Systemctl(ctx, "enable", "--now", "mailman3.service"); err != nil {
		return false, err
	}
	if installed || wrote || wroteSecret {
		if err := in.o.Sys.Systemctl(ctx, "restart", "mailman3.service"); err != nil {
			return false, err
		}
	}
	return true, nil
}
