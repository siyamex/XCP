package agent

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// A customer's own Apache directives for a domain (USR-DOM-10, ADR-0087). The
// admin's custom directives (ADM-WEB-03) are raw: a customer's are limited to a
// short list of directives that can change how their own site answers and
// nothing else (no handlers, aliases, includes, modules, rewrites, proxies or
// filesystem access), in a few sections.

// MaxUserInclude is the most a customer may write.
const MaxUserInclude = 8 << 10

const maxUserDepth = 4

var (
	modRe      = regexp.MustCompile(`^!?[A-Za-z0-9_.]{1,60}$`)
	sectionArg = regexp.MustCompile(`^[A-Za-z0-9_./\\()|^$*+?\[\]{}:,-]{1,200}$`)
	headerName = regexp.MustCompile(`^[A-Za-z0-9-]{1,80}$`)
	mimeArg    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+-]*/[A-Za-z0-9][A-Za-z0-9.+*-]*$`)
	extArg     = regexp.MustCompile(`^\.?[A-Za-z0-9_-]{1,20}$`)
	fileArg    = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,120}$`)
	charsetArg = regexp.MustCompile(`^[A-Za-z0-9._-]{1,40}$`)
	langArg    = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})?$`)
	urlPathArg = regexp.MustCompile(`^/[A-Za-z0-9._~/%+@:-]*$`)
	regexArg   = regexp.MustCompile(`^[A-Za-z0-9_./\\()|^$*+?\[\]{}:,%~@-]{1,200}$`)
	targetArg  = regexp.MustCompile(`^(https?://[A-Za-z0-9._~:/?#\[\]@!$&'()*+,;=%-]{1,500}|/[A-Za-z0-9._~/%+@:?#&=-]{0,300})$`)
	ipArg      = regexp.MustCompile(`^[0-9A-Fa-f.:/]{1,60}$`)
)

// splitArgs splits a directive's text into words, keeping a quoted string
// (without its quotes) as one word. ok is false for an unclosed quote or a
// stray backslash before the end of the line.
func splitArgs(s string) (words []string, ok bool) {
	var cur strings.Builder
	in, quoted := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quoted:
			switch {
			case c == '\\' && i+1 < len(s):
				cur.WriteByte(c)
				i++
				cur.WriteByte(s[i])
			case c == '"':
				quoted = false
			default:
				cur.WriteByte(c)
			}
		case c == '"':
			quoted, in = true, true
		case c == ' ' || c == '\t':
			if in {
				words = append(words, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteByte(c)
			in = true
		}
	}
	if quoted {
		return nil, false
	}
	if in {
		words = append(words, cur.String())
	}
	return words, true
}

func oneOf(s string, list ...string) bool {
	for _, x := range list {
		if strings.EqualFold(s, x) {
			return true
		}
	}
	return false
}

