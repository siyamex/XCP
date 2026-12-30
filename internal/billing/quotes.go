package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
)

// Quote is a price offered to a customer; accepted before it runs out, it becomes an invoice (ADR-0235).
type Quote struct {
	ID         string     `json:"id"`
	AccountID  string     `json:"account_id"`
	Username   string     `json:"username"`
	Title      string     `json:"title"`
	Lines      []Line     `json:"lines"`
	Currency   string     `json:"currency"`
	TotalMinor int64      `json:"total_minor"`
	Note       string     `json:"note"`
	ValidUntil time.Time  `json:"valid_until"`
	Status     string     `json:"status"` // sent, accepted, declined, withdrawn, expired
	InvoiceID  string     `json:"invoice_id"`
	CreatedAt  time.Time  `json:"created_at"`
	DecidedAt  *time.Time `json:"decided_at,omitempty"`
}

// QuoteOfferInput is staff writing a quote.
type QuoteOfferInput struct {
	AccountID string `json:"account_id"`
	Title     string `json:"title"`
	Currency  string `json:"currency"`
	Lines     []Line `json:"lines"`
	Note      string `json:"note"`
	ValidDays int    `json:"valid_days"` // 1 to 90
}

const quoteCols = `q.id, q.account_id, COALESCE(a.username, ''), q.title, q.lines, q.currency, q.total_minor, q.note, q.valid_until, q.status, q.invoice_id, q.created_at, q.decided_at`

