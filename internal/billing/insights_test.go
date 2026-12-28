package billing

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

func TestInsights(t *testing.T) {
	r := newRig(t)
	r.configure()
	acc, _ := r.monthlyCustomer("tom")
	_, _ = r.monthlyCustomer("ann")
	ctx, c := context.Background(), auth.Client{}
	inv, err := r.s.CreateInvoice(ctx, c, r.admin, ManualInvoiceInput{AccountID: acc, Currency: "usd", Lines: []Line{{Description: "Work", AmountMinor: 2000}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.s.MarkPaid(ctx, c, r.admin, inv.ID, MarkPaidInput{Method: "cash"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	_, _ = r.db.W.Exec(`INSERT INTO tickets (id, subject, status, opener_id, opener_role, opener_name, handler_id, created_at, updated_at, priority) VALUES ('T1', 'Help', 'open', 'U', 'user', 'Tom', '', ?, ?, 'high')`, store.FormatTime(now), store.FormatTime(now))
	from, to := now.AddDate(0, 0, -1), now.AddDate(0, 0, 1)
	in, err := r.s.Insights(ctx, r.admin, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(in.Days) != 1 || in.Days[0].Invoices != 3 || in.Days[0].TotalMinor != 3000 || len(in.Weeks) == 0 {
		t.Fatalf("days %+v weeks %+v", in.Days, in.Weeks)
	}
	if len(in.Customers) != 2 || in.Customers[0].Customer != "tom" || in.Customers[0].TotalMinor != 2500 {
		t.Fatalf("customers: %+v", in.Customers)
	}
	methods := map[string]int64{}
	for _, m := range in.Methods {
		methods[m.Method] = m.AmountMinor
	}
	if methods["stripe"] != 1000 || methods["cash"] != 2000 {
		t.Fatalf("methods: %+v", in.Methods)
	}
	if len(in.Cohorts) != 1 || in.Cohorts[0].New != 2 || in.Cohorts[0].Active != 2 {
		t.Fatalf("cohorts: %+v", in.Cohorts)
	}
	if in.Tickets.Opened != 1 || in.Tickets.OpenNow != 1 || in.Tickets.ByPriority["high"] != 1 {
		t.Fatalf("tickets: %+v", in.Tickets)
	}
	me := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: acc}, Session: &store.Session{}}
	if _, err := r.s.Insights(ctx, me, from, to); err == nil {
		t.Fatal("a customer read the figures")
	}
	rep, err := r.s.Report(ctx, r.admin, from, to)
	if err != nil {
		t.Fatal(err)
	}
	pdf := ReportPDF(rep, in)
	if !bytes.HasPrefix(pdf, []byte("%PDF")) || !strings.Contains(string(pdf), "(Customers who paid most)") || !strings.Contains(string(pdf), "(tom 2 invoices)") {
		t.Fatal("report PDF")
	}
}
