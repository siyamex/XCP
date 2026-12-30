package mail_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/mail"
	"github.com/siyamex/XCP/internal/validate"
)

func TestMailboxFilters(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	_, bob := e.account(t, "bob")
	o, err := e.svc.Overview(ctx, user, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	m, err := e.svc.CreateMailbox(ctx, client, user, a.ID, mail.MailboxInput{DomainID: o.Domains[0].ID, Local: "info", Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, m.JobID)

	if f, err := e.svc.Filters(ctx, user, m.ID); err != nil || len(f.Rules) != 0 || f.Raw != "" {
		t.Fatalf("none yet: %+v %v", f, err)
	}
	rules := mail.Filters{Rules: []mail.FilterRule{{
		Name: " Invoices ", Conditions: []mail.FilterCondition{{Field: "from", Op: "contains", Value: "billing@"}},
		Action: "move", Folder: " Work/Invoices ", Stop: true,
	}}}
	if _, err := e.svc.SetFilters(ctx, client, bob, m.ID, rules); err == nil {
		t.Error("bob changes alice's filters")
	}
	out, err := e.svc.SetFilters(ctx, client, user, m.ID, rules)
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, out.JobID)
	if out.Rules[0].Name != "Invoices" || out.Rules[0].Folder != "Work/Invoices" {
		t.Errorf("trimmed: %+v", out.Rules[0])
	}
	acct, _ := e.fake.MailAccount("alice")
	got := acct.Domains[0].Mailboxes[0].Filters
	if got == nil || len(got.Rules) != 1 || got.Rules[0].Folder != "Work/Invoices" || got.Rules[0].Conditions[0].Value != "billing@" {
		t.Fatalf("the agent got %+v", got)
	}

	// Rules for every mailbox go before the mailbox's own (ADR-0252).
	wide := mail.Filters{Rules: []mail.FilterRule{{Name: "All", Conditions: []mail.FilterCondition{{Field: "subject", Op: "contains", Value: "casino"}}, Action: "delete", Stop: true}}}
	if _, err := e.svc.SetAccountFilters(ctx, client, bob, a.ID, wide); err == nil {
		t.Error("bob changes alice's account filters")
	}
	if _, err := e.svc.SetAccountFilters(ctx, client, user, a.ID, mail.Filters{Raw: "keep;"}); err == nil {
		t.Error("a script for all mailboxes")
	}
	out, err = e.svc.SetAccountFilters(ctx, client, user, a.ID, wide)
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, out.JobID)
	acct, _ = e.fake.MailAccount("alice")
	if got := acct.Domains[0].Mailboxes[0].Filters; len(got.Rules) != 2 || got.Rules[0].Name != "All" || got.Rules[1].Name != "Invoices" {
		t.Fatalf("with the account's rules: %+v", got)
	}
	if f, err := e.svc.AccountFilters(ctx, user, a.ID); err != nil || len(f.Rules) != 1 {
		t.Errorf("read back: %+v %v", f, err)
	}
	if out, err = e.svc.SetAccountFilters(ctx, client, user, a.ID, mail.Filters{}); err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, out.JobID)

	var ve *validate.Error
	for name, bad := range map[string]mail.Filters{
		"forward":          {Rules: []mail.FilterRule{{Conditions: []mail.FilterCondition{{Field: "from", Op: "is", Value: "x"}}, Action: "redirect"}}},
		"no conditions":    {Rules: []mail.FilterRule{{Action: "keep"}}},
		"does not compile": {Raw: "not sieve at all;"},
	} {
		if _, err := e.svc.SetFilters(ctx, client, user, m.ID, bad); !errors.As(err, &ve) {
			t.Errorf("%s: %v", name, err)
		} else if name == "does not compile" && !strings.Contains(ve.Message, "does not compile") {
			t.Errorf("message: %q", ve.Message)
		}
	}

	// A script by hand replaces the rules; nothing removes them.
	out, err = e.svc.SetFilters(ctx, client, user, m.ID, mail.Filters{Raw: "require \"fileinto\";\r\nkeep;\r\n"})
	if err != nil || out.Raw != "require \"fileinto\";\nkeep;\n" || len(out.Rules) != 0 {
		t.Fatalf("raw: %+v %v", out, err)
	}
	e.waitJob(t, out.JobID)
	out, err = e.svc.SetFilters(ctx, client, user, m.ID, mail.Filters{})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, out.JobID)
	if acct, _ := e.fake.MailAccount("alice"); acct.Domains[0].Mailboxes[0].Filters != nil {
		t.Errorf("still sent: %+v", acct.Domains[0].Mailboxes[0].Filters)
	}
	if f, _ := e.svc.Filters(ctx, user, m.ID); len(f.Rules) != 0 || f.Raw != "" {
		t.Errorf("after removing: %+v", f)
	}
}
