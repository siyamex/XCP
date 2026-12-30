package billing

import (
	"bytes"
	"context"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/auth"
)

func TestInvoicePDF(t *testing.T) {
	due := time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	inv := Invoice{
		Receipt: Receipt{
			Number: 42, Date: due, Email: "tom@example.com", AmountMinor: 11900, Currency: "eur", NetMinor: 10000, TaxMinor: 1900, TaxName: "VAT", TaxBP: 1900,
			Seller: Seller{Name: "Hosting (EU) GmbH", Address: "Hauptstraße 1, Berlin", TaxID: "DE123"}, Buyer: &Profile{Name: "Tom Ünal", Country: "DE"}, Method: "bank",
		},
		ID: "ORD1", Status: Active, Created: due, Lines: []Line{{Description: "Basic hosting, monthly, 1 Feb 2027 to 1 Mar 2027", AmountMinor: 11900}},
		Payments: []Payment{{Kind: payIn, Method: "bank", AmountMinor: 11900, Currency: "eur", CreatedAt: "2027-02-01T10:00:00Z"}},
	}
	for i := range 80 { // enough lines for a second page
		inv.Lines = append(inv.Lines, Line{Description: "Line " + strconv.Itoa(i), AmountMinor: 0})
	}
	pdf := InvoicePDF(inv)
	if !bytes.HasPrefix(pdf, []byte("%PDF-1.4")) || !bytes.HasSuffix(pdf, []byte("%%EOF\n")) {
		t.Fatal("not a PDF")
	}
	s := string(pdf)
	for _, want := range []string{"(Invoice 42)", "(Hosting \\(EU\\) GmbH)", "Haupt" + "stra\xdfe", "(Tom \xdcnal)", "(119.00 EUR)", "(VAT 19%)", "/Count 2", "page 2 of 2"} {
		if !strings.Contains(s, want) {
			t.Errorf("PDF lacks %q", want)
		}
	}
	// The xref offsets point at the objects.
	m := regexp.MustCompile(`startxref\n(\d+)`).FindStringSubmatch(s)
	at, _ := strconv.Atoi(m[1])
	if !strings.HasPrefix(s[at:], "xref\n") {
		t.Fatal("startxref is off")
	}
	for i, off := range regexp.MustCompile(`(\d{10}) 00000 n`).FindAllStringSubmatch(s, -1) {
		o, _ := strconv.Atoi(off[1])
		if !strings.HasPrefix(s[o:], strconv.Itoa(i+1)+" 0 obj") {
			t.Fatalf("object %d is not at %d", i+1, o)
		}
	}
	inv.Number, inv.Status = 0, AwaitingPayment
	if s := string(InvoicePDF(inv)); !strings.Contains(s, "(Proforma invoice)") {
		t.Fatal("an unpaid invoice is not a proforma")
	}
}

func TestInvoiceMailsCarryThePDF(t *testing.T) {
	r := newRig(t)
	r.configure()
	acc, _ := r.monthlyCustomer("tom")
	ctx, c := context.Background(), auth.Client{}
	got := make(chan []MailFile, 10)
	r.s.UseMail(func(context.Context, string, string, string) error { return nil })
	r.s.UseMailFiles(func(_ context.Context, _, _, _ string, files []MailFile) error {
		got <- files
		return nil
	})
	inv, err := r.s.CreateInvoice(ctx, c, r.admin, ManualInvoiceInput{AccountID: acc, Currency: "usd", Lines: []Line{{Description: "Setup", AmountMinor: 1000}}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case files := <-got:
		if len(files) != 1 || files[0].Name != "invoice-"+inv.ID+".pdf" || !bytes.HasPrefix(files[0].Data, []byte("%PDF")) {
			t.Fatalf("files: %+v", files)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no email with the PDF")
	}
}

// The store's own words on invoices: titles, a number prefix, a header and a footer (ADR-0237).
func TestInvoiceText(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	for _, bad := range []Invoicing{{GraceDays: 3, Prefix: "IN V"}, {GraceDays: 3, Title: "<b>x</b>"}, {GraceDays: 3, Proforma: "two\nlines"}} {
		if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Invoicing: &bad}); err == nil {
			t.Errorf("%+v was saved", bad)
		}
	}
	iv := Invoicing{GraceDays: 3, Title: "Tax invoice", Proforma: "Bill", Prefix: "INV-", Header: "Company no. 123", Footer: "Thank you for your business."}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Invoicing: &iv}); err != nil {
		t.Fatal(err)
	}
	o := r.order("PBIG", "tina")
	inv, err := r.s.Invoice(ctx, o.ID)
	if err != nil || inv.Title != "Bill" || inv.Header != "Company no. 123" || inv.Footer != "Thank you for your business." {
		t.Fatalf("unpaid: %+v %v", inv, err)
	}
	if err := r.hook(completed("evt_tina", o.ID, "cs_"+strconv.Itoa(len(r.forms)), 500, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(o.ID, Active)
	inv, _ = r.s.Invoice(ctx, o.ID)
	s := string(InvoicePDF(inv))
	for _, want := range []string{"(Tax invoice INV-1)", "(Company no. 123)", "(Thank you for your business.)"} {
		if !strings.Contains(s, want) {
			t.Errorf("PDF lacks %q", want)
		}
	}
}

func TestCreditNotePDF(t *testing.T) {
	inv := Invoice{
		Receipt: Receipt{Number: 42, Date: time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC), AmountMinor: 1000, Currency: "eur", NetMinor: 840, TaxMinor: 160, TaxName: "VAT", TaxBP: 1900, Seller: Seller{Name: "Hosting GmbH"}},
		ID:      "ORD1", Lines: []Line{{Description: "Basic hosting", AmountMinor: 1000}},
		Payments: []Payment{
			{Kind: payIn, Method: "stripe", AmountMinor: 1000, Currency: "eur"},
			{Kind: payOut, Method: "stripe", AmountMinor: 333, Currency: "eur", CreditNo: 7, CreatedAt: "2027-02-03T10:00:00Z", Note: "Too much"},
			{Kind: payOut, Method: "credit", AmountMinor: 667, Currency: "eur", CreditNo: 9},
		},
	}
	for no, want := range map[int64][]string{
		7: {"(Credit note 7)", "(For invoice 42 of 1 February 2027)", "(Reason: Too much)", "(-3.33 EUR)", "(-0.53 EUR)", "(Issued: 3 February 2027)"},
		9: {"(Credit note 9)", "(-6.67 EUR)", "(-1.07 EUR)", "(Added to the credit of the account.)"}, // 0.53 + 1.07 is the invoice's 1.60
	} {
		b, ok := CreditNotePDF(inv, no)
		if !ok {
			t.Fatal(no)
		}
		for _, w := range want {
			if !strings.Contains(string(b), w) {
				t.Errorf("credit note %d lacks %q", no, w)
			}
		}
	}
	if _, ok := CreditNotePDF(inv, 0); ok {
		t.Error("the payment has a credit note")
	}
	if _, ok := CreditNotePDF(inv, 8); ok {
		t.Error("a credit note of another invoice")
	}
}
