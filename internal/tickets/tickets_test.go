package tickets_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/tickets"
	"github.com/siyamex/XCP/internal/validate"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.7"}
)

type env struct {
	svc               *tickets.Service
	db                *store.DB
	events            []tickets.Event
	admin, r1, r2     *auth.Principal
	alice, bob, carol *auth.Principal // alice: r1's customer; bob: the admin's; carol: r2's
}

func pr(role, id, name, account string) *auth.Principal {
	return &auth.Principal{Login: &store.Login{ID: id, Username: name, Role: role, AccountID: account}, Session: &store.Session{}}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: "F", Name: "F", Features: []string{"ssh"}}, true); err != nil {
			return err
		}
		if err := store.SavePackage(ctx, tx, &store.Package{ID: "P", Name: "P", FeatureListID: "F", Limits: []byte(`{}`)}, true); err != nil {
			return err
		}
		for _, id := range []string{"R1", "R2"} {
			if err := store.CreateLogin(ctx, tx, &store.Login{ID: id, Username: strings.ToLower(id), Role: store.RoleReseller, PasswordHash: "x", Status: store.LoginActive}); err != nil {
				return err
			}
		}
		for i, a := range []struct{ id, owner string }{{"alice", "R1"}, {"bob", ""}, {"carol", "R2"}} {
			if err := store.InsertAccount(ctx, tx, &store.Account{ID: a.id, Username: a.id, UID: 10001 + i, PackageID: "P", PrimaryDomain: a.id + ".example", Status: store.AccountActive, OwnerID: a.owner}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{
		db: db, svc: tickets.NewService(db, audit.NewRecorder(db)),
		admin: pr(store.RoleAdmin, "A", "root", ""), r1: pr(store.RoleReseller, "R1", "r1", ""), r2: pr(store.RoleReseller, "R2", "r2", ""),
		alice: pr(store.RoleUser, "LA", "alice", "alice"), bob: pr(store.RoleUser, "LB", "bob", "bob"), carol: pr(store.RoleUser, "LC", "carol", "carol"),
	}
	e.svc.OnMessage = func(_ context.Context, ev tickets.Event) { e.events = append(e.events, ev) }
	return e
}

func (e *env) open(t *testing.T, who *auth.Principal, subject string) *tickets.Thread {
	t.Helper()
	th, err := e.svc.Create(ctx, client, who, tickets.CreateInput{Subject: subject, Body: "my site is slow"})
	if err != nil {
		t.Fatal(err)
	}
	return th
}

func ids(l tickets.List) []string {
	out := []string{}
	for _, t := range l.Items {
		out = append(out, t.Subject)
	}
	return out
}

func TestWhoHandlesAndWhoSees(t *testing.T) {
	e := newEnv(t)
	ta := e.open(t, e.alice, "alice's ticket")
	tb := e.open(t, e.bob, "bob's ticket")
	tr := e.open(t, e.r1, "reseller to admin")
	if ta.Ticket.Handler != "reseller" || tb.Ticket.Handler != "admin" || tr.Ticket.Handler != "admin" || !ta.Ticket.Mine || ta.Ticket.Status != "open" || ta.Ticket.OpenerName != "alice" {
		t.Fatalf("handlers: %+v %+v %+v", ta.Ticket, tb.Ticket, tr.Ticket)
	}
	if len(e.events) != 3 || !e.events[0].ToHandle || !e.events[0].New || e.events[0].Ticket.HandlerID != "R1" || e.events[1].Ticket.HandlerID != "" {
		t.Errorf("events: %+v", e.events)
	}
	lists := map[string]struct {
		p    *auth.Principal
		want []string
		all  bool
	}{
		"alice":     {e.alice, []string{"alice's ticket"}, false},
		"bob":       {e.bob, []string{"bob's ticket"}, false},
		"carol":     {e.carol, nil, false},
		"r1":        {e.r1, []string{"alice's ticket", "reseller to admin"}, false},
		"r2":        {e.r2, nil, false},
		"admin":     {e.admin, []string{"bob's ticket", "reseller to admin"}, false},
		"admin all": {e.admin, []string{"alice's ticket", "bob's ticket", "reseller to admin"}, true},
	}
	for name, c := range lists {
		l, err := e.svc.List(ctx, c.p, tickets.ListFilter{Status: "", All: c.all})
		got := ids(l)
		if err != nil || len(got) != len(c.want) {
			t.Errorf("%s sees %v (%v), want %v", name, got, err, c.want)
			continue
		}
		for _, w := range c.want {
			found := false
			for _, g := range got {
				found = found || g == w
			}
			if !found {
				t.Errorf("%s misses %q: %v", name, w, got)
			}
		}
	}
	// Waiting: the reseller has one to answer, the customer none.
	if l, _ := e.svc.List(ctx, e.r1, tickets.ListFilter{Status: "", All: false}); l.Waiting != 1 {
		t.Errorf("r1 waiting %d", l.Waiting)
	}
	if l, _ := e.svc.List(ctx, e.alice, tickets.ListFilter{Status: "", All: false}); l.Waiting != 0 || l.Items[0].Waiting {
		t.Errorf("alice waiting %d", l.Waiting)
	}
	// Strangers get nothing, whatever they ask for.
	for name, p := range map[string]*auth.Principal{"carol": e.carol, "r2": e.r2, "bob": e.bob} {
		if _, err := e.svc.Get(ctx, p, ta.Ticket.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s reads alice's ticket: %v", name, err)
		}
		if _, err := e.svc.Reply(ctx, client, p, ta.Ticket.ID, "hi", false, nil); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s writes in alice's ticket: %v", name, err)
		}
		if _, err := e.svc.Close(ctx, client, p, ta.Ticket.ID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s closes alice's ticket: %v", name, err)
		}
	}
	// A reseller does not see another reseller's reseller-to-admin ticket either.
	if _, err := e.svc.Get(ctx, e.r2, tr.Ticket.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("r2 reads r1's ticket: %v", err)
	}
	if _, err := e.svc.Create(ctx, client, e.admin, tickets.CreateInput{Subject: "from the admin", Body: "x"}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("the admin opens a ticket: %v", err)
	}
	if _, err := e.svc.List(ctx, nil, tickets.ListFilter{Status: "", All: false}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("no caller: %v", err)
	}
}