// CheckUserInclude validates a customer's directives: only the allowed ones, in
// IfModule, Files, FilesMatch, Location and LocationMatch sections, with
// arguments of the shape each takes.
func CheckUserInclude(s string) error {
	switch {
	case len(s) > MaxUserInclude:
		return invalid("at most %d KiB of directives", MaxUserInclude>>10)
	case !utf8.ValidString(s):
		return invalid("the directives are not UTF-8 text")
	}
	var stack []string
	for n, raw := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fail := func(format string, args ...any) error {
			return invalid("line %d: %s", n+1, fmt.Sprintf(format, args...))
		}
		for _, r := range line {
			if r < 0x20 && r != '\t' || r == 0x7f {
				return fail("a control character")
			}
		}
		if strings.HasSuffix(line, `\`) {
			return fail("a line cannot continue on the next one")
		}
		if strings.Contains(strings.ToLower(line), "expr=") || strings.Contains(strings.ToLower(line), "file(") || strings.Contains(line, "${") {
			return fail("expressions and variables of the server are not allowed")
		}
		if strings.HasPrefix(line, "</") {
			name := strings.TrimSuffix(strings.TrimPrefix(line, "</"), ">")
			if len(stack) == 0 || !strings.EqualFold(stack[len(stack)-1], name) || !strings.HasSuffix(line, ">") {
				return fail("%s closes a section that is not open", line)
			}
			stack = stack[:len(stack)-1]
			continue
		}
		if strings.HasPrefix(line, "<") {
			if !strings.HasSuffix(line, ">") {
				return fail("a section header must end with >")
			}
			words, ok := splitArgs(strings.TrimSuffix(strings.TrimPrefix(line, "<"), ">"))
			if !ok || len(words) != 2 {
				return fail("a section has a name and one argument")
			}
			switch strings.ToLower(words[0]) {
			case "ifmodule":
				if !modRe.MatchString(words[1]) {
					return fail("%q is not a module name", words[1])
				}
			case "files", "filesmatch", "location", "locationmatch":
				if !sectionArg.MatchString(words[1]) {
					return fail("%q is not allowed as the argument of %s", words[1], words[0])
				}
			default:
				return fail("<%s> sections are not allowed", words[0])
			}
			if len(stack) >= maxUserDepth {
				return fail("sections are nested too deeply")
			}
			stack = append(stack, words[0])
			continue
		}
		w, ok := splitArgs(line)
		if !ok || len(w) == 0 {
			return fail("an unclosed quote")
		}
		if err := checkUserDirective(w, line); err != nil {
			return fail("%s", err.Error())
		}
	}
	if len(stack) > 0 {
		return invalid("<%s> is not closed", stack[len(stack)-1])
	}
	return nil
}

func checkUserDirective(w []string, line string) error {
	name, args := strings.ToLower(w[0]), w[1:]
	bad := func(format string, a ...any) error { return fmt.Errorf(format, a...) }
	need := func(lo, hi int) error {
		if len(args) < lo || len(args) > hi {
			return bad("%s has the wrong number of arguments", w[0])
		}
		return nil
	}
	switch name {
	case "header":
		if len(args) > 0 && strings.EqualFold(args[0], "always") {
			args = args[1:]
		}
		if len(args) < 2 || len(args) > 4 || !oneOf(args[0], "set", "append", "add", "merge", "unset", "edit") {
			return bad("Header: use set, append, add, merge, unset or edit, a name and a value")
		}
		if len(args) == 4 && !strings.HasPrefix(strings.ToLower(args[3]), "env=") && !oneOf(args[0], "edit") {
			return bad("Header: too many arguments")
		}
		if !headerName.MatchString(args[1]) {
			return bad("Header: %q is not a header name", args[1])
		}
	case "expiresactive":
		if err := need(1, 1); err != nil || !oneOf(args[0], "on", "off") {
			return bad("ExpiresActive is on or off")
		}
	case "expiresbytype":
		if err := need(2, 2); err != nil || !mimeArg.MatchString(args[0]) {
			return bad("ExpiresByType takes a content type and a time")
		}
	case "expiresdefault":
		if err := need(1, 1); err != nil {
			return err
		}
	case "addtype":
		if len(args) < 2 || !mimeArg.MatchString(args[0]) {
			return bad("AddType takes a content type and file types")
		}
		return allMatch(args[1:], extArg, "AddType: %q is not a file type")
	case "forcetype":
		if err := need(1, 1); err != nil || (!mimeArg.MatchString(args[0]) && !strings.EqualFold(args[0], "none")) {
			return bad("ForceType takes a content type or None")
		}
	case "addcharset":
		if len(args) < 2 || !charsetArg.MatchString(args[0]) {
			return bad("AddCharset takes a character set and file types")
		}
		return allMatch(args[1:], extArg, "AddCharset: %q is not a file type")
	case "adddefaultcharset":
		if err := need(1, 1); err != nil || !charsetArg.MatchString(args[0]) {
			return bad("AddDefaultCharset takes a character set, On or Off")
		}
	case "addencoding":
		if len(args) < 2 || !charsetArg.MatchString(args[0]) {
			return bad("AddEncoding takes an encoding and file types")
		}
		return allMatch(args[1:], extArg, "AddEncoding: %q is not a file type")
	case "addlanguage":
		if len(args) < 2 || !langArg.MatchString(args[0]) {
			return bad("AddLanguage takes a language and file types")
		}
		return allMatch(args[1:], extArg, "AddLanguage: %q is not a file type")
	case "directoryindex":
		if len(args) < 1 || len(args) > 10 {
			return bad("DirectoryIndex takes up to ten file names")
		}
		return allMatch(args, fileArg, "DirectoryIndex: %q is not a file name")
	case "errordocument":
		if err := need(2, 2); err != nil {
			return err
		}
		if code, err := strconv.Atoi(args[0]); err != nil || code < 400 || code > 599 {
			return bad("ErrorDocument: %q is not an error code", args[0])
		}
		// A message is written in quotes; otherwise it is a path of the site or a web address.
		if !strings.Contains(line, `"`) && !targetArg.MatchString(args[1]) {
			return bad("ErrorDocument takes a message in quotes, a path of the site or a web address")
		}
		if len(args[1]) > 500 {
			return bad("ErrorDocument: the message is too long")
		}
	case "redirect", "redirectpermanent", "redirecttemp":
		if name == "redirect" && len(args) == 3 {
			if !isStatus(args[0]) && !oneOf(args[0], "permanent", "temp", "seeother", "gone") {
				return bad("Redirect: %q is not a status", args[0])
			}
			args = args[1:]
		}
		if len(args) != 2 || !urlPathArg.MatchString(args[0]) || !targetArg.MatchString(args[1]) {
			return bad("Redirect takes a path of the site and an address or a path to send it to")
		}
	case "redirectmatch":
		if len(args) == 3 {
			if !isStatus(args[0]) && !oneOf(args[0], "permanent", "temp", "seeother", "gone") {
				return bad("RedirectMatch: %q is not a status", args[0])
			}
			args = args[1:]
		}
		if len(args) != 2 || !regexArg.MatchString(args[0]) || !targetArg.MatchString(strings.NewReplacer("$1", "x", "$2", "x", "$3", "x", "$4", "x").Replace(args[1])) {
			return bad("RedirectMatch takes a pattern and an address or a path to send it to")
		}
	case "addoutputfilterbytype":
		if len(args) < 2 || !strings.EqualFold(args[0], "deflate") {
			return bad("AddOutputFilterByType: only DEFLATE is allowed")
		}
		return allMatch(args[1:], mimeArg, "AddOutputFilterByType: %q is not a content type")
	case "require":
		return checkRequire(args)
	case "limitrequestbody":
		if err := need(1, 1); err != nil {
			return err
		}
		if n, err := strconv.ParseInt(args[0], 10, 64); err != nil || n < 0 || n > 1<<30 {
			return bad("LimitRequestBody is a number of bytes up to 1 GiB")
		}
	case "options":
		if len(args) == 0 {
			return bad("Options needs a value")
		}
		for _, a := range args {
			if !oneOf(a, "+Indexes", "-Indexes", "+MultiViews", "-MultiViews") {
				return bad("Options: only +Indexes, -Indexes, +MultiViews and -MultiViews are allowed, not %q", a)
			}
		}
	case "fileetag":
		for _, a := range args {
			if !oneOf(a, "none", "all", "mtime", "size", "inode", "+mtime", "-mtime", "+size", "-size") {
				return bad("FileETag: %q is not an option", a)
			}
		}
	default:
		return bad("%s is not one of the directives you may use", w[0])
	}
	return nil
}

func isStatus(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n >= 300 && n <= 399
}

func allMatch(list []string, re *regexp.Regexp, format string) error {
	for _, a := range list {
		if !re.MatchString(a) {
			return fmt.Errorf(format, a)
		}
	}
	return nil
}

func checkRequire(args []string) error {
	if len(args) > 0 && strings.EqualFold(args[0], "not") {
		args = args[1:]
	}
	switch {
	case len(args) == 2 && strings.EqualFold(args[0], "all") && oneOf(args[1], "granted", "denied"):
		return nil
	case len(args) >= 2 && strings.EqualFold(args[0], "ip"):
		return allMatch(args[1:], ipArg, "Require ip: %q is not an address or a network")
	}
	return fmt.Errorf("the Require directive takes only \"all granted\", \"all denied\" and \"ip <addresses>\" (optionally with not) are allowed")
}
