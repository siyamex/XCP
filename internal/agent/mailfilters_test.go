package agent

import (
	"errors"
	"strings"
	"testing"
)

func TestRenderFilters(t *testing.T) {
	f := MailFilters{Rules: []FilterRule{
		{
			Name: "Invoices", Conditions: []FilterCondition{{Field: "from", Op: "contains", Value: "billing@"}, {Field: "subject", Op: "matches", Value: "Invoice *"}},
			Action: FilterMove, Folder: "Work/Invoices", Stop: true,
		},
		{
			Any: true, Conditions: []FilterCondition{{Field: "header", Header: "List-Id", Op: "contains", Value: `news "x"`}, {Field: "size", Op: "over", Value: "5000"}},
			Action: FilterRead,
		},
		{Conditions: []FilterCondition{{Field: "body", Op: "not_contains", Value: "unsubscribe"}, {Field: "to", Op: "not_is", Value: "me@example.com"}}, Action: FilterDelete},
	}}
	if err := CheckFilters(f); err != nil {
		t.Fatal(err)
	}
	got := RenderFilters("me@example.com", f)
	want := filterHeader + `me@example.com. Change them in the panel; edits here are overwritten.
require ["body", "fileinto", "imap4flags", "mailbox"];
# Invoices
if allof(header :contains "from" "billing@", header :matches "subject" "Invoice *") {
  fileinto :create "Work/Invoices";
  stop;
}
if anyof(header :contains "List-Id" "news \"x\"", size :over 5000K) {
  addflag "\\Seen";
}
if allof(not body :text :contains "unsubscribe", not header :is ["to", "cc"] "me@example.com") {
  discard;
}
`
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if RenderFilters("me@example.com", MailFilters{}) != "" {
		t.Error("no rules should render nothing")
	}
	raw := RenderFilters("me@example.com", MailFilters{Raw: "keep;\n"})
	if !strings.HasPrefix(raw, filterHeader) || !strings.HasSuffix(raw, "keep;\n") {
		t.Errorf("raw: %q", raw)
	}
}

func TestCheckFilters(t *testing.T) {
	ok := FilterCondition{Field: "from", Op: "contains", Value: "x"}
	for name, f := range map[string]MailFilters{
		"no conditions":    {Rules: []FilterRule{{Action: FilterKeep}}},
		"bad field":        {Rules: []FilterRule{{Conditions: []FilterCondition{{Field: "cc", Op: "is", Value: "x"}}, Action: FilterKeep}}},
		"bad op":           {Rules: []FilterRule{{Conditions: []FilterCondition{{Field: "from", Op: "regex", Value: "x"}}, Action: FilterKeep}}},
		"new line":         {Rules: []FilterRule{{Conditions: []FilterCondition{{Field: "from", Op: "is", Value: "x\";\nredirect \"a@b\""}}, Action: FilterKeep}}},
		"bad header":       {Rules: []FilterRule{{Conditions: []FilterCondition{{Field: "header", Header: "X Bad", Op: "is", Value: "x"}}, Action: FilterKeep}}},
		"size words":       {Rules: []FilterRule{{Conditions: []FilterCondition{{Field: "size", Op: "over", Value: "5M"}}, Action: FilterKeep}}},
		"body is":          {Rules: []FilterRule{{Conditions: []FilterCondition{{Field: "body", Op: "is", Value: "x"}}, Action: FilterKeep}}},
		"no folder":        {Rules: []FilterRule{{Conditions: []FilterCondition{ok}, Action: FilterMove}}},
		"dot folder":       {Rules: []FilterRule{{Conditions: []FilterCondition{ok}, Action: FilterMove, Folder: "../x"}}},
		"folder on delete": {Rules: []FilterRule{{Conditions: []FilterCondition{ok}, Action: FilterDelete, Folder: "x"}}},
		"forward":          {Rules: []FilterRule{{Conditions: []FilterCondition{ok}, Action: "redirect"}}},
		"raw with NUL":     {Raw: "keep;\x00"},
		"raw too long":     {Raw: strings.Repeat("#", MaxFilterRaw+1)},
	} {
		if err := CheckFilters(f); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := CheckFilters(MailFilters{Rules: []FilterRule{{Conditions: []FilterCondition{ok}, Action: FilterCopy, Folder: "Arbeit/Rechnungen 2026"}}}); err != nil {
		t.Errorf("a folder with letters and spaces: %v", err)
	}
	if got := sievecMessage("check.sieve: line 1: error: unknown command 'nope'.\ncheck.sieve: error: validation failed.\n"); got != "line 1: error: unknown command 'nope'.; error: validation failed." {
		t.Errorf("message: %q", got)
	}
}
