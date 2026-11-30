package agent

import (
	"context"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Custom Apache directives (ADM-WEB-03, ADR-0054): the admin's own lines
// at the end of every served virtual host (the global include, a file every
// vhost includes), of an account's vhosts, or of one domain's. They come
// last, so they can override what XCP renders; Apache must accept them
// ("apachectl -t") or nothing changes.
const (
	WebIncludeConf = "include.conf"
	MaxWebInclude  = 16 << 10
)

var vhostTagRe = regexp.MustCompile(`(?i)</?\s*virtualhost\b`)

// CheckWebInclude validates custom directives: text of at most 16 KiB that
// stays inside its virtual host.
func CheckWebInclude(s string) error {
	switch {
	case len(s) > MaxWebInclude:
		return invalid("custom directives are at most %d KiB", MaxWebInclude>>10)
	case !utf8.ValidString(s):
		return invalid("custom directives are not UTF-8 text")
	case vhostTagRe.MatchString(s):
		return invalid("custom directives go inside the virtual host: no <VirtualHost> sections")
	}
	for _, r := range s {
		if r < 0x20 && r != '\t' && r != '\n' && r != '\r' || r == 0x7f {
			return invalid("custom directives hold a control character")
		}
	}
	return nil
}

// indentInclude normalises line ends and indents the lines to sit inside a
// <VirtualHost>; "" stays "".
func indentInclude(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if l = strings.TrimRight(l, " \t\r"); l != "" {
			lines[i] = "    " + l
		} else {
			lines[i] = ""
		}
	}
	return "    # Custom directives (ADM-WEB-03)\n" + strings.Join(lines, "\n")
}

// includeConf is the global file, as Apache names it (a Unix path).
func (w *Web) includeConf() string {
	return path.Join(path.Dir(w.VhostDir), WebIncludeConf)
}

// SetWebInclude writes the global custom directives, which every served
// virtual host includes, checks Apache's configuration and reloads it; the
// old file comes back if Apache refuses them.
func (w *Web) SetWebInclude(ctx context.Context, content string) (bool, error) {
	if err := CheckWebInclude(content); err != nil {
		return false, err
	}
	var b []byte
	if body := strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n")); body != "" {
		b = []byte("# Managed by XCP: the admin's custom directives for every website (ADM-WEB-03).\n" + body + "\n")
	}
	f := managedFile{dir: filepath.Dir(w.VhostDir), name: WebIncludeConf, content: b, unit: apacheUnit}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.write(ctx, []managedFile{f}, w.PHPVersions())
}
