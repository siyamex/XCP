package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/fsx"
)

// MailFilters are a mailbox's own filters (USR-MAIL-07): its Sieve script,
// from rules made in the panel or written by hand. It is the mailbox's personal script
// (~/.dovecot.sieve in its home), which Dovecot runs after XCP's spam and
// autoresponder script, as the account's user. The account's user could
// write that file anyway; Dovecot gives personal scripts its default
// extensions only (no programs: no sieve plugins are loaded).
type MailFilters struct {
	Rules []FilterRule
	Raw   string // set: this script instead of the rules
}

// FilterRule is one rule: when its conditions match, do its action.
type FilterRule struct {
	Name       string
	Any        bool // any condition matches; false: all must
	Conditions []FilterCondition
	Action     string // FilterMove, FilterCopy, FilterRead, FilterDelete, FilterKeep
	Folder     string // for move and copy
	Stop       bool   // no later rule runs
}

// FilterCondition tests one part of a message.
type FilterCondition struct {
	Field  string // from, to (To and Cc), subject, header, body, size
	Header string // the header's name for field "header"
	Op     string // contains, not_contains, is, not_is, matches (* and ?), over, under (size, in KB)
	Value  string
}

// Filter actions.
const (
	FilterMove   = "move"
	FilterCopy   = "copy"
	FilterRead   = "read"
	FilterDelete = "delete"
	FilterKeep   = "keep"
)

// Bounds of a mailbox's filters.
const (
	MaxFilterRules      = 50 // of a mailbox
	MaxAccountRules     = 20 // for every mailbox of an account, before its own (ADR-0252)
	MaxFilterConditions = 10
	MaxFilterValue      = 200
	MaxFilterRaw        = 64 << 10
	filterHeader        = "# Managed by XCP (USR-MAIL-07): the filters of "
	personalScript      = ".dovecot.sieve"
	personalBinary      = ".dovecot.svbin"
)

var (
	headerNameRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,60}$`)
	folderPartRe = regexp.MustCompile(`^[\p{L}\p{N} ._&()'-]{1,60}$`)
)

func checkFolder(f string) error {
	if f == "" || len(f) > 200 {
		return invalid("a folder name is 1 to 200 characters")
	}
	for _, part := range strings.Split(f, "/") {
		if !folderPartRe.MatchString(part) || strings.HasPrefix(part, ".") || strings.TrimSpace(part) != part {
			return invalid("%q is not a folder name like Work or Work/Invoices", f)
		}
	}
	return nil
}

// CheckFilters validates a mailbox's filters. The panel uses it too.
func CheckFilters(f MailFilters) error {
	if f.Raw != "" {
		if len(f.Raw) > MaxFilterRaw || !utf8.ValidString(f.Raw) || strings.ContainsRune(f.Raw, 0) {
			return invalid("a Sieve script is UTF-8 text of at most %d KB", MaxFilterRaw>>10)
		}
		return nil
	}
	if len(f.Rules) > MaxFilterRules+MaxAccountRules {
		return invalid("at most %d rules", MaxFilterRules+MaxAccountRules)
	}
	for i, r := range f.Rules {
		at := fmt.Sprintf("rule %d", i+1)
		if len(r.Name) > 100 || strings.ContainsAny(r.Name, "\r\n\x00") {
			return invalid("%s: the name is one line of at most 100 characters", at)
		}
		if len(r.Conditions) == 0 || len(r.Conditions) > MaxFilterConditions {
			return invalid("%s: 1 to %d conditions", at, MaxFilterConditions)
		}
		for _, c := range r.Conditions {
			if err := checkCondition(c); err != nil {
				return invalid("%s: %v", at, err)
			}
		}
		switch r.Action {
		case FilterMove, FilterCopy:
			if err := checkFolder(r.Folder); err != nil {
				return invalid("%s: %v", at, err)
			}
		case FilterRead, FilterDelete, FilterKeep:
			if r.Folder != "" {
				return invalid("%s: only move and copy take a folder", at)
			}
		default:
			return invalid("%s: the action is move, copy, read, delete or keep", at)
		}
	}
	return nil
}