func TestConversationAndStatus(t *testing.T) {
	e := newEnv(t)
	th := e.open(t, e.alice, "slow site")
	id := th.Ticket.ID
	e.events = nil
	// The reseller answers: answered, the customer waits for itself, and is told.
	th, err := e.svc.Reply(ctx, client, e.r1, id, "Looking at it.", false, nil)
	if err != nil || th.Ticket.Status != "answered" || len(th.Messages) != 2 || th.Messages[1].Role != "reseller" || th.Messages[1].Author != "r1" || th.Messages[1].Mine != true {
		t.Fatalf("reply: %+v %v", th, err)
	}
	if len(e.events) != 1 || e.events[0].ToHandle || e.events[0].Message.Body != "Looking at it." || e.events[0].Ticket.AccountID != "alice" {
		t.Errorf("events: %+v", e.events)
	}
	if l, _ := e.svc.List(ctx, e.alice, tickets.ListFilter{Status: "", All: false}); l.Waiting != 1 || !l.Items[0].Waiting {
		t.Errorf("alice should have one waiting: %+v", l)
	}
	if l, _ := e.svc.List(ctx, e.r1, tickets.ListFilter{Status: "", All: false}); l.Waiting != 0 {
		t.Errorf("r1 should not wait: %+v", l)
	}
	// The customer answers: open again, the reseller is told.
	e.events = nil
	th, _ = e.svc.Reply(ctx, client, e.alice, id, "Still slow.", false, nil)
	if th.Ticket.Status != "open" || th.Messages[2].Mine != true || len(e.events) != 1 || !e.events[0].ToHandle || e.events[0].New {
		t.Errorf("customer reply: %+v %+v", th.Ticket, e.events)
	}
	// A note: hidden from the customer, no mail, no change of status.
	e.events = nil
	th, err = e.svc.Reply(ctx, client, e.r1, id, "check the PHP limits first", true, nil)
	if err != nil || th.Ticket.Status != "open" || len(th.Messages) != 4 || !th.Messages[3].Note || len(e.events) != 0 || !th.CanNote {
		t.Fatalf("note: %+v %v %+v", th, err, e.events)
	}
	ct, _ := e.svc.Get(ctx, e.alice, id)
	if len(ct.Messages) != 3 || ct.CanNote || ct.CanEscalate || ct.Ticket.Messages != 4 {
		t.Errorf("the customer sees the note: %+v", ct)
	}
	for _, m := range ct.Messages {
		if m.Note || strings.Contains(m.Body, "PHP limits") {
			t.Errorf("a note leaked: %+v", m)
		}
	}
	if _, err := e.svc.Reply(ctx, client, e.alice, id, "my own note", true, nil); err == nil {
		t.Error("a customer left a note")
	}
	// Closing, and the customer opening it again by writing.
	th, err = e.svc.Close(ctx, client, e.alice, id)
	if err != nil || th.Ticket.Status != "closed" {
		t.Fatalf("close: %+v %v", th, err)
	}
	if l, _ := e.svc.List(ctx, e.r1, tickets.ListFilter{Status: "closed", All: false}); len(l.Items) != 1 {
		t.Errorf("closed list: %v", ids(l))
	}
	if l, _ := e.svc.List(ctx, e.r1, tickets.ListFilter{Status: "open", All: false}); len(l.Items) != 0 {
		t.Errorf("open list: %v", ids(l))
	}
	if _, err := e.svc.List(ctx, e.r1, tickets.ListFilter{Status: "weird", All: false}); err == nil {
		t.Error("a bad status")
	}
	th, _ = e.svc.Reply(ctx, client, e.alice, id, "It came back.", false, nil)
	if th.Ticket.Status != "open" {
		t.Errorf("not reopened: %+v", th.Ticket)
	}
	// Closing twice is no error.
	e.svc.Close(ctx, client, e.r1, id)
	if th, err = e.svc.Close(ctx, client, e.r1, id); err != nil || th.Ticket.Status != "closed" {
		t.Errorf("close twice: %v", err)
	}
}

