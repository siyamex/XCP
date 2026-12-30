package billing

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ---- the invoice as a PDF file (ADR-0219) ----

// A pdfLine is one line of text at a place on the page.
type pdfLine struct {
	x, y  float64
	size  float64
	font  string // F1 Helvetica, F2 Helvetica-Bold
	text  string
	right bool // x is where the text ends
}

// pdfPage lays text out on A4 pages, from the top down, and starts a new page when one is full.
type pdfPage struct {
	pages [][]pdfLine
	y     float64
}

const (
	pdfW, pdfH    = 595.0, 842.0 // A4 in points
	pdfLeft       = 50.0
	pdfRight      = 545.0
	pdfTop        = 790.0
	pdfBottom     = 60.0
	pdfLineHeight = 14.0
)

func (p *pdfPage) need(h float64) {
	if len(p.pages) == 0 || p.y-h < pdfBottom {
		p.pages = append(p.pages, nil)
		p.y = pdfTop
	}
}

func (p *pdfPage) put(l pdfLine) {
	p.pages[len(p.pages)-1] = append(p.pages[len(p.pages)-1], l)
}

// text writes a line at the left; long text wraps at about the page width.
func (p *pdfPage) text(s string, size float64, bold bool) {
	font := "F1"
	if bold {
		font = "F2"
	}
	for _, part := range wrap(s, int((pdfRight-pdfLeft)/(size*0.5))) {
		p.need(size + 4)
		p.put(pdfLine{x: pdfLeft, y: p.y, size: size, font: font, text: part})
		p.y -= size + 4
	}
}

// row writes a description at the left and an amount at the right.
func (p *pdfPage) row(desc, amount string, bold bool) {
	font := "F1"
	if bold {
		font = "F2"
	}
	parts := wrap(desc, 80)
	for i, part := range parts {
		p.need(pdfLineHeight)
		p.put(pdfLine{x: pdfLeft, y: p.y, size: 10, font: font, text: part})
		if i == len(parts)-1 {
			p.put(pdfLine{x: pdfRight, y: p.y, size: 10, font: font, text: amount, right: true})
		}
		p.y -= pdfLineHeight
	}
}

func (p *pdfPage) gap(h float64) { p.y -= h }

func wrap(s string, width int) []string {
	var out []string
	for _, para := range strings.Split(s, "\n") {
		line := ""
		for _, w := range strings.Fields(para) {
			if line != "" && len(line)+1+len(w) > width {
				out = append(out, line)
				line = ""
			}
			if line != "" {
				line += " "
			}
			line += w
		}
		out = append(out, line)
	}
	return out
}

// helvetica is the width of each character of Helvetica in thousandths of the font size, for right alignment.
// shortcut: digits, letters and common signs by class, not the full metrics table; right-aligned text is amounts.
func helveticaWidth(s string, size float64) float64 {
	w := 0.0
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			w += 556
		case r == '.' || r == ',' || r == ' ':
			w += 278
		case r == '-':
			w += 333
		case r >= 'A' && r <= 'Z':
			w += 667
		default:
			w += 556
		}
	}
	return w * size / 1000
}

// winAnsi writes text as the PDF's WinAnsi bytes: Latin-1 as itself, the euro sign at 0x80, anything else as '?'.
func winAnsi(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '€':
			b.WriteByte(0x80)
		case r == '(' || r == ')' || r == '\\':
			b.WriteByte('\\')
			b.WriteByte(byte(r))
		case r >= 32 && r < 127, r >= 160 && r <= 255:
			b.WriteByte(byte(r)) //nolint:gosec // G115: r is below 256 here
		default:
			b.WriteByte('?')
		}
	}
	return b.String()
}

