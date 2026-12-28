package billing

import (
	"bytes"
	"context"
	"encoding/csv"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

func TestReportAndCSV(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Tax: &Tax{Country: "DE", ReverseCharge: true, Rules: []TaxRule{{Country: "DE", Name: "MwSt", BP: 1900}}}}); err != nil {
		t.Fatal(err)
	}
	acc, _ := r.monthlyCustomer("rex") // 500 monthly, no country: no tax
	if _, err := r.s.SetAccountProfile(ctx, c, r.admin, acc, Profile{Name: "=HYPERLINK(\"x\")", Country: "DE"}); err != nil {
		t.Fatal(err)
	}
	inv, err := r.s.CreateInvoice(ctx, c, r.admin, ManualInvoiceInput{AccountID: acc, Currency: "usd", Lines: []Line{{Description: "Setup", AmountMinor: 1190}}})
	if err != nil {
		t.Fatal(err)
	}
	r.payByStripe(inv.ID, 1190)
	now := time.Now().UTC()
	from, to := now.AddDate(0, 0, -1), now.AddDate(0, 0, 1)
	if _, err := r.s.Report(ctx, customer(acc), from, to); err == nil {
		t.Fatal("a customer read the report")
	}
	if _, err := r.s.Report(ctx, r.admin, to, from); err == nil {
		t.Fatal("a backwards time was accepted")
	}
	rep, err := r.s.Report(ctx, r.admin, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Services) != 1 || rep.Services[0].New != 1 || rep.Services[0].Cancelled != 0 || rep.Services[0].Month != now.Format("2006-01") {
		t.Fatalf("services: %+v", rep.Services)
	}
	if len(rep.Months) != 1 || rep.Months[0].Invoices != 2 || rep.Months[0].TotalMinor != 1690 || rep.Months[0].TaxMinor != 190 {
		t.Fatalf("months: %+v", rep.Months)
	}
	var de *TaxRow
	for i := range rep.Tax {
		if rep.Tax[i].Country == "DE" {
			de = &rep.Tax[i]
		}
	}
	if de == nil || de.TaxBP != 1900 || de.NetMinor != 1000 || de.TaxMinor != 190 {
		t.Fatalf("tax rows: %+v", rep.Tax)
	}
	if len(rep.MRR) != 1 || rep.MRR[0].AmountMinor != 500 {
		t.Fatalf("mrr: %+v", rep.MRR)
	}
	var buf bytes.Buffer
	if err := r.s.InvoicesCSV(ctx, r.admin, from, to, &buf); err != nil {
		t.Fatal(err)
	}
	lines, err := csv.NewReader(&buf).ReadAll()
	if err != nil || len(lines) != 3 {
		t.Fatalf("csv: %v %v", lines, err)
	}
	last := lines[2]
	if last[6] != `'=HYPERLINK("x")` || last[8] != "DE" || last[11] != "10.00" || last[14] != "1.90" || last[15] != "11.90" {
		t.Fatalf("csv line: %q", last)
	}
	// A cancellation counts in its month; taking it back removes it.
	for _, cancel := range []bool{true, false} {
		if err := r.s.SetCancelled(ctx, c, customer(acc), cancel); err != nil {
			t.Fatal(err)
		}
		rep, err := r.s.Report(ctx, r.admin, from, to)
		if want := map[bool]int{true: 1, false: 0}[cancel]; err != nil || rep.Services[0].Cancelled != want {
			t.Fatalf("cancelled %v: %+v %v", cancel, rep.Services, err)
		}
	}

	// B3: the invoice was paid last month and is refunded now. Last month stays as it was; the refund is taken off this month.
	lastMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 3)
	// a paid invoice cannot be backdated (migration 0124), so the test lifts that guard to make one
	if _, err := r.db.W.ExecContext(ctx, `DROP TRIGGER orders_numbered_frozen`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.db.W.ExecContext(ctx, `UPDATE orders SET paid_at = ? WHERE id = ?`, store.FormatTime(lastMonth), inv.ID); err != nil {
		t.Fatal(err)
	}
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	before, _ := r.s.Report(ctx, r.admin, monthStart.AddDate(0, -1, 0), monthStart)
	// in two halves, the tax of each in proportion (ADR-0203)
	for _, amt := range []int64{595, 0} {
		if err := r.s.Refund(ctx, c, r.admin, inv.ID, RefundInput{ToCredit: true, AmountMinor: amt}); err != nil {
			t.Fatal(err)
		}
	}
	after, _ := r.s.Report(ctx, r.admin, monthStart.AddDate(0, -1, 0), monthStart)
	if len(after.Months) != 1 || after.Months[0] != before.Months[0] || after.Months[0].TotalMinor != 1190 || len(after.Tax) != len(before.Tax) || after.Tax[0] != before.Tax[0] {
		t.Fatalf("last month changed: %+v -> %+v", before, after)
	}
	cur, _ := r.s.Report(ctx, r.admin, monthStart, to)
	if len(cur.Months) != 1 || cur.Months[0].TotalMinor != 500-1190 || cur.Months[0].RefundedMinor != 1190 || cur.Months[0].TaxMinor != -190 || cur.Months[0].Invoices != 1 {
		t.Fatalf("this month: %+v", cur.Months)
	}
	buf.Reset()
	if err := r.s.InvoicesCSV(ctx, r.admin, monthStart, to, &buf); err != nil {
		t.Fatal(err)
	}
	lines, _ = csv.NewReader(&buf).ReadAll()
	var refunds [][]string
	for _, l := range lines {
		if l[2] == "refund" {
			refunds = append(refunds, l)
		}
	}
	if len(refunds) != 2 || refunds[0][15] != "-5.95" || refunds[0][14] != "-0.95" || refunds[1][15] != "-5.95" || refunds[1][19] != store.FormatTime(lastMonth) || refunds[1][18] != "credit" {
		t.Fatalf("refund line: %q", lines)
	}
}

