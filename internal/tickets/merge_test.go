package tickets_test

import (
	"errors"
	"testing"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/store"
)

func TestMergeAndRate(t *testing.T) {
	e := newEnv(t)
	one, two, other := e.open(t, e.alice, "Site down").Ticket.ID, e.open(t, e.alice, "Site still down").Ticket.ID, e.open(t, e.carol, "Carol's").Ticket.ID
	if _, err := e.svc.Merge(ctx, client, e.alice, one, two); !errors.Is(err, apperr.ErrForbidden) {
		t.Error("the customer merged", err)
	}
	if _, err := e.svc.Merge(ctx, client, e.r2, one, other); err == nil {
		t.Error("another reseller merged")
	}
	if _, err := e.svc.Merge(ctx, client, e.admin, one, other); err == nil {
		t.Error("tickets of two customers were merged")
	}
	if _, err := e.svc.Merge(ctx, client, e.r1, one, one); err == nil {
		t.Error("a ticket was merged into itself")
	}
	if _, err := e.svc.Rate(ctx, client, e.alice, two, 5, ""); err == nil {
		t.Error("rated before an answer")
	}
	if _, err := e.svc.Reply(ctx, client, e.r1, two, "On it", false, nil); err != nil {
		t.Fatal(err)
	}
	th, err := e.svc.Merge(ctx, client, e.r1, one, two)
	if err != nil || th.Ticket.ID != two || len(th.Messages) != 3 || th.Ticket.Status != store.TicketOpen {
		t.Fatalf("%+v %v", th, err)
	}
	if old, err := e.svc.Get(ctx, e.alice, one); err != nil || old.Ticket.MergedInto != two || old.Ticket.Status != store.TicketClosed || len(old.Messages) != 0 {
		t.Fatalf("%+v %v", old, err)
	}
	if _, err := e.svc.Reply(ctx, client, e.alice, one, "hello", false, nil); err == nil {
		t.Error("the merged ticket took a message")
	}
	if _, err := e.svc.Merge(ctx, client, e.r1, two, one); err == nil {
		t.Error("merged back into a merged ticket")
	}

	if _, err := e.svc.Close(ctx, client, e.r1, two); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 6} {
		if _, err := e.svc.Rate(ctx, client, e.alice, two, n, ""); err == nil {
			t.Errorf("%d stars", n)
		}
	}
	if _, err := e.svc.Rate(ctx, client, e.r1, two, 5, ""); !errors.Is(err, apperr.ErrForbidden) {
		t.Error("the answering side rated itself", err)
	}
	if th, err := e.svc.Rate(ctx, client, e.alice, two, 4, "Quick"); err != nil || th.Ticket.Rating != 4 || th.Ticket.RatingNote != "Quick" {
		t.Fatalf("%+v %v", th, err)
	}
	if r, err := e.svc.Report(ctx, e.r1); err != nil || r.Rating != 4 || r.Rated != 1 {
		t.Fatalf("%+v %v", r, err)
	}
}