// render writes the pages as a PDF file.
func (p *pdfPage) render(title string) []byte {
	var buf bytes.Buffer
	var offsets []int
	obj := func(body string) {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	buf.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	n := len(p.pages)
	kids := make([]string, n)
	for i := range n {
		kids[i] = strconv.Itoa(5+2*i) + " 0 R"
	}
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>")
	for i, lines := range p.pages {
		var c strings.Builder
		for _, l := range lines {
			x := l.x
			if l.right {
				x -= helveticaWidth(l.text, l.size)
			}
			fmt.Fprintf(&c, "BT /%s %.1f Tf 1 0 0 1 %.2f %.2f Tm (%s) Tj ET\n", l.font, l.size, x, l.y, winAnsi(l.text))
		}
		fmt.Fprintf(&c, "BT /F1 8 Tf 1 0 0 1 %.2f 30 Tm (%s) Tj ET\n", pdfLeft, winAnsi(fmt.Sprintf("%s - page %d of %d", title, i+1, n)))
		obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.0f %.0f] /Resources << /Font << /F1 3 0 R /F2 4 0 R >> >> /Contents %d 0 R >>", pdfW, pdfH, 6+2*i))
		obj(fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", c.Len(), c.String()))
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, o := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return buf.Bytes()
}

func pdfDay(t time.Time) string { return t.UTC().Format("2 January 2006") }

// seller writes who bills.
func (p *pdfPage) seller(x Invoice) {
	if x.Seller.Name != "" {
		p.text(x.Seller.Name, 10, true)
	}
	if x.Seller.Address != "" {
		p.text(x.Seller.Address, 10, false)
	}
	if x.Seller.TaxID != "" {
		p.text(firstNonEmpty(x.Seller.TaxName, "Tax")+" number: "+x.Seller.TaxID, 10, false)
	}
}

// buyer writes who is billed.
func (p *pdfPage) buyer(x Invoice) {
	p.text("Bill to", 10, true)
	if b := x.Buyer; b != nil {
		for _, v := range []string{b.Name, b.Company, b.Address, strings.TrimSpace(strings.Join([]string{b.Postcode, b.City}, " ")), b.Region, b.Country} {
			if strings.TrimSpace(v) != "" {
				p.text(v, 10, false)
			}
		}
		if b.TaxID != "" {
			p.text("Tax number: "+b.TaxID, 10, false)
		}
	}
	if x.Email != "" {
		p.text(x.Email, 10, false)
	}
}

// CreditNotePDF is the credit note of one refund of an invoice (ADR-0249); ok is false when there is none with this number.
func CreditNotePDF(x Invoice, no int64) (file []byte, ok bool) {
	var before int64 // refunded before this one: the tax parts of an invoice's credit notes add up to its tax
	for _, py := range x.Payments {
		if py.Kind != payOut {
			continue
		}
		if py.CreditNo != no {
			before += py.AmountMinor
			continue
		}
		part := func(whole, of int64) int64 {
			if x.AmountMinor <= 0 {
				return 0
			}
			return (whole*of + x.AmountMinor/2) / x.AmountMinor
		}
		tax := part(x.TaxMinor, before+py.AmountMinor) - part(x.TaxMinor, before)
		var p pdfPage
		title := "Credit note " + strconv.FormatInt(no, 10)
		p.need(0)
		p.text(title, 18, true)
		p.gap(6)
		p.seller(x)
		p.gap(10)
		p.buyer(x)
		p.gap(10)
		at := py.CreatedAt
		if t, err := time.Parse(time.RFC3339, at); err == nil {
			at = pdfDay(t)
		}
		p.text("Issued: "+at, 10, false)
		p.text("For "+firstNonEmpty(x.Title, "invoice "+strconv.FormatInt(x.Number, 10))+" of "+pdfDay(x.Date), 10, false)
		p.text("Reference: "+x.ID, 10, false)
		if py.Note != "" {
			p.text("Reason: "+py.Note, 10, false)
		}
		p.gap(12)
		p.row("Description", "Amount", true)
		for _, l := range x.Lines {
			p.row(l.Description, "", false)
		}
		p.gap(6)
		if x.ReverseCharge {
			p.text("Reverse charge: the buyer accounts for the tax.", 9, false)
		} else if tax > 0 {
			p.row("Net", money(tax-py.AmountMinor, py.Currency), false)
			p.row(firstNonEmpty(x.TaxName, "Tax"), money(-tax, py.Currency), false)
		}
		p.row("Credited", money(-py.AmountMinor, py.Currency), true)
		p.gap(8)
		if py.Method == "credit" {
			p.text("Added to the credit of the account.", 10, false)
		} else {
			p.text("Paid back: "+strings.TrimSpace(py.Method+" "+py.Reference), 10, false)
		}
		return p.render(title), true
	}
	return nil, false
}

// InvoicePDF is an invoice as a PDF file: a numbered invoice once paid, a proforma before.
func InvoicePDF(x Invoice) []byte {
	var p pdfPage
	title := x.Title
	switch {
	case title != "":
	case x.Number > 0:
		title = "Invoice " + strconv.FormatInt(x.Number, 10)
	default:
		title = "Proforma invoice"
	}
	p.need(0)
	p.text(title, 18, true)
	p.gap(6)
	p.seller(x)
	if x.Header != "" {
		p.gap(6)
		p.text(x.Header, 9, false)
	}
	p.gap(10)
	p.buyer(x)
	p.gap(10)
	p.text("Issued: "+pdfDay(x.Created), 10, false)
	if x.Number > 0 && !x.Date.IsZero() {
		p.text("Paid: "+pdfDay(x.Date)+methodWords(x.Method), 10, false)
	} else if x.DueAt != nil {
		p.text("Due: "+pdfDay(*x.DueAt), 10, false)
	}
	p.text("Reference: "+x.ID, 10, false)
	p.gap(12)
	p.row("Description", "Amount", true)
	for _, l := range x.Lines {
		p.row(l.Description, money(l.AmountMinor, x.Currency), false)
	}
	p.gap(6)
	if x.DiscountMinor > 0 {
		p.row("Discount", money(-x.DiscountMinor, x.Currency), false)
	}
	switch {
	case x.ReverseCharge:
		p.row("Net", money(x.NetMinor, x.Currency), false)
		p.text("Reverse charge: the buyer accounts for the tax.", 9, false)
	case x.TaxMinor > 0:
		p.row("Net", money(x.NetMinor, x.Currency), false)
		first := x.TaxMinor - x.Tax2Minor
		p.row(fmt.Sprintf("%s %s%%", firstNonEmpty(x.TaxName, "Tax"), strconv.FormatFloat(float64(x.TaxBP)/100, 'f', -1, 64)), money(first, x.Currency), false)
		if x.Tax2Minor > 0 {
			p.row(fmt.Sprintf("%s %s%%", firstNonEmpty(x.Tax2Name, "Tax"), strconv.FormatFloat(float64(x.Tax2BP)/100, 'f', -1, 64)), money(x.Tax2Minor, x.Currency), false)
		}
	}
	p.row("Total", money(x.AmountMinor, x.Currency), true)
	if x.CreditMinor > 0 {
		p.row("Paid from credit", money(-x.CreditMinor, x.Currency), false)
	}
	if x.PartMinor > 0 {
		p.row("Paid in part", money(-x.PartMinor, x.Currency), false)
	}
	if x.Status == AwaitingPayment {
		p.row("To pay", money(x.DueMinor, x.Currency), true)
		if x.BankInstructions != "" {
			p.gap(8)
			p.text("Bank transfer", 10, true)
			p.text(x.BankInstructions, 10, false)
		}
	}
	if len(x.Payments) > 0 {
		p.gap(10)
		p.text("Payments", 10, true)
		for _, py := range x.Payments {
			amount := py.AmountMinor
			if py.Kind == payOut {
				amount = -amount
			}
			at := py.CreatedAt
			if t, err := time.Parse(time.RFC3339, at); err == nil {
				at = pdfDay(t)
			}
			p.row(strings.TrimSpace(at+" "+py.Kind+" "+py.Method+" "+py.Reference), money(amount, py.Currency), false)
		}
	}
	if x.Footer != "" {
		p.gap(12)
		p.text(x.Footer, 9, false)
	}
	return p.render(title)
}

func methodWords(m string) string {
	if m == "" {
		return ""
	}
	return " (" + m + ")"
}