func checkCondition(c FilterCondition) error {
	switch c.Field {
	case "from", "to", "subject", "body":
	case "header":
		if !headerNameRe.MatchString(c.Header) {
			return fmt.Errorf("%q is not a header name", c.Header)
		}
	case "size":
		if c.Op != "over" && c.Op != "under" {
			return errors.New("size is over or under a number of KB")
		}
		if n, err := strconv.Atoi(c.Value); err != nil || n < 1 || n > 1<<20 || strconv.Itoa(n) != c.Value {
			return errors.New("a size is 1 to 1048576 KB")
		}
		return nil
	default:
		return fmt.Errorf("%q is not something a rule can test", c.Field)
	}
	switch c.Op {
	case "contains", "not_contains", "is", "not_is", "matches":
	default:
		return fmt.Errorf("%q is not a test (contains, not_contains, is, not_is, matches)", c.Op)
	}
	if c.Field == "body" && c.Op != "contains" && c.Op != "not_contains" {
		return errors.New("the body can only be searched with contains")
	}
	if c.Value == "" || len(c.Value) > MaxFilterValue || strings.ContainsAny(c.Value, "\r\n\x00") || !utf8.ValidString(c.Value) {
		return fmt.Errorf("a value is one line of 1 to %d characters", MaxFilterValue)
	}
	return nil
}

func renderCondition(c FilterCondition) (string, []string) {
	if c.Field == "size" {
		return "size :" + c.Op + " " + c.Value + "K", nil
	}
	not := strings.HasPrefix(c.Op, "not_")
	match := ":" + strings.TrimPrefix(c.Op, "not_")
	var test string
	var req []string
	switch c.Field {
	case "from":
		test = `header ` + match + ` "from" `
	case "to":
		test = `header ` + match + ` ["to", "cc"] `
	case "subject":
		test = `header ` + match + ` "subject" `
	case "header":
		test = `header ` + match + " " + sieveString(c.Header) + " "
	case "body":
		test, req = `body :text `+match+" ", []string{"body"}
	}
	test += sieveString(c.Value)
	if not {
		test = "not " + test
	}
	return test, req
}

// RenderFilters renders a mailbox's filters as its Sieve script ("" when
// there are none).
func RenderFilters(address string, f MailFilters) string {
	head := filterHeader + address + ". Change them in the panel; edits here are overwritten.\n"
	if f.Raw != "" {
		return head + f.Raw
	}
	if len(f.Rules) == 0 {
		return ""
	}
	need := map[string]bool{}
	var body strings.Builder
	for _, r := range f.Rules {
		conds := make([]string, 0, len(r.Conditions))
		for _, c := range r.Conditions {
			t, req := renderCondition(c)
			conds = append(conds, t)
			for _, x := range req {
				need[x] = true
			}
		}
		join := "allof"
		if r.Any {
			join = "anyof"
		}
		if r.Name != "" {
			body.WriteString("# " + r.Name + "\n")
		}
		body.WriteString("if " + join + "(" + strings.Join(conds, ", ") + ") {\n")
		switch r.Action {
		case FilterMove:
			need["fileinto"], need["mailbox"] = true, true
			body.WriteString("  fileinto :create " + sieveString(r.Folder) + ";\n")
		case FilterCopy:
			need["fileinto"], need["mailbox"], need["copy"] = true, true, true
			body.WriteString("  fileinto :copy :create " + sieveString(r.Folder) + ";\n")
		case FilterRead:
			need["imap4flags"] = true
			body.WriteString("  addflag \"\\\\Seen\";\n")
		case FilterDelete:
			body.WriteString("  discard;\n")
		case FilterKeep:
			body.WriteString("  keep;\n")
		}
		if r.Stop {
			body.WriteString("  stop;\n")
		}
		body.WriteString("}\n")
	}
	var req []string
	for k := range need {
		req = append(req, sieveString(k))
	}
	slices.Sort(req)
	out := head
	if len(req) > 0 {
		out += "require [" + strings.Join(req, ", ") + "];\n"
	}
	return out + body.String()
}