// ADR-0212: a second tax is its own line in the tax table and its own columns in the CSV.
func TestReportSecondTax(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	tax := &Tax{Exclusive: true, Rules: []TaxRule{{Country: "CA", Region: "QC", Name: "GST", BP: 500, Name2: "QST", BP2: 998}}}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Tax: tax}); err != nil {
		t.Fatal(err)
	}
	acc, _ := r.monthlyCustomer("que")
	if _, err := r.s.SetAccountProfile(ctx, c, r.admin, acc, Profile{Name: "Q", Country: "CA", Region: "QC"}); err != nil {
		t.Fatal(err)
	}
	inv, err := r.s.CreateInvoice(ctx, c, r.admin, ManualInvoiceInput{AccountID: acc, Currency: "usd", Lines: []Line{{Description: "Setup", AmountMinor: 10000}}})
	if err != nil {
		t.Fatal(err)
	}
	if inv.AmountMinor != 11498 || inv.Tax2Name != "QST" || inv.Tax2Minor != 998 {
		t.Fatalf("%+v", inv.Receipt)
	}
	r.payByStripe(inv.ID, 11498)
	now := time.Now().UTC()
	rep, err := r.s.Report(ctx, r.admin, now.AddDate(0, 0, -1), now.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, x := range rep.Tax {
		if x.Country == "CA" {
			got[x.TaxName] = x.TaxMinor
		}
	}
	if got["GST"] != 500 || got["QST"] != 998 {
		t.Fatalf("%+v", rep.Tax)
	}
	var buf bytes.Buffer
	if err := r.s.InvoicesCSV(ctx, r.admin, now.AddDate(0, 0, -1), now.AddDate(0, 0, 1), &buf); err != nil {
		t.Fatal(err)
	}
	lines, _ := csv.NewReader(&buf).ReadAll()
	last := lines[len(lines)-1]
	if last[14] != "14.98" || last[20] != "QST" || last[21] != "9.98" || last[22] != "9.98" {
		t.Fatalf("%q", last)
	}
}
