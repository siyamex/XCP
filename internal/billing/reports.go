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

// ServiceRow counts one month's new services (first orders paid, not refunded) and cancellations (customers who stopped the renewing).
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
	RefundedMinor int64  `json:"refunded_minor"` // of these, later refunded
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

// paidIn is the invoices paid in [from, to) and not refunded before they count: every figure but RefundedMinor leaves refunds in, so the
// months add up to what was invoiced.
// The reports cover the admins' store only (an empty seller_id); a reseller's sales are their own business (ADR-0182).
const paidIn = `FROM orders WHERE seller_id = '' AND invoice_no IS NOT NULL AND paid_at >= ? AND paid_at < ?`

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
	rows, err := s.db.R.QueryContext(ctx, `SELECT substr(paid_at, 1, 7), currency, COUNT(*), SUM(amount_minor), SUM(COALESCE(net_minor, amount_minor - COALESCE(tax_minor, 0))),
		SUM(COALESCE(tax_minor, 0)), SUM(COALESCE(credit_minor, 0)), SUM(CASE WHEN refunded_at IS NULL THEN 0 ELSE amount_minor END) `+paidIn+`
		GROUP BY 1, 2 ORDER BY 1, 2`, f, t)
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
	rows, err = s.db.R.QueryContext(ctx, `SELECT package_name, kind, currency, COUNT(*), SUM(amount_minor) `+paidIn+` AND refunded_at IS NULL
		GROUP BY 1, 2, 3 ORDER BY 5 DESC`, f, t)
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
	rows, err = s.db.R.QueryContext(ctx, `SELECT `+country+`, COALESCE(tax_name, ''), COALESCE(tax_bp, 0), COALESCE(reverse_charge, 0), currency, COUNT(*),
		SUM(COALESCE(net_minor, amount_minor - COALESCE(tax_minor, 0))), SUM(COALESCE(tax_minor, 0)) `+paidIn+` AND refunded_at IS NULL
		GROUP BY 1, 2, 3, 4, 5 ORDER BY 1, 3 DESC`, f, t)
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
	if out.Outstanding, err = s.sums(ctx, `SELECT currency, SUM(amount_minor - COALESCE(credit_minor, 0)) FROM orders WHERE status = ? AND seller_id = '' GROUP BY 1 ORDER BY 1`, AwaitingPayment); err != nil {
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
		SELECT substr(paid_at, 1, 7) AS m, 1 AS n, 0 AS c FROM orders WHERE kind = 'new' AND seller_id = '' AND refunded_at IS NULL AND paid_at >= ? AND paid_at < ?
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

// InvoicesCSV writes the invoices paid in [from, to), one line each, for the accountant.
func (s *Service) InvoicesCSV(ctx context.Context, p *auth.Principal, from, to time.Time, w io.Writer) error {
	if err := admin(p); err != nil {
		return err
	}
	if err := reportRange(from, to); err != nil {
		return err
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT invoice_no, paid_at, kind, package_name, domain, email, buyer, `+country+`, currency, amount_minor,
		COALESCE(net_minor, amount_minor - COALESCE(tax_minor, 0)), COALESCE(tax_name, ''), COALESCE(tax_bp, 0), COALESCE(tax_minor, 0), COALESCE(reverse_charge, 0),
		COALESCE(credit_minor, 0), COALESCE(method, ''), COALESCE(refunded_at, '') `+paidIn+` ORDER BY invoice_no`, store.FormatTime(from), store.FormatTime(to))
	if err != nil {
		return err
	}
	defer rows.Close()
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"number", "paid", "kind", "item", "domain", "email", "buyer", "company", "country", "tax_id", "currency", "net", "tax_name", "tax_rate", "tax", "total", "reverse_charge", "credit_used", "method", "refunded"})
	for rows.Next() {
		var no int64
		var paid, kind, pkg, domain, email, buyer, ctry, cur, taxName, method, refunded string
		var total, net, tax, credit int64
		var bp int
		var rc bool
		if err := rows.Scan(&no, &paid, &kind, &pkg, &domain, &email, &buyer, &ctry, &cur, &total, &net, &taxName, &bp, &tax, &rc, &credit, &method, &refunded); err != nil {
			return err
		}
		b := buyerOf(buyer)
		if err := cw.Write([]string{
			strconv.FormatInt(no, 10), paid, kind, csvSafe(pkg), csvSafe(domain), csvSafe(email), csvSafe(b.Name), csvSafe(b.Company), ctry, csvSafe(b.TaxID),
			cur, decimal(net), taxName, fmt.Sprintf("%d.%02d", bp/100, bp%100), decimal(tax), decimal(total), strconv.FormatBool(rc), decimal(credit), method, refunded,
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