func TestEscalation(t *testing.T) {
	e := newEnv(t)
	id := e.open(t, e.alice, "billing question").Ticket.ID
	for name, p := range map[string]*auth.Principal{"customer": e.alice, "admin": e.admin} {
		_, err := e.svc.Escalate(ctx, client, p, id, "")
		var c *apperr.Conflict
		if !errors.As(err, &c) || c.Code != "not_escalatable" {
			t.Errorf("%s escalates: %v", name, err)
		}
	}
	if _, err := e.svc.Escalate(ctx, client, e.r2, id, ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another reseller escalates: %v", err)
	}
	e.svc.Reply(ctx, client, e.r1, id, "I need the admin for this.", false, nil)
	e.events = nil
	esc, err := e.svc.Escalate(ctx, client, e.r1, id, "The customer wants a refund; I cannot do that.")
	if err != nil {
		t.Fatal(err)
	}
	// It left the reseller; the admin has it, open, with the note.
	if esc.Handler != "admin" || !esc.Escalated || esc.Status != "open" {
		t.Errorf("after escalating: %+v", esc)
	}
	if len(e.events) != 1 || !e.events[0].ToHandle || e.events[0].Ticket.HandlerID != "" {
		t.Errorf("events: %+v", e.events)
	}
	if l, _ := e.svc.List(ctx, e.r1, tickets.ListFilter{Status: "", All: false}); len(l.Items) != 0 {
		t.Errorf("r1 still has it: %v", ids(l))
	}
	if _, err := e.svc.Get(ctx, e.r1, id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("r1 reads it: %v", err)
	}
	at, err := e.svc.Get(ctx, e.admin, id)
	if err != nil || len(at.Messages) != 3 || !at.Messages[2].Note || !strings.Contains(at.Messages[2].Body, "refund") || at.CanEscalate {
		t.Fatalf("the admin's view: %+v %v", at, err)
	}
	if l, _ := e.svc.List(ctx, e.admin, tickets.ListFilter{Status: "", All: false}); len(l.Items) != 1 || !l.Items[0].Waiting {
		t.Errorf("admin inbox: %v", ids(l))
	}
	ct, _ := e.svc.Get(ctx, e.alice, id)
	if len(ct.Messages) != 2 || ct.Ticket.Handler != "admin" {
		t.Errorf("the customer sees the note or not the change: %+v", ct)
	}
	// The admin answers; the customer is told.
	e.events = nil
	th, _ := e.svc.Reply(ctx, client, e.admin, id, "Refund is on its way.", false, nil)
	if th.Ticket.Status != "answered" || len(e.events) != 1 || e.events[0].ToHandle || e.events[0].Message.AuthorRole != "admin" {
		t.Errorf("admin reply: %+v %+v", th.Ticket, e.events)
	}
	if _, err := e.svc.Escalate(ctx, client, e.r1, id, ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("escalating what it no longer has: %v", err)
	}
	// A reseller's own ticket to the admin cannot be escalated.
	own := e.open(t, e.r1, "my own question")
	if own.CanEscalate {
		t.Error("a reseller's own ticket can be escalated")
	}
	if _, err := e.svc.Escalate(ctx, client, e.admin, own.Ticket.ID, ""); err == nil {
		t.Error("escalated a ticket the admin already handles")
	}
}

