package tickets_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/tickets"
)

func ptr[T any](v T) *T { return &v }

func TestDeskDepartmentsPriorityAssignment(t *testing.T) {
	e := newEnv(t)
	// The admin's desk: two departments and a canned reply. A customer may not set one up.
	o, err := e.svc.SetDesk(ctx, client, e.admin, tickets.DeskInput{
		Departments: []tickets.Department{{Name: "Billing", Email: "billing@example.com"}, {Name: "Technical"}},
		Canned:      []tickets.Canned{{Title: "Thanks", Body: "Thank you, we are on it."}},
	})
	if err != nil || len(o.Departments) != 2 || len(o.Canned) != 1 {
		t.Fatalf("desk: %+v %v", o, err)
	}
	if _, err := e.svc.SetDesk(ctx, client, e.bob, tickets.DeskInput{}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer set a desk: %v", err)
	}
	if _, err := e.svc.SetDesk(ctx, client, e.admin, tickets.DeskInput{Departments: []tickets.Department{{Name: "A", Email: "nope"}}}); err == nil {
		t.Error("a bad address was taken")
	}
	billing := o.Departments[0].ID
	// bob (the admin's customer) sees the admin's departments; alice (r1's) sees none, and may not use the admin's.
	if ob, _ := e.svc.Options(ctx, e.bob); len(ob.Open) != 2 || len(ob.Canned) != 0 {
		t.Errorf("bob's options: %+v", ob)
	}
	if oa, _ := e.svc.Options(ctx, e.alice); len(oa.Open) != 0 {
		t.Errorf("alice's options: %+v", oa)
	}
	if _, err := e.svc.Create(ctx, client, e.alice, tickets.CreateInput{Subject: "wrong desk", Body: "x", DepartmentID: billing}); err == nil {
		t.Error("alice used the admin's department")
	}
	th, err := e.svc.Create(ctx, client, e.bob, tickets.CreateInput{
		Subject: "invoice question", Body: "why two?", DepartmentID: billing, Priority: "high",
		Files: []tickets.File{{Name: `..\..\evil<script>.html`, Data: []byte("<b>hi</b>")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if th.Ticket.Department != "Billing" || th.Ticket.Priority != "high" || th.Ticket.DepartmentID != "" {
		t.Errorf("bob's view: %+v", th.Ticket)
	}
	f := th.Messages[0].Files
	if len(f) != 1 || f[0].Name != "evil_script_.html" || f[0].Size != 9 {
		t.Fatalf("files: %+v", f)
	}
	if name, data, err := e.svc.Attachment(ctx, e.bob, th.Ticket.ID, f[0].ID); err != nil || name != f[0].Name || string(data) != "<b>hi</b>" {
		t.Errorf("download: %q %q %v", name, data, err)
	}
	if _, _, err := e.svc.Attachment(ctx, e.carol, th.Ticket.ID, f[0].ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("carol read bob's file: %v", err)
	}
	if _, err := e.svc.Create(ctx, client, e.bob, tickets.CreateInput{Subject: "big", Body: "x", Files: make([]tickets.File, 4)}); err == nil {
		t.Error("four files were taken")
	}

	// A note's file is the answering side's only.
	nt, err := e.svc.Reply(ctx, client, e.admin, th.Ticket.ID, "internal", true, []tickets.File{{Name: "log.txt", Data: []byte("secret")}})
	if err != nil {
		t.Fatal(err)
	}
	noteFile := nt.Messages[len(nt.Messages)-1].Files[0].ID
	if _, _, err := e.svc.Attachment(ctx, e.bob, th.Ticket.ID, noteFile); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("bob read the note's file: %v", err)
	}

	// Assignment: to a staff login, which hears of it; never to a customer; never on a reseller's ticket.
	if err := e.db.Tx(ctx, func(tx *sql.Tx) error {
		return store.CreateLogin(ctx, tx, &store.Login{ID: "S1", Username: "sam", Role: store.RoleAdmin, PasswordHash: "x", Status: store.LoginActive, StaffAreas: []string{"tickets"}})
	}); err != nil {
		t.Fatal(err)
	}
	var told []string
	e.svc.OnAssign = func(_ context.Context, tk store.Ticket, who string) { told = append(told, tk.ID+":"+who) }
	up, err := e.svc.Update(ctx, client, e.admin, th.Ticket.ID, tickets.UpdateInput{AssigneeID: ptr("S1"), Status: ptr("in_progress"), Priority: ptr("urgent")})
	if err != nil || up.Ticket.Assignee != "sam" || up.Ticket.Status != "in_progress" || up.Ticket.Priority != "urgent" || len(told) != 1 {
		t.Fatalf("assign: %+v %v %v", up.Ticket, err, told)
	}
	if _, err := e.svc.Update(ctx, client, e.admin, th.Ticket.ID, tickets.UpdateInput{AssigneeID: ptr("LB")}); err == nil {
		t.Error("assigned to a customer")
	}
	ta := e.open(t, e.alice, "reseller desk")
	if _, err := e.svc.Update(ctx, client, e.r1, ta.Ticket.ID, tickets.UpdateInput{AssigneeID: ptr("S1")}); err == nil {
		t.Error("a reseller's ticket went to the admin's staff")
	}
	// The opener changes nothing but may reopen a closed ticket.
	if _, err := e.svc.Update(ctx, client, e.bob, th.Ticket.ID, tickets.UpdateInput{Priority: ptr("low")}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("bob changed the priority: %v", err)
	}
	if _, err := e.svc.Close(ctx, client, e.bob, th.Ticket.ID); err != nil {
		t.Fatal(err)
	}
	if re, err := e.svc.Update(ctx, client, e.bob, th.Ticket.ID, tickets.UpdateInput{Status: ptr("open")}); err != nil || re.Ticket.Status != "open" {
		t.Errorf("reopen: %v", err)
	}

	// Filters and search.
	l, err := e.svc.List(ctx, e.admin, tickets.ListFilter{AssigneeID: "S1", Priority: "urgent", DepartmentID: billing})
	if err != nil || len(l.Items) != 1 {
		t.Errorf("filter: %+v %v", l, err)
	}
	if l, _ := e.svc.List(ctx, e.admin, tickets.ListFilter{Query: "two?"}); len(l.Items) != 1 {
		t.Errorf("search in messages: %+v", l)
	}
	if l, _ := e.svc.List(ctx, e.admin, tickets.ListFilter{Query: "100%"}); len(l.Items) != 0 {
		t.Errorf("a %% matched: %+v", l)
	}
	rep, err := e.svc.Report(ctx, e.admin)
	if err != nil || rep.ByStatus["open"] != 1 || rep.ByDepartment["Billing"] != 1 || rep.ByPriority["urgent"] != 1 || len(rep.Opened) != 1 {
		t.Errorf("report: %+v %v", rep, err)
	}
	if _, err := e.svc.Report(ctx, e.bob); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer read the report: %v", err)
	}
}

func TestInboundMail(t *testing.T) {
	e := newEnv(t)
	if err := e.db.Tx(ctx, func(tx *sql.Tx) error {
		for _, l := range []*store.Login{
			{ID: "LB", Username: "bob", Role: store.RoleUser, AccountID: "bob", Email: "Bob@Example.com", PasswordHash: "x", Status: store.LoginActive},
			{ID: "LC", Username: "carol", Role: store.RoleUser, AccountID: "carol", Email: "carol@example.com", PasswordHash: "x", Status: store.LoginActive},
		} {
			if err := store.CreateLogin(ctx, tx, l); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	th, err := e.svc.Inbound(ctx, client, tickets.InboundMail{From: "Bob <bob@example.com>", Subject: "Site down", Body: "Please help"})
	if err != nil || th.Ticket.Subject != "Site down" || th.Messages[0].Via != "email" || th.Ticket.Handler != "admin" {
		t.Fatalf("new by mail: %+v %v", th, err)
	}
	// A reply by mail threads on the ticket in the subject.
	re, err := e.svc.Inbound(ctx, client, tickets.InboundMail{From: "bob@example.com", Subject: "Re: Ticket: Site down [#" + th.Ticket.ID + "]", Body: "Still down"})
	if err != nil || re.Ticket.ID != th.Ticket.ID || len(re.Messages) != 2 {
		t.Fatalf("reply by mail: %+v %v", re, err)
	}
	// carol naming bob's ticket opens her own instead; a stranger is refused.
	other, err := e.svc.Inbound(ctx, client, tickets.InboundMail{From: "carol@example.com", Subject: "[#" + th.Ticket.ID + "]", Body: "hi"})
	if err != nil || other.Ticket.ID == th.Ticket.ID {
		t.Fatalf("carol's mail: %+v %v", other, err)
	}
	if _, err := e.svc.Inbound(ctx, client, tickets.InboundMail{From: "who@else.org", Subject: "spam", Body: "buy"}); err == nil {
		t.Error("a stranger opened a ticket")
	}
}
