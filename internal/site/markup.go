package site

import (
	"html"
	"html/template"
	"regexp"
	"strings"
)

var (
	linkRe = regexp.MustCompile(`\[([^\[\]\n]{1,200})\]\(([^()\s]{1,500})\)`)
	boldRe = regexp.MustCompile(`\*\*([^*\n]{1,500})\*\*`)
)

// inline escapes a line, then turns **bold** and [text](address) into markup. An address CheckURL refuses stays as it was typed.
func inline(s string, href func(string) string) string {
	var b strings.Builder
	last := 0
	esc := func(t string) string { return boldRe.ReplaceAllString(html.EscapeString(t), "<strong>$1</strong>") }
	for _, m := range linkRe.FindAllStringSubmatchIndex(s, -1) {
		u, err := CheckURL(s[m[4]:m[5]])
		if err != nil {
			continue
		}
		b.WriteString(esc(s[last:m[0]]))
		b.WriteString(`<a href="` + html.EscapeString(href(u)) + `">` + esc(s[m[2]:m[3]]) + `</a>`)
		last = m[1]
	}
	b.WriteString(esc(s[last:]))
	return b.String()
}

// Markup turns the text an owner types into HTML: blank lines make paragraphs, "## " a heading, "- " a list; bold and links as in inline.
// Everything else is escaped.
func Markup(s string, href func(string) string) template.HTML {
	var b strings.Builder
	for _, block := range strings.Split(s, "\n\n") {
		var para, list []string
		flush := func() {
			if len(para) > 0 {
				b.WriteString("<p>" + strings.Join(para, "<br>") + "</p>")
			}
			if len(list) > 0 {
				b.WriteString("<ul><li>" + strings.Join(list, "</li><li>") + "</li></ul>")
			}
			para, list = nil, nil
		}
		for _, l := range strings.Split(block, "\n") {
			l = strings.TrimSpace(l)
			switch {
			case l == "":
			case strings.HasPrefix(l, "## "):
				flush()
				b.WriteString("<h2>" + inline(l[3:], href) + "</h2>")
			case strings.HasPrefix(l, "- "):
				if len(para) > 0 {
					flush()
				}
				list = append(list, inline(l[2:], href))
			default:
				if len(list) > 0 {
					flush()
				}
				para = append(para, inline(l, href))
			}
		}
		flush()
	}
	return template.HTML(b.String()) //nolint:gosec // G203: every piece is escaped above
}
