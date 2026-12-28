package billing

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// Report is the store's figures over a time (ADR-0173): by month, by package, the tax for the tax return, what is still owed, and what
// renews each month.
type Report struct {
	From        time.Time    `json:"from"`
	To          time.Time    `json:"to"`
	Months      []MonthRow   `json:"months"`
	Packages    []PackageRow `json:"packages"`
	Tax         []TaxRow     `json:"tax"`
	Outstanding []Money      `json:"outstanding"` // open invoices, less the credit already on them
	Overdue     int          `json:"overdue"`     // open invoices past their due date
	MRR         []Money      `json:"mrr"`         // active subscriptions and add-ons, as a monthly amount
	Services    []ServiceRow `json:"services"`    // new and cancelled services by month
}

// ServiceRow counts one month's new services (first orders paid, refunded later or not, so past months stay as they were) and
// cancellations (customers who stopped the renewing).
type ServiceRow struct {
	Month     string `json:"month"`
	New       int    `json:"new"`
	Cancelled int    `json:"cancelled"`
}

// MonthRow is one month's paid invoices in one currency.
type MonthRow struct {
	Month         string `json:"month"` // 2026-12
	Currency      string `json:"currency"`
	Invoices      int    `json:"invoices"`
	TotalMinor    int64  `json:"total_minor"` // what was invoiced, tax included
	NetMinor      int64  `json:"net_minor"`
	TaxMinor      int64  `json:"tax_minor"`
	CreditMinor   int64  `json:"credit_minor"`   // paid from credit, not new money
	RefundedMinor int64  `json:"refunded_minor"` // refunded in this month, of invoices paid in it or earlier; already taken off the totals
}

// PackageRow is what a package (or add-on, or manual invoice) brought in.
type PackageRow struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Currency   string `json:"currency"`
	Invoices   int    `json:"invoices"`
	TotalMinor int64  `json:"total_minor"`
}

// TaxRow is the tax by buyer country and rate: the lines of a VAT return (EU OSS included).
type TaxRow struct {
	Country       string `json:"country"`
	TaxName       string `json:"tax_name"`
	TaxBP         int    `json:"tax_bp"`
	ReverseCharge bool   `json:"reverse_charge"`
	Currency      string `json:"currency"`
	Invoices      int    `json:"invoices"`
	NetMinor      int64  `json:"net_minor"`
	TaxMinor      int64  `json:"tax_minor"`
}

// paidIn is the invoices paid in [from, to).
// The reports cover the admins' store only (an empty seller_id); a reseller's sales are their own business (ADR-0182).
const paidIn = `FROM orders WHERE seller_id = '' AND invoice_no IS NOT NULL AND paid_at >= ? AND paid_at < ?`

// entries are the report's money movements in [from, to): each invoice paid, at its payment, and each refund (a payments row, whole or
// part, to the card or to credit), taken off at the refund's time with the tax in proportion (B3, ADR-0203). A month once over never changes, so a report exported in April matches one exported in June.
// Takes from, to, from, to.
const entries = `WITH e AS (
	SELECT paid_at AS at, 1 AS n, amount_minor AS total, COALESCE(net_minor, amount_minor - COALESCE(tax_minor, 0)) AS net, COALESCE(tax_minor, 0) AS tax,
		COALESCE(credit_minor, 0) AS credit, 0 AS refunded, package_name, kind, currency, buyer, tax_name, tax_bp, reverse_charge, tax2_name, tax2_bp, tax2_minor AS tax2
		FROM orders WHERE seller_id = '' AND invoice_no IS NOT NULL AND paid_at >= ? AND paid_at < ?
	UNION ALL
	SELECT r.created_at, 0, -r.amount_minor, -(r.amount_minor - ` + refundTax + `), -` + refundTax + `,
		0, r.amount_minor, o.package_name, o.kind, o.currency, o.buyer, o.tax_name, o.tax_bp, o.reverse_charge, o.tax2_name, o.tax2_bp, -` + refundTax2 + `
		FROM payments r JOIN orders o ON o.id = r.order_id
		WHERE r.seller_id = '' AND r.kind = 'refund' AND o.invoice_no IS NOT NULL AND r.created_at >= ? AND r.created_at < ?)
`

// refundTax is the tax in a refund row r of order o: the invoice's tax in proportion to the part refunded, rounded down.
const refundTax = `(COALESCE(o.tax_minor, 0) * r.amount_minor / NULLIF(o.amount_minor, 0))`

// refundTax2 is the second tax's part of it (ADR-0212).
const refundTax2 = `(o.tax2_minor * r.amount_minor / NULLIF(o.amount_minor, 0))`

const country = `CASE WHEN json_valid(buyer) THEN upper(COALESCE(json_extract(buyer, '$.country'), '')) ELSE '' END`

// reportRange checks a report's time: up to five years, to no earlier than from.
func reportRange(from, to time.Time) error {
	if !to.After(from) || to.Sub(from) > 5*366*24*time.Hour {
		return bad("to", "a time up to five years, ending after it starts")
	}
	return nil
}