// CheckSieve compiles a script with sievec in a folder of root's own, so a
// script that Dovecot would refuse is refused here, with sievec's message.
func (m *Mail) CheckSieve(ctx context.Context, script string) error {
	if len(script) > MaxFilterRaw+1024 {
		return invalid("the script is too long")
	}
	if m.Run == nil {
		return nil // tests
	}
	dir, err := os.MkdirTemp("", "xcp-sieve-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	root, err := fsx.OpenRoot(dir)
	if err != nil {
		return err
	}
	err = root.WriteFileAtomic("check.sieve", []byte(script), 0o600)
	root.Close()
	if err != nil {
		return err
	}
	if _, err := m.Run.Run(ctx, execx.Cmd{Path: SievecPath, Args: []string{"--", filepath.Join(dir, "check.sieve")}}); err != nil {
		var ee *execx.ExitError
		if errors.As(err, &ee) {
			return invalid("the Sieve script does not compile: %s", sievecMessage(ee.Stderr))
		}
		return err
	}
	return nil
}

// sievecMessage keeps sievec's errors without the temporary file's path.
func sievecMessage(out string) string {
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		if _, rest, ok := strings.Cut(l, "check.sieve: "); ok {
			l = rest
		}
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
		if len(lines) == 5 {
			break
		}
	}
	return strings.Join(lines, "; ")
}

// writeFilters writes or removes the personal script of each of the
// account's mailboxes. A script XCP did not write is kept while the mailbox
// has no filters in the panel.
func (m *Mail) writeFilters(a MailAccount) error {
	root, err := fsx.OpenRoot(filepath.Join(m.HomesRoot, a.Username))
	if err != nil {
		return err
	}
	defer root.Close()
	for _, d := range a.Domains {
		for _, mb := range d.Mailboxes {
			home := "mail/" + d.Name + "/" + mb.Local
			script := ""
			if mb.Filters != nil {
				script = RenderFilters(mb.Local+"@"+d.Name, *mb.Filters)
			}
			if err := writePersonal(root, home, script, a.UID, a.GID); err != nil {
				return fmt.Errorf("filters of %s@%s: %w", mb.Local, d.Name, err)
			}
		}
	}
	return nil
}

func writePersonal(root *fsx.Root, home, script string, uid, gid int) error {
	p := home + "/" + personalScript
	old, err := root.ReadFile(p, MaxFilterRaw+4096)
	exists := err == nil || errors.Is(err, fsx.ErrTooLarge) // a large file is not ours
	if err != nil && !exists && !errors.Is(err, fs.ErrNotExist) {
		return err // a link in the way, for one
	}
	if script == "" {
		if exists && strings.HasPrefix(string(old), filterHeader) {
			_ = root.Remove(home + "/" + personalBinary)
			return root.Remove(p)
		}
		return nil
	}
	if exists && string(old) == script {
		return nil
	}
	// Folders the account owns, made like Dovecot makes them.
	cur := ""
	for _, part := range strings.Split(home, "/") {
		cur = strings.TrimPrefix(cur+"/"+part, "/")
		fi, err := root.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			if err := root.Mkdir(cur, 0o700); err != nil {
				return err
			}
			if err := root.Chown(cur, uid, gid); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return fmt.Errorf("%s is not a folder", cur)
		}
	}
	if err := root.WriteFileAtomic(p, []byte(script), 0o600); err != nil {
		return err
	}
	_ = root.Remove(home + "/" + personalBinary) // Dovecot compiles it again
	return root.Chown(p, uid, gid)
}
