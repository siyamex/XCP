package billing

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// ---- more figures: by day and week, by customer, by payment method, retention, domains and tickets (ADR-0220) ----

// PeriodRow is a day's or a week's paid invoices in one currency, less what was refunded of them.
type PeriodRow struct {
	Period     string `json:"period"` // 2027-02-01; for a week, its Monday
	Currency   string `json:"currency"`
	Invoices   int    `json:"invoices"`
	TotalMinor int64  `json:"total_minor"`
}

// CustomerRow is what one customer paid in the time.
type CustomerRow struct {
	Customer   string `json:"customer"` // the username, or the email when there is none
	AccountID  string `json:"account_id,omitempty"`
	Currency   string `json:"currency"`
	Invoices   int    `json:"invoices"`
	TotalMinor int64  `json:"total_minor"`
}

// MethodRow is the money that came in and went back by one way of paying.
type MethodRow struct {
	Method        string `json:"method"`
	Currency      string `json:"currency"`
	Payments      int    `json:"payments"`
	AmountMinor   int64  `json:"amount_minor"`
	RefundedMinor int64  `json:"refunded_minor"`
}

// CohortRow is the customers who first paid in a month, and how many of them still have a renewing service.
type CohortRow struct {
	Month  string `json:"month"`
	New    int    `json:"new"`
	Active int    `json:"active"`
}

// DomainFigures are the domains sold in the time, and those running out soon.
type DomainFigures struct {
	Registered int `json:"registered"`
	Transfers  int `json:"transfers"`
	Renewed    int `json:"renewed"`
	Expiring30 int `json:"expiring_30_days"`
	Active     int `json:"active"`
}

// TicketFigures are the admins' support tickets in the time.
type TicketFigures struct {
	Opened     int            `json:"opened"`
	Closed     int            `json:"closed"`
	OpenNow    int            `json:"open_now"`
	ByPriority map[string]int `json:"by_priority"`
}

// Insights are the figures the monthly report does not show.
type Insights struct {
	From      time.Time     `json:"from"`
	To        time.Time     `json:"to"`
	Days      []PeriodRow   `json:"days"` // for a time of up to 93 days
	Weeks     []PeriodRow   `json:"weeks"`
	Customers []CustomerRow `json:"customers"` // the 50 who paid most
	Methods   []MethodRow   `json:"methods"`
	Cohorts   []CohortRow   `json:"cohorts"`
	Domains   DomainFigures `json:"domains"`
	Tickets   TicketFigures `json:"tickets"`
}