// Report returns the store's figures for invoices paid in [from, to).
func (s *Service) Report(ctx context.Context, p *auth.Principal, from, to time.Time) (Report, error) {
	out := Report{From: from, To: to, Months: []MonthRow{}, Packages: []PackageRow{}, Tax: []TaxRow{}, Outstanding: []Money{}, MRR: []Money{}, Services: []ServiceRow{}}
	if err := admin(p); err != nil {
		return out, err
	}
	if err := reportRange(from, to); err != nil {
		return out, err
	}
	f, t := store.FormatTime(from), store.FormatTime(to)
	rows, err := s.db.R.QueryContext(ctx, entries+`SELECT substr(at, 1, 7), currency, SUM(n), SUM(total), SUM(net), SUM(tax), SUM(credit), SUM(refunded) FROM e
		GROUP BY 1, 2 ORDER BY 1, 2`, f, t, f, t)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var m MonthRow
		if err := rows.Scan(&m.Month, &m.Currency, &m.Invoices, &m.TotalMinor, &m.NetMinor, &m.TaxMinor, &m.CreditMinor, &m.RefundedMinor); err != nil {
			rows.Close()
			return out, err
		}
		out.Months = append(out.Months, m)
	}
	rows.Close()
	rows, err = s.db.R.QueryContext(ctx, entries+`SELECT package_name, kind, currency, SUM(n), SUM(total) FROM e
		GROUP BY 1, 2, 3 ORDER BY 5 DESC`, f, t, f, t)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var r PackageRow
		if err := rows.Scan(&r.Name, &r.Kind, &r.Currency, &r.Invoices, &r.TotalMinor); err != nil {
			rows.Close()
			return out, err
		}
		out.Packages = append(out.Packages, r)
	}
	rows.Close()
	// A second tax is a line of its own, on the same net (ADR-0212).
	rows, err = s.db.R.QueryContext(ctx, entries+`, x AS (
		SELECT buyer, COALESCE(tax_name, '') AS name, COALESCE(tax_bp, 0) AS bp, COALESCE(reverse_charge, 0) AS rc, currency, n, net, tax - tax2 AS tax FROM e
		UNION ALL SELECT buyer, tax2_name, tax2_bp, 0, currency, n, net, tax2 FROM e WHERE tax2_name <> '')
		SELECT `+country+`, name, bp, rc, currency, SUM(n), SUM(net), SUM(tax) FROM x
		GROUP BY 1, 2, 3, 4, 5 ORDER BY 1, 3 DESC`, f, t, f, t)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var r TaxRow
		if err := rows.Scan(&r.Country, &r.TaxName, &r.TaxBP, &r.ReverseCharge, &r.Currency, &r.Invoices, &r.NetMinor, &r.TaxMinor); err != nil {
			rows.Close()
			return out, err
		}
		out.Tax = append(out.Tax, r)
	}
	rows.Close()
	if out.Outstanding, err = s.sums(ctx, `SELECT currency, SUM(amount_minor - COALESCE(credit_minor, 0) - part_minor) FROM orders WHERE status = ? AND seller_id = '' GROUP BY 1 ORDER BY 1`, AwaitingPayment); err != nil {
		return out, err
	}
	if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders WHERE status = ? AND seller_id = '' AND due_at IS NOT NULL AND due_at < ?`, AwaitingPayment, store.FormatTime(s.now())).Scan(&out.Overdue); err != nil {
		return out, err
	}
	if out.MRR, err = s.mrr(ctx); err != nil {
		return out, err
	}
	out.Services, err = s.serviceCounts(ctx, f, t)
	return out, err
}

func (s *Service) serviceCounts(ctx context.Context, f, t string) ([]ServiceRow, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT m, SUM(n), SUM(c) FROM (
		SELECT substr(paid_at, 1, 7) AS m, 1 AS n, 0 AS c FROM orders WHERE kind = 'new' AND seller_id = '' AND invoice_no IS NOT NULL AND paid_at >= ? AND paid_at < ?
		UNION ALL SELECT substr(c.at, 1, 7), 0, 1 FROM subscription_cancellations c LEFT JOIN subscriptions s ON s.account_id = c.account_id
		WHERE COALESCE(s.seller_id, '') = '' AND c.at >= ? AND c.at < ?)
		GROUP BY m ORDER BY m`, f, t, f, t)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ServiceRow{}
	for rows.Next() {
		var r ServiceRow
		if err := rows.Scan(&r.Month, &r.New, &r.Cancelled); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Service) sums(ctx context.Context, q string, args ...any) ([]Money, error) {
	rows, err := s.db.R.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Money{}
	for rows.Next() {
		var m Money
		if err := rows.Scan(&m.Currency, &m.AmountMinor); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// mrr is what active subscriptions and add-ons bring in a month: each price divided by its months.
func (s *Service) mrr(ctx context.Context) ([]Money, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT currency, cycle, amount_minor FROM subscriptions WHERE state = 'active' AND cancelled = 0 AND seller_id = ''
		UNION ALL SELECT currency, cycle, amount_minor FROM account_addons WHERE state = 'active' AND cancelled = 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	by := map[string]float64{}
	for rows.Next() {
		var cur, cycle string
		var amount int64
		if err := rows.Scan(&cur, &cycle, &amount); err != nil {
			return nil, err
		}
		if m := cycleMonths[cycle]; m > 0 {
			by[cur] += float64(amount) / float64(m)
		}
	}
	out := []Money{}
	for cur, v := range by {
		out = append(out, Money{Currency: cur, AmountMinor: int64(v + 0.5)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Currency < out[j].Currency })
	return out, rows.Err()
}

// InvoicesCSV writes the invoices paid in [from, to), one line each, and the refunds made in it, for the accountant.
func (s *Service) InvoicesCSV(ctx context.Context, p *auth.Principal, from, to time.Time, w io.Writer) error {
	if err := admin(p); err != nil {
		return err
	}
	if err := reportRange(from, to); err != nil {
		return err
	}
	// A refund is a line of its own, at its time, with the amounts taken off (kind "refund", refunded: when the invoice was paid), so the
	// lines of a closed month never change (B3).
	f, t := store.FormatTime(from), store.FormatTime(to)
	rows, err := s.db.R.QueryContext(ctx, `SELECT invoice_no, paid_at, kind, package_name, domain, email, buyer, `+country+`, currency, amount_minor,
		COALESCE(net_minor, amount_minor - COALESCE(tax_minor, 0)), COALESCE(tax_name, ''), COALESCE(tax_bp, 0), COALESCE(tax_minor, 0), COALESCE(reverse_charge, 0),
		COALESCE(credit_minor, 0), COALESCE(method, ''), '', tax2_name, tax2_bp, tax2_minor `+paidIn+`
		UNION ALL SELECT o.invoice_no, r.created_at, 'refund', o.package_name, o.domain, o.email, o.buyer, `+country+`, o.currency, -r.amount_minor,
		-(r.amount_minor - `+refundTax+`), COALESCE(o.tax_name, ''), COALESCE(o.tax_bp, 0), -`+refundTax+`, COALESCE(o.reverse_charge, 0),
		0, r.method, o.paid_at, o.tax2_name, o.tax2_bp, -`+refundTax2+` FROM payments r JOIN orders o ON o.id = r.order_id
		WHERE r.seller_id = '' AND r.kind = 'refund' AND o.invoice_no IS NOT NULL AND r.created_at >= ? AND r.created_at < ?
		ORDER BY 2, 1`, f, t, f, t)
	if err != nil {
		return err
	}
	defer rows.Close()
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"number", "paid", "kind", "item", "domain", "email", "buyer", "company", "country", "tax_id", "currency", "net", "tax_name", "tax_rate", "tax", "total", "reverse_charge", "credit_used", "method", "refunded", "tax2_name", "tax2_rate", "tax2"})
	for rows.Next() {
		var no int64
		var paid, kind, pkg, domain, email, buyer, ctry, cur, taxName, method, refunded string
		var total, net, tax, credit, tax2 int64
		var bp, bp2 int
		var tax2Name string
		var rc bool
		if err := rows.Scan(&no, &paid, &kind, &pkg, &domain, &email, &buyer, &ctry, &cur, &total, &net, &taxName, &bp, &tax, &rc, &credit, &method, &refunded, &tax2Name, &bp2, &tax2); err != nil {
			return err
		}
		b := buyerOf(buyer)
		if err := cw.Write([]string{
			strconv.FormatInt(no, 10), paid, kind, csvSafe(pkg), csvSafe(domain), csvSafe(email), csvSafe(b.Name), csvSafe(b.Company), ctry, csvSafe(b.TaxID),
			cur, decimal(net), taxName, fmt.Sprintf("%d.%02d", bp/100, bp%100), decimal(tax), decimal(total), strconv.FormatBool(rc), decimal(credit), method, refunded,
			tax2Name, fmt.Sprintf("%d.%02d", bp2/100, bp2%100), decimal(tax2),
		}); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	cw.Flush()
	return cw.Error()
}

func buyerOf(raw string) Profile {
	var b Profile
	_ = json.Unmarshal([]byte(raw), &b) // empty for orders from before ADR-0170
	return b
}

// decimal is an amount in minor units as 12.34, as the rest of the store shows it.
func decimal(minor int64) string {
	sign := ""
	if minor < 0 {
		sign, minor = "-", -minor
	}
	return fmt.Sprintf("%s%d.%02d", sign, minor/100, minor%100)
}

// csvSafe keeps a spreadsheet from running a customer's text as a formula.
func csvSafe(v string) string {
	if v != "" && (v[0] == '=' || v[0] == '+' || v[0] == '-' || v[0] == '@' || v[0] == '\t' || v[0] == '\r') {
		return "'" + v
	}
	return v
}