func (s *Service) quotes(ctx context.Context, where string, args ...any) ([]Quote, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT `+quoteCols+` FROM quotes q LEFT JOIN accounts a ON a.id = q.account_id WHERE `+where+` ORDER BY q.created_at DESC, q.id DESC LIMIT 500`, args...) //nolint:gosec // G202: where is one of this file's constants
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Quote{}
	for rows.Next() {
		var q Quote
		var lines, until, at string
		var decided sql.NullString
		if err := rows.Scan(&q.ID, &q.AccountID, &q.Username, &q.Title, &lines, &q.Currency, &q.TotalMinor, &q.Note, &until, &q.Status, &q.InvoiceID, &at, &decided); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(lines), &q.Lines)
		q.ValidUntil, _ = store.ParseTime(until)
		q.CreatedAt, _ = store.ParseTime(at)
		q.DecidedAt, _ = store.NullTime(decided)
		if q.Status == "sent" && !s.now().Before(q.ValidUntil) {
			q.Status = "expired"
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// Quotes lists the quotes of the admins' store, newest first.
func (s *Service) Quotes(ctx context.Context, p *auth.Principal) ([]Quote, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	return s.quotes(ctx, `1 = 1`)
}

// OfferQuote sends a customer a quote and emails them.
func (s *Service) OfferQuote(ctx context.Context, c auth.Client, p *auth.Principal, in QuoteOfferInput) (Quote, error) {
	if err := admin(p); err != nil {
		return Quote{}, err
	}
	cur := strings.ToLower(strings.TrimSpace(in.Currency))
	in.Title, in.Note = strings.TrimSpace(in.Title), strings.TrimSpace(in.Note)
	switch {
	case !validCurrency(cur):
		return Quote{}, bad("currency", "a three-letter code with cents, such as usd or eur")
	case in.Title == "" || !plainText(in.Title, 120):
		return Quote{}, bad("title", "a title of up to 120 characters")
	case !plainText(in.Note, 2000):
		return Quote{}, bad("note", "up to 2000 characters of plain text")
	case in.ValidDays < 1 || in.ValidDays > 90:
		return Quote{}, bad("valid_days", "valid for 1 to 90 days")
	}
	lines, total, err := cleanLines(in.Lines)
	if err != nil {
		return Quote{}, err
	}
	a, err := s.accts.Get(ctx, p, in.AccountID)
	if err != nil {
		return Quote{}, err
	}
	if sellerOf(s.byAccount(ctx, a.ID)) != "" {
		return Quote{}, apperr.NewConflict("not_in_this_store", "this account is a reseller's customer: the reseller bills it")
	}
	now := s.now()
	q := Quote{
		ID: ids.New(), AccountID: a.ID, Username: a.Username, Title: in.Title, Lines: lines, Currency: cur, TotalMinor: total, Note: in.Note,
		ValidUntil: now.AddDate(0, 0, in.ValidDays), Status: "sent", CreatedAt: now,
	}
	lj, _ := json.Marshal(lines)
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO quotes (id, account_id, title, lines, currency, total_minor, note, valid_until, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			q.ID, q.AccountID, q.Title, string(lj), cur, total, q.Note, store.FormatTime(q.ValidUntil), store.FormatTime(now)); err != nil {
			return err
		}
		e := event(c, p, "store.quote", q.ID, map[string]any{"account_id": a.ID, "total_minor": total, "currency": cur})
		e.TargetType = "quote"
		return s.audit.RecordTx(ctx, tx, e)
	})
	if err != nil {
		return Quote{}, err
	}
	link := ""
	if _, _, site, err := s.secrets(withSeller(ctx, "")); err == nil && site != "" {
		link = strings.TrimRight(site, "/") + "/my-plan#quotes"
	}
	until := q.ValidUntil.Format("2 January 2006")
	s.notify(ctx, a.Email, "quote_new", kv("title", q.Title, "amount", money(total, cur), "until", until, "quote_url", link), "A quote: "+q.Title,
		"We have sent you a quote for "+q.Title+": "+money(total, cur)+" before tax, valid until "+until+".\n\nRead it and accept or decline it at "+link+"\n")
	return q, nil
}

// WithdrawQuote takes back a quote not yet decided.
func (s *Service) WithdrawQuote(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if err := admin(p); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := execOne(ctx, tx, `UPDATE quotes SET status = 'withdrawn', decided_at = ? WHERE id = ? AND status = 'sent'`, store.FormatTime(s.now()), id); err != nil {
			return err
		}
		e := event(c, p, "store.quote_withdraw", id, nil)
		e.TargetType = "quote"
		return s.audit.RecordTx(ctx, tx, e)
	})
}

// MyQuotes lists the customer's quotes.
func (s *Service) MyQuotes(ctx context.Context, p *auth.Principal) ([]Quote, error) {
	if err := customerOnly(p); err != nil {
		return nil, err
	}
	return s.quotes(ctx, `q.account_id = ? AND q.status != 'withdrawn'`, p.Login.AccountID)
}

// DecideQuote accepts (raising its invoice, due in 7 days) or declines one of the customer's open quotes.
func (s *Service) DecideQuote(ctx context.Context, c auth.Client, p *auth.Principal, id string, accept bool) (Quote, error) {
	if err := customerOnly(p); err != nil {
		return Quote{}, err
	}
	l, err := s.quotes(ctx, `q.id = ? AND q.account_id = ? AND q.status != 'withdrawn'`, id, p.Login.AccountID)
	if err != nil {
		return Quote{}, err
	}
	if len(l) == 0 {
		return Quote{}, store.ErrNotFound
	}
	q := l[0]
	if q.Status != "sent" {
		return Quote{}, apperr.NewConflict("quote_closed", "this quote is "+q.Status)
	}
	status := map[bool]string{true: "accepted", false: "declined"}[accept]
	// Claim it first, so a double click raises one invoice.
	if err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		return execOne(ctx, tx, `UPDATE quotes SET status = ?, decided_at = ? WHERE id = ? AND status = 'sent'`, status, store.FormatTime(s.now()), id)
	}); errors.Is(err, store.ErrNotFound) {
		return Quote{}, apperr.NewConflict("quote_closed", "this quote was decided already")
	} else if err != nil {
		return Quote{}, err
	}
	if accept {
		a, err := s.accts.Get(ctx, system, q.AccountID) // the customer may not look up accounts; the quote is theirs
		if err != nil {
			return Quote{}, err
		}
		inv, err := s.manualInvoice(ctx, c, p, a.ID, a.Email, a.Username, q.Currency, q.Lines, q.TotalMinor, 7, "store.quote_accept", nil)
		if err != nil {
			_, _ = s.db.W.ExecContext(ctx, `UPDATE quotes SET status = 'sent', decided_at = NULL WHERE id = ?`, id) // let them try again
			return Quote{}, err
		}
		if _, err := s.db.W.ExecContext(ctx, `UPDATE quotes SET invoice_id = ? WHERE id = ?`, inv, id); err != nil {
			return Quote{}, err
		}
	} else if err := s.audit.Record(ctx, event(c, p, "store.quote_decline", id, nil)); err != nil {
		return Quote{}, err
	}
	l, err = s.quotes(ctx, `q.id = ?`, id)
	if err != nil || len(l) == 0 {
		return Quote{}, err
	}
	return l[0], nil
}