// Insights works out the figures of [from, to) for the admins' store.
func (s *Service) Insights(ctx context.Context, p *auth.Principal, from, to time.Time) (Insights, error) {
	out := Insights{From: from, To: to, Days: []PeriodRow{}, Weeks: []PeriodRow{}, Customers: []CustomerRow{}, Methods: []MethodRow{}, Cohorts: []CohortRow{}, Tickets: TicketFigures{ByPriority: map[string]int{}}}
	if err := admin(p); err != nil {
		return out, err
	}
	if err := reportRange(from, to); err != nil {
		return out, err
	}
	f, t := store.FormatTime(from), store.FormatTime(to)
	// Paid invoices less what was refunded of each, at the time they were paid.
	const net = `SELECT paid_at, currency, amount_minor - refunded_minor AS total, account_id, username, email ` + paidIn
	period := func(expr string) ([]PeriodRow, error) {
		rows, err := s.db.R.QueryContext(ctx, `SELECT `+expr+`, currency, COUNT(*), SUM(total) FROM (`+net+`) GROUP BY 1, 2 ORDER BY 1, 2`, f, t) //nolint:gosec // G202: expr is one of two fixed expressions below
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		res := []PeriodRow{}
		for rows.Next() {
			var r PeriodRow
			if err := rows.Scan(&r.Period, &r.Currency, &r.Invoices, &r.TotalMinor); err != nil {
				return nil, err
			}
			res = append(res, r)
		}
		return res, rows.Err()
	}
	var err error
	if to.Sub(from) <= 93*24*time.Hour {
		if out.Days, err = period(`substr(paid_at, 1, 10)`); err != nil {
			return out, err
		}
	}
	if out.Weeks, err = period(`date(substr(paid_at, 1, 10), 'weekday 0', '-6 days')`); err != nil {
		return out, err
	}
	// One customer is one account; an order without one is its email.
	rows, err := s.db.R.QueryContext(ctx, `SELECT COALESCE(MAX(NULLIF(username, '')), MAX(email)), account_id, currency, COUNT(*), SUM(total) FROM (`+net+`)
		WHERE account_id <> '' OR email <> '' GROUP BY CASE WHEN account_id <> '' THEN account_id ELSE lower(email) END, currency ORDER BY 5 DESC LIMIT 50`, f, t)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var r CustomerRow
		if err := rows.Scan(&r.Customer, &r.AccountID, &r.Currency, &r.Invoices, &r.TotalMinor); err != nil {
			rows.Close()
			return out, err
		}
		out.Customers = append(out.Customers, r)
	}
	rows.Close()
	rows, err = s.db.R.QueryContext(ctx, `SELECT method, currency, SUM(kind = 'payment'), SUM(CASE WHEN kind = 'payment' THEN amount_minor ELSE 0 END),
			SUM(CASE WHEN kind = 'refund' THEN amount_minor ELSE 0 END)
		FROM payments WHERE seller_id = '' AND created_at >= ? AND created_at < ? GROUP BY 1, 2 ORDER BY 4 DESC`, f, t)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var r MethodRow
		if err := rows.Scan(&r.Method, &r.Currency, &r.Payments, &r.AmountMinor, &r.RefundedMinor); err != nil {
			rows.Close()
			return out, err
		}
		out.Methods = append(out.Methods, r)
	}
	rows.Close()
	rows, err = s.db.R.QueryContext(ctx, `SELECT substr(o.paid_at, 1, 7), COUNT(*), SUM(COALESCE(su.state = 'active' AND su.cancelled = 0, 0))
		FROM orders o LEFT JOIN subscriptions su ON su.account_id = o.account_id
		WHERE o.kind = 'new' AND o.seller_id = '' AND o.invoice_no IS NOT NULL AND o.paid_at >= ? AND o.paid_at < ? GROUP BY 1 ORDER BY 1`, f, t)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var r CohortRow
		if err := rows.Scan(&r.Month, &r.New, &r.Active); err != nil {
			rows.Close()
			return out, err
		}
		out.Cohorts = append(out.Cohorts, r)
	}
	rows.Close()
	d := &out.Domains
	if err := s.db.R.QueryRowContext(ctx, `SELECT COALESCE(SUM(kind = 'domain' AND transfer = 0), 0), COALESCE(SUM(kind = 'domain' AND transfer = 1), 0), COALESCE(SUM(kind = 'domain_renewal'), 0) `+paidIn,
		f, t).Scan(&d.Registered, &d.Transfers, &d.Renewed); err != nil {
		return out, err
	}
	if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(expires_at < ?), 0) FROM domain_registrations WHERE status = 'active'`,
		store.FormatTime(s.now().AddDate(0, 0, 30))).Scan(&d.Active, &d.Expiring30); err != nil {
		return out, err
	}
	tk := &out.Tickets
	if err := s.db.R.QueryRowContext(ctx, `SELECT COALESCE(SUM(created_at >= ? AND created_at < ?), 0), COALESCE(SUM(closed_at >= ? AND closed_at < ?), 0), COALESCE(SUM(status <> 'closed'), 0)
		FROM tickets WHERE handler_id = ''`, f, t, f, t).Scan(&tk.Opened, &tk.Closed, &tk.OpenNow); err != nil {
		return out, err
	}
	rows, err = s.db.R.QueryContext(ctx, `SELECT priority, COUNT(*) FROM tickets WHERE handler_id = '' AND created_at >= ? AND created_at < ? GROUP BY 1`, f, t)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var pr string
		var n int
		if err := rows.Scan(&pr, &n); err != nil {
			return out, err
		}
		tk.ByPriority[pr] = n
	}
	return out, rows.Err()
}

// ReportPDF is the report and its figures as a PDF file, for the files of the business.
func ReportPDF(r Report, in Insights) []byte {
	var p pdfPage
	day := func(t time.Time) string { return t.UTC().Format("2 January 2006") }
	title := "Report " + day(r.From) + " to " + day(r.To.Add(-time.Second))
	p.need(0)
	p.text(title, 16, true)
	p.gap(8)
	section := func(name string) {
		p.gap(8)
		p.text(name, 12, true)
	}
	section("By month")
	for _, m := range r.Months {
		p.row(fmt.Sprintf("%s  %d invoices, tax %s, refunded %s", m.Month, m.Invoices, money(m.TaxMinor, m.Currency), money(m.RefundedMinor, m.Currency)), money(m.TotalMinor, m.Currency), false)
	}
	if len(in.Weeks) > 0 {
		section("By week (from Monday)")
		for _, w := range in.Weeks {
			p.row(fmt.Sprintf("%s  %d invoices", w.Period, w.Invoices), money(w.TotalMinor, w.Currency), false)
		}
	}
	section("By package")
	for _, k := range r.Packages {
		p.row(fmt.Sprintf("%s (%s)  %d invoices", k.Name, k.Kind, k.Invoices), money(k.TotalMinor, k.Currency), false)
	}
	section("Tax")
	for _, x := range r.Tax {
		name := fmt.Sprintf("%s %s %g%%", firstNonEmpty(x.Country, "?"), firstNonEmpty(x.TaxName, "no tax"), float64(x.TaxBP)/100)
		if x.ReverseCharge {
			name += " reverse charge"
		}
		p.row(fmt.Sprintf("%s  net %s", name, money(x.NetMinor, x.Currency)), money(x.TaxMinor, x.Currency), false)
	}
	section("By way of paying")
	for _, m := range in.Methods {
		p.row(fmt.Sprintf("%s  %d payments, refunded %s", m.Method, m.Payments, money(m.RefundedMinor, m.Currency)), money(m.AmountMinor, m.Currency), false)
	}
	section("Customers who paid most")
	for _, c := range in.Customers {
		p.row(fmt.Sprintf("%s  %d invoices", c.Customer, c.Invoices), money(c.TotalMinor, c.Currency), false)
	}
	section("New customers and how many still renew")
	for _, c := range in.Cohorts {
		p.row(c.Month, fmt.Sprintf("%d of %d", c.Active, c.New), false)
	}
	section("Now")
	var owed, mrr []string
	for _, m := range r.Outstanding {
		owed = append(owed, money(m.AmountMinor, m.Currency))
	}
	for _, m := range r.MRR {
		mrr = append(mrr, money(m.AmountMinor, m.Currency))
	}
	p.row(fmt.Sprintf("Owed (%d overdue)", r.Overdue), firstNonEmpty(strings.Join(owed, ", "), "0"), false)
	p.row("Renews each month", firstNonEmpty(strings.Join(mrr, ", "), "0"), false)
	p.row("Domains active / expiring in 30 days", fmt.Sprintf("%d / %d", in.Domains.Active, in.Domains.Expiring30), false)
	p.row("Domains registered / transferred / renewed", fmt.Sprintf("%d / %d / %d", in.Domains.Registered, in.Domains.Transfers, in.Domains.Renewed), false)
	p.row("Tickets opened / closed / open now", fmt.Sprintf("%d / %d / %d", in.Tickets.Opened, in.Tickets.Closed, in.Tickets.OpenNow), false)
	return p.render(title)
}
