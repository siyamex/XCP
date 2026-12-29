package mail_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/mail"
	"github.com/siyamex/XCP/internal/pwhash"
	"github.com/siyamex/XCP/internal/validate"
)

func rowsByAddress(res mail.ImportResult) map[string]mail.ImportRow {
	out := map[string]mail.ImportRow{}
	for _, r := range res.Rows {
		out[r.Address] = r
	}
	return out
}

func TestImportCSVMakesEverythingOrNothing(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	text := strings.Join([]string{
		"type,address,password,quota_mb,to,reject",
		"mailbox,Anna@alice.example,a long enough password,500,,",
		"mailbox,bob@alice.example,,,,", // no password: one is made
		"forwarder,sales@alice.example,,,anna@alice.example;ceo@elsewhere.example,",
		"forwarder,old@alice.example,,,,This address is not used any more",
		"mailbox,anna@alice.example,,,,", // the same address again
	}, "\n")

	// A dry run says what would happen, and changes nothing.
	dry, err := e.svc.ImportCSV(ctx, client, user, a.ID, mail.ImportInput{CSV: text, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if dry.Applied || !dry.DryRun || dry.Errors != 1 || dry.Mailboxes != 2 || dry.Forwarders != 2 {
		t.Fatalf("dry run: %+v", dry)
	}
	if r := dry.Rows[4]; r.Status != "error" || !strings.Contains(r.Error, "exists already") {
		t.Errorf("the repeat: %+v", r)
	}
	if boxes, _ := e.svc.Overview(ctx, user, a.ID); len(boxes.Mailboxes) != 0 {
		t.Fatalf("a dry run made mailboxes: %+v", boxes.Mailboxes)
	}

	// One bad row and nothing is made.
	res, err := e.svc.ImportCSV(ctx, client, user, a.ID, mail.ImportInput{CSV: text})
	if err != nil || res.Applied || res.Errors != 1 {
		t.Fatalf("with an error: %+v %v", res, err)
	}
	for _, r := range res.Rows {
		if r.Password != "" {
			t.Errorf("a password shown though nothing was made: %+v", r)
		}
	}
	if boxes, _ := e.svc.Overview(ctx, user, a.ID); len(boxes.Mailboxes) != 0 || len(boxes.Forwarders) != 0 {
		t.Fatalf("an import with an error made something: %+v", boxes)
	}

	// Without it, everything is made, with one job.
	good := strings.Join(strings.Split(text, "\n")[:5], "\n")
	res, err = e.svc.ImportCSV(ctx, client, user, a.ID, mail.ImportInput{CSV: good})
	if err != nil || !res.Applied || res.Errors != 0 || res.Mailboxes != 2 || res.Forwarders != 2 || res.JobID == "" {
		t.Fatalf("%+v %v", res, err)
	}
	e.waitJob(t, res.JobID)
	rows := rowsByAddress(res)
	if rows["anna@alice.example"].Status != "created" || rows["anna@alice.example"].Password != "" {
		t.Errorf("anna: %+v", rows["anna@alice.example"])
	}
	made := rows["bob@alice.example"].Password
	if len(made) < 20 || validate.Password(made) != nil {
		t.Errorf("the made password %q", made)
	}
	o, err := e.svc.Overview(ctx, user, a.ID)
	if err != nil || len(o.Mailboxes) != 2 || len(o.Forwarders) != 2 {
		t.Fatalf("%+v %v", o, err)
	}
	for _, m := range o.Mailboxes {
		if m.Address == "anna@alice.example" && m.QuotaMB != 500 {
			t.Errorf("quota %d", m.QuotaMB)
		}
	}
	// The agent has them, with real hashes, and the domain its DKIM key.
	got, ok := e.fake.MailAccount("alice")
	if !ok || len(got.Domains) != 1 || got.Domains[0].DKIMKey == "" || len(got.Domains[0].Mailboxes) != 2 || len(got.Domains[0].Forwarders) != 2 {
		t.Fatalf("the agent: %+v", got)
	}
	for _, m := range got.Domains[0].Mailboxes {
		if !strings.HasPrefix(m.PasswordHash, "{ARGON2ID}$argon2id$") || strings.Contains(m.PasswordHash, made) {
			t.Errorf("hash %q", m.PasswordHash)
		}
	}
	// The made password works for the mailbox, and the audit log has none.
	for _, m := range got.Domains[0].Mailboxes {
		if m.Local == "bob" && !pwhash.Check(m.PasswordHash, made) {
			t.Error("the password that was shown does not open the mailbox")
		}
	}
	var details string
	if err := e.db.R.QueryRowContext(ctx, `SELECT COALESCE(details, '') FROM audit_events WHERE action = 'mail.import'`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(details, made) || strings.Contains(details, "a long enough password") || !strings.Contains(details, `"mailboxes":2`) {
		t.Errorf("audit: %s", details)
	}
}

func TestImportCSVRowErrors(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	_, other := e.account(t, "bob")
	_ = other
	// What exists already.
	o, _ := e.svc.Overview(ctx, user, a.ID)
	dom := o.Domains[0].ID
	if _, err := e.svc.CreateMailbox(ctx, client, user, a.ID, mail.MailboxInput{DomainID: dom, Local: "taken", Password: pw}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateForwarder(ctx, client, user, a.ID, mail.ForwarderInput{DomainID: dom, Local: "fwd", To: []string{"x@elsewhere.example"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateForwarder(ctx, client, user, a.ID, mail.ForwarderInput{DomainID: dom, Local: "nomail", Fail: "gone"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.W.ExecContext(ctx, `UPDATE packages SET limits = ? WHERE id = ?`, `{"mailboxes":4,"mailbox_mb":1000,"forwarders":4}`, e.pkgID); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"mailbox,taken@alice.example,a long enough password":                    "exists already",
		"mailbox,nomail@alice.example,a long enough password":                   "rejects its mail",
		"forwarder,fwd@alice.example,,,x@elsewhere.example":                     "forwarder already",
		"mailbox,x@bob.example,a long enough password":                          "not one of the account's domains",
		"mailbox,x@alice.example.evil,a long enough password":                   "not one of the account's domains",
		"mailbox,no-at-sign,a long enough password":                             "name@example.com",
		"mailbox,@alice.example,a long enough password":                         "name@example.com",
		"mailbox,a..b@alice.example,a long enough password":                     "mailbox name",
		"mailbox,x y@alice.example,a long enough password":                      "mailbox name",
		"mailbox,x@alice.example,short":                                         "password",
		"mailbox,x@alice.example,a long enough password,-5":                     "negative",
		"mailbox,x@alice.example,a long enough password,5000":                   "at most 1000 MB",
		"mailbox,x@alice.example,a long enough password,lots":                   "whole number",
		"mailbox,x@alice.example,a long enough password,,y@elsewhere.example":   "make a forwarder",
		"forwarder,x@alice.example,a long enough password,,y@elsewhere.example": "no password or quota",
		"forwarder,x@alice.example,,,y@elsewhere.example,Gone":                  "either forwards or rejects",
		"forwarder,x@alice.example,,,not an address":                            "",
		"forwarder,x@alice.example,,,":                                          "give 1 to",
		"forwarder,x@alice.example,,,,Gone\u00e9":                               "plain text",
		"thing,x@alice.example,a long enough password":                          "mailbox or forwarder",
	}
	for row, want := range cases {
		res, err := e.svc.ImportCSV(ctx, client, user, a.ID, mail.ImportInput{CSV: "type,address,password,quota_mb,to,reject\n" + row})
		if err != nil || res.Applied || res.Errors != 1 || res.Rows[0].Status != "error" {
			t.Errorf("%q: %+v %v", row, res, err)
			continue
		}
		if want != "" && !strings.Contains(res.Rows[0].Error, want) {
			t.Errorf("%q: error %q lacks %q", row, res.Rows[0].Error, want)
		}
	}

	// Rows against each other and against the package: the same address twice, a mailbox where a
	// reject forwarder is made in the same text, and the limits (4 mailboxes with 1 there, 4 forwarders with 2).
	text := strings.Join([]string{
		"type,address,password,to,reject",
		"mailbox,a@alice.example,a long enough password,,",
		"mailbox,A@alice.example,a long enough password,,", // the same address
		"mailbox,b@alice.example,a long enough password,,",
		"forwarder,b@alice.example,,,No more mail here", // b is a mailbox now
		"forwarder,c@alice.example,,x@elsewhere.example,",
		"mailbox,c@alice.example,a long enough password,,", // a mailbox beside a forwarder to is fine
		"mailbox,d@alice.example,a long enough password,,", // the 5th mailbox: over the limit
		"forwarder,e@alice.example,,x@elsewhere.example,",
		"forwarder,f@alice.example,,x@elsewhere.example,", // the 5th forwarder
	}, "\n")
	res, err := e.svc.ImportCSV(ctx, client, user, a.ID, mail.ImportInput{CSV: text, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]string{3: "exists already", 5: "reject its mail", 8: "no more mailboxes", 10: "no more forwarders"}
	for _, r := range res.Rows {
		if w, bad := want[r.Line]; bad {
			if r.Status != "error" || !strings.Contains(r.Error, w) {
				t.Errorf("line %d: %+v, want error with %q", r.Line, r, w)
			}
		} else if r.Status != "ok" {
			t.Errorf("line %d: %+v", r.Line, r)
		}
	}
}

func TestImportCSVFormats(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	pwd := "a long enough password"
	if _, err := e.db.W.ExecContext(ctx, `UPDATE packages SET limits = ? WHERE id = ?`, `{"mailboxes":500,"forwarders":500}`, e.pkgID); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"semicolons":      "address;password;quota\nx@alice.example;" + pwd + ";100\ny@alice.example;" + pwd + ";",
		"tabs":            "address\tpassword\nx@alice.example\t" + pwd + "\ny@alice.example\t" + pwd,
		"a byte order":    "\ufeffemail,password\nx@alice.example," + pwd + "\ny@alice.example," + pwd,
		"quotes":          "address,password\n\"x@alice.example\",\"a long, enough password\"\ny@alice.example," + pwd,
		"windows lines":   "address,password\r\nx@alice.example," + pwd + "\r\ny@alice.example," + pwd + "\r\n",
		"blank lines":     "\naddress,password\n\nx@alice.example," + pwd + "\n\ny@alice.example," + pwd + "\n\n",
		"columns in case": "Address,PASSWORD\nx@alice.example," + pwd + "\ny@alice.example," + pwd,
	} {
		res, err := e.svc.ImportCSV(ctx, client, user, a.ID, mail.ImportInput{CSV: text, DryRun: true})
		if err != nil || res.Errors != 0 || res.Mailboxes != 2 {
			t.Errorf("%s: %+v %v", name, res, err)
		}
	}
	for name, text := range map[string]string{
		"empty":            "",
		"only spaces":      "  \n \n",
		"only a header":    "address,password",
		"no address":       "password\nx",
		"unknown column":   "address,pasword\nx@alice.example,y",
		"a column twice":   "address,email\nx@alice.example,x@alice.example",
		"a stray quote":    "address,password\nx@alice.example,\"abc",
		"too long":         "address,password\n" + strings.Repeat("x@alice.example,"+pwd+"\n", 3000),
		"too many rows":    "address,password\n" + rowsOf(mail.MaxImportRows+1),
		"too many boxes":   "address,password\n" + rowsOf(mail.MaxImportMailboxes+1),
		"a control letter": "address,password\nx@alice.example,\x00",
	} {
		res, err := e.svc.ImportCSV(ctx, client, user, a.ID, mail.ImportInput{CSV: text, DryRun: true})
		switch name {
		case "too many boxes":
			if err != nil || res.Errors != 1 || !strings.Contains(res.Rows[len(res.Rows)-1].Error, "at most 100 mailboxes") {
				t.Errorf("%s: %+v %v", name, res.Errors, err)
			}
		case "a control letter":
			if err != nil || res.Errors != 1 {
				t.Errorf("%s: %+v %v", name, res.Errors, err)
			}
		default:
			if !fieldIs(err, "csv") {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
	// The text of a header's error names the columns.
	_, err := e.svc.ImportCSV(ctx, client, user, a.ID, mail.ImportInput{CSV: "address,pasword\nx,y", DryRun: true})
	if err == nil || !strings.Contains(err.Error(), "password") {
		t.Errorf("the error does not help: %v", err)
	}
}

func rowsOf(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "u%d@alice.example,a long enough password\n", i)
	}
	return b.String()
}

func fieldIs(err error, name string) bool { return err != nil && field(err, name) }

func TestImportCSVAccessAndLimits(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	_, bob := e.account(t, "bob")
	in := mail.ImportInput{CSV: "address,password\nx@alice.example,a long enough password"}
	if _, err := e.svc.ImportCSV(ctx, client, bob, a.ID, in); err == nil {
		t.Error("bob imported into alice's account")
	}
	if _, err := e.svc.ImportCSV(ctx, client, nil, a.ID, in); err == nil {
		t.Error("nobody imported")
	}
	// Passwords made are different each time, and meet a stricter rule.
	validate.SetPasswordPolicy(30, 4)
	t.Cleanup(func() { validate.SetPasswordPolicy(0, 0) })
	r1, err := e.svc.ImportCSV(ctx, client, user, a.ID, mail.ImportInput{CSV: "address\nm1@alice.example\nm2@alice.example"})
	if err != nil || !r1.Applied {
		t.Fatalf("%+v %v", r1, err)
	}
	p1, p2 := r1.Rows[0].Password, r1.Rows[1].Password
	if p1 == p2 || len(p1) < 30 || validate.Password(p1) != nil || validate.Password(p2) != nil {
		t.Errorf("made passwords %q %q", p1, p2)
	}
	if res, err := e.svc.ImportCSV(ctx, client, user, a.ID, mail.ImportInput{CSV: "address,password\nm3@alice.example,xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx-1A"}); err != nil || !res.Applied {
		t.Errorf("%+v %v", res, err)
	}
}

func TestImportCSVUpdates(t *testing.T) {
	e := newEnv(t)
	a, user := e.account(t, "alice")
	run := func(text string, dry bool) mail.ImportResult {
		t.Helper()
		res, err := e.svc.ImportCSV(ctx, client, user, a.ID, mail.ImportInput{CSV: text, DryRun: dry, Update: true})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	hash := func(local string) (h string, quota int64) {
		t.Helper()
		if err := e.db.R.QueryRowContext(ctx, `SELECT password_hash, quota_mb FROM mailboxes WHERE local_part = ?`, local).Scan(&h, &quota); err != nil {
			t.Fatal(err)
		}
		return h, quota
	}
	const head = "type,address,password,quota_mb,to,reject\n"
	run(head+"mailbox,anna@alice.example,a long enough password,500,,\nmailbox,bob@alice.example,another long password,200,,\nforwarder,sales@alice.example,,,anna@alice.example,", false)
	annaHash, _ := hash("anna")
	bobHash, _ := hash("bob")

	text := head + "mailbox,anna@alice.example,,700,,\nmailbox,bob@alice.example,a brand new password,,,\n" +
		"forwarder,sales@alice.example,,,bob@alice.example;ceo@elsewhere.example,\nmailbox,carl@alice.example,yet another password,,,"
	if dry := run(text, true); dry.Errors != 0 || dry.Updated != 3 || dry.Mailboxes != 1 || dry.Forwarders != 0 || !dry.Rows[0].Update || dry.Rows[3].Update {
		t.Fatalf("dry run: %+v", dry)
	}
	res := run(text, false)
	if !res.Applied || res.Rows[0].Status != "updated" || res.Rows[3].Status != "created" {
		t.Fatalf("%+v", res)
	}
	for _, r := range res.Rows {
		if r.Password != "" {
			t.Errorf("a password was made for %s", r.Address)
		}
	}
	// What the file leaves empty stays.
	if h, q := hash("anna"); h != annaHash || q != 700 {
		t.Errorf("anna: password changed %v, quota %d", h != annaHash, q)
	}
	if h, q := hash("bob"); h == bobHash || q != 200 {
		t.Errorf("bob: password changed %v, quota %d", h != bobHash, q)
	}
	o, _ := e.svc.Overview(ctx, user, a.ID)
	if len(o.Mailboxes) != 3 || len(o.Forwarders) != 1 || strings.Join(o.Forwarders[0].To, ",") != "bob@alice.example,ceo@elsewhere.example" {
		t.Errorf("%+v", o)
	}

	// The same address twice, and a mailbox's address that would reject its mail, are still mistakes.
	if r := run(head+"mailbox,anna@alice.example,,800,,\nmailbox,anna@alice.example,,900,,", false); r.Applied || r.Errors != 1 {
		t.Errorf("twice: %+v", r)
	}
	if r := run(head+"forwarder,anna@alice.example,,,,gone", false); r.Applied || r.Errors != 1 {
		t.Errorf("reject on a mailbox: %+v", r)
	}
	if _, q := hash("anna"); q != 700 {
		t.Errorf("a refused file changed the quota to %d", q)
	}
}
