package billing

import (
	"bytes"
	"context"
	"encoding/csv"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/auth"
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
}