func TestInputIsChecked(t *testing.T) {
	e := newEnv(t)
	for name, in := range map[string]tickets.CreateInput{
		"short subject": {Subject: "hi", Body: "x"},
		"long subject":  {Subject: strings.Repeat("a", 151), Body: "x"},
		"control char":  {Subject: "bad\x00subject", Body: "x"},
		"no body":       {Subject: "a subject", Body: "  \n "},
		"long body":     {Subject: "a subject", Body: strings.Repeat("é", 8001)},
		"control body":  {Subject: "a subject", Body: "x\x07y"},
	} {
		var ve *validate.Error
		if _, err := e.svc.Create(ctx, client, e.alice, in); !errors.As(err, &ve) {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
	th, err := e.svc.Create(ctx, client, e.alice, tickets.CreateInput{Subject: "  many   spaces  here ", Body: "line one\r\nline two\tend"})
	if err != nil || th.Ticket.Subject != "many spaces here" || th.Messages[0].Body != "line one\nline two\tend" {
		t.Fatalf("normalised: %+v %v", th, err)
	}
	if _, err := e.svc.Reply(ctx, client, e.alice, th.Ticket.ID, "", false, nil); err == nil {
		t.Error("an empty reply")
	}
	// Ten open tickets at most.
	var err2 error
	for i := 0; i < tickets.MaxOpenPerLogin+1 && err2 == nil; i++ {
		_, err2 = e.svc.Create(ctx, client, e.alice, tickets.CreateInput{Subject: "another one", Body: "x"})
	}
	var c *apperr.Conflict
	if !errors.As(err2, &c) || c.Code != "limit_reached" {
		t.Errorf("no limit: %v", err2)
	}
	// Closing one makes room.
	if _, err := e.svc.Close(ctx, client, e.alice, th.Ticket.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Create(ctx, client, e.alice, tickets.CreateInput{Subject: "room again", Body: "x"}); err != nil {
		t.Errorf("after closing: %v", err)
	}
	// A ticket has at most 200 messages.
	long := e.open(t, e.bob, "a long one")
	var err3 error
	for i := 0; i < tickets.MaxMessages && err3 == nil; i++ {
		_, err3 = e.svc.Reply(ctx, client, e.bob, long.Ticket.ID, "more", false, nil)
	}
	if !errors.As(err3, &c) || c.Code != "limit_reached" {
		t.Errorf("no message limit: %v", err3)
	}
}

// B1: a removed account's tickets stay, for the support history; they just no longer point at an account.
func TestTicketsOutliveTheirAccount(t *testing.T) {
	e := newEnv(t)
	id := e.open(t, e.alice, "going away").Ticket.ID
	if err := e.db.Tx(ctx, func(tx *sql.Tx) error { return store.DeleteAccount(ctx, tx, "alice") }); err != nil {
		t.Fatal(err)
	}
	if v, err := e.svc.Get(ctx, e.admin, id); err != nil || len(v.Messages) == 0 {
		t.Errorf("the ticket of a removed account went with it: %v", err)
	}
}

func TestAuditNamesTheActions(t *testing.T) {
	e := newEnv(t)
	id := e.open(t, e.alice, "audited").Ticket.ID
	e.svc.Reply(ctx, client, e.r1, id, "secret reply text", false, nil)
	e.svc.Close(ctx, client, e.alice, id)
	var n, leaked int
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action LIKE 'ticket.%'`).Scan(&n); err != nil || n != 3 {
		t.Errorf("%d events, want 3: %v", n, err)
	}
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE details LIKE '%secret reply%' OR details LIKE '%my site is slow%'`).Scan(&leaked); err != nil || leaked != 0 {
		t.Errorf("message text in the audit log: %d %v", leaked, err)
	}
}
