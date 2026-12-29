package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

// The store's emails (ADR-0214): each has a kind, which a store may give its own text with {{variables}}, and some kinds a
// customer may switch off. Every email is kept in billing_emails, which the store's staff can read and send again.

// MailKind describes one kind of email.
type MailKind struct {
	Kind     string   `json:"kind"`
	Vars     []string `json:"vars"`     // besides subject, body, store_url and email
	Optional bool     `json:"optional"` // the customer may switch it off
}

// MailKinds are every kind of the store's email.
var MailKinds = []MailKind{
	{"hosting_ready", []string{"package", "domain", "username"}, false},
	{"invoice_new", []string{"amount", "due", "pay_url"}, false},
	{"renewal_invoice", []string{"package", "username", "amount", "due", "pay_url"}, false},
	{"addon_invoice", []string{"addon", "amount", "due", "pay_url"}, false},
	{"domain_invoice", []string{"domain", "until", "amount", "pay_url"}, false},
	{"invoice_reminder", []string{"amount", "due", "pay_url", "stage"}, true},
	{"renews_soon", []string{"package", "username", "until"}, true},
	{"renewal_received", []string{"until"}, true},
	{"payment_failed", []string{"amount", "pay_url", "reason"}, false},
	{"hosting_suspended", nil, false},
	{"hosting_ended", nil, false},
	{"hosting_removed", []string{"username"}, false},
	{"domain_paid", []string{"domain"}, true},
	{"domain_renewal_paid", []string{"domain"}, true},
	{"domain_registered", []string{"domain", "until"}, false},
	{"domain_renewed", []string{"domain", "until"}, true},
	{"domain_transfer_paid", []string{"domain"}, true},
	{"domain_transfer_started", []string{"domain"}, false},
	{"domain_transferred", []string{"domain", "until"}, false},
	{"quote_new", []string{"title", "amount", "until", "quote_url"}, false}, // ADR-0235
}

func mailKind(k string) (MailKind, bool) {
	i := slices.IndexFunc(MailKinds, func(m MailKind) bool { return m.Kind == k })
	if i < 0 {
		return MailKind{}, false
	}
	return MailKinds[i], true
}

// Template replaces a kind's subject and body. Either may use {{subject}} and {{body}} for the built-in text.
type Template struct {
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

func kv(pairs ...string) map[string]string {
	m := make(map[string]string, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		m[pairs[i]] = pairs[i+1]
	}
	return m
}

func render(tpl string, vars map[string]string) string {
	if !strings.Contains(tpl, "{{") {
		return tpl
	}
	r := make([]string, 0, len(vars)*2)
	for k, v := range vars {
		r = append(r, "{{"+k+"}}", v)
	}
	return strings.NewReplacer(r...).Replace(tpl)
}

func cleanTemplates(in map[string]Template) (map[string]Template, error) {
	out := map[string]Template{}
	for k, t := range in {
		if _, ok := mailKind(k); !ok {
			return nil, bad("templates", "no email kind "+k)
		}
		t.Subject = strings.TrimSpace(t.Subject)
		t.Body = strings.TrimSpace(strings.ReplaceAll(t.Body, "\r\n", "\n"))
		if t.Subject == "" && t.Body == "" {
			continue // back to the built-in text
		}
		if utf8.RuneCountInString(t.Subject) > 200 || strings.ContainsAny(t.Subject, "\r\n") {
			return nil, bad("templates", k+": a subject of at most 200 characters on one line")
		}
		if utf8.RuneCountInString(t.Body) > 8000 {
			return nil, bad("templates", k+": at most 8000 characters")
		}
		out[k] = t
	}
	return out, nil
}

// mailOff reports whether the customer at this address switched this kind off.
func (s *Service) mailOff(ctx context.Context, to, kind string) bool {
	if mk, ok := mailKind(kind); !ok || !mk.Optional {
		return false
	}
	var raw string
	if err := s.db.R.QueryRowContext(ctx, `SELECT off FROM billing_mail_prefs WHERE email = ?`, strings.ToLower(to)).Scan(&raw); err != nil {
		return false
	}
	var off []string
	_ = json.Unmarshal([]byte(raw), &off)
	return slices.Contains(off, kind)
}

// notify queues one email and never fails the caller: a mail problem must not undo a payment or a suspension. The email is kept in
// billing_emails, and a job sends it, with retries, so a mail server that is down for a while loses nothing (B8, ADR-0204). The
// store's own text for the kind replaces the built-in one; a kind the customer switched off is not sent (ADR-0214).
func (s *Service) notify(ctx context.Context, to, kind string, vars map[string]string, subject, body string) {
	if s.mail == nil || to == "" || s.mailOff(ctx, to, kind) {
		return
	}
	if st, err := s.stored(ctx); err == nil {
		if t, ok := st.Templates[kind]; ok {
			all := map[string]string{"subject": subject, "body": strings.TrimRight(body, "\n"), "store_url": s.storeURL(ctx), "email": to}
			for k, v := range vars {
				all[k] = v
			}
			if t.Subject != "" {
				subject = strings.Join(strings.Fields(render(t.Subject, all)), " ")
			}
			if t.Body != "" {
				body = render(t.Body, all) + "\n"
			}
		}
	}
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		for _, addr := range append([]string{to}, s.copiesFor(ctx, to)...) { // the customer's billing contacts get a copy (ADR-0217)
			id := ids.New()
			if _, err := tx.ExecContext(ctx, `INSERT INTO billing_emails (id, seller_id, to_addr, subject, body, created_at, kind, order_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				id, sellerOf(ctx), addr, subject, body, store.FormatTime(s.now()), kind, vars["invoice_id"]); err != nil {
				return err
			}
			if err := s.queueMail(ctx, tx, id, addr); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.log.Warn("store: email not queued", "subject", subject, "error", err)
	}
}

func (s *Service) queueMail(ctx context.Context, tx *sql.Tx, id, to string) error {
	_, err := s.jobs.EnqueueTx(ctx, tx, JobMail, map[string]string{"id": id}, jobs.EnqueueOptions{MaxAttempts: 8, CreatedBy: "system", LockKey: "billing-mail:" + strings.ToLower(to)}) // in order, per customer
	return err
}

// SentMail is one email of the store's log.
type SentMail struct {
	ID        string  `json:"id"`
	To        string  `json:"to"`
	Kind      string  `json:"kind"`
	Subject   string  `json:"subject"`
	Body      string  `json:"body"`
	Status    string  `json:"status"` // queued, sent, failed
	Attempts  int     `json:"attempts"`
	Error     string  `json:"error"`
	CreatedAt string  `json:"created_at"`
	SentAt    *string `json:"sent_at,omitempty"`
}

// Emails lists the store's newest emails, to one address when to is given.
func (s *Service) Emails(ctx context.Context, p *auth.Principal, to, status string) ([]SentMail, error) {
	ctx, err := scope(ctx, p)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT id, to_addr, kind, subject, body, status, attempts, error, created_at, sent_at FROM billing_emails
		WHERE seller_id = ? AND (? = '' OR lower(to_addr) = lower(?)) AND (? = '' OR status = ?) ORDER BY created_at DESC, rowid DESC LIMIT 300`,
		sellerOf(ctx), to, to, status, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SentMail{}
	for rows.Next() {
		var m SentMail
		if err := rows.Scan(&m.ID, &m.To, &m.Kind, &m.Subject, &m.Body, &m.Status, &m.Attempts, &m.Error, &m.CreatedAt, &m.SentAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ResendEmail sends an email of the store's log again, as a new email.
func (s *Service) ResendEmail(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	ctx, err := scope(ctx, p)
	if err != nil {
		return err
	}
	var to, subject, body, kind string
	err = s.db.R.QueryRowContext(ctx, `SELECT to_addr, subject, body, kind FROM billing_emails WHERE id = ? AND seller_id = ?`, id, sellerOf(ctx)).Scan(&to, &subject, &body, &kind)
	if errors.Is(err, sql.ErrNoRows) {
		return store.ErrNotFound
	}
	if err != nil {
		return err
	}
	if s.mail == nil {
		return apperr.NewConflict("mail_off", "this server sends no mail")
	}
	nid := ids.New()
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO billing_emails (id, seller_id, to_addr, subject, body, created_at, kind) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			nid, sellerOf(ctx), to, subject, body, store.FormatTime(s.now()), kind); err != nil {
			return err
		}
		if err := s.queueMail(ctx, tx, nid, to); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.email_resend", id, map[string]any{"to": to}))
	})
}

// MailPrefs are the kinds of the store's email a customer may switch off, and the ones it did.
type MailPrefs struct {
	Email    string   `json:"email"`
	Optional []string `json:"optional"`
	Off      []string `json:"off"`
}

func optionalKinds() []string {
	var out []string
	for _, k := range MailKinds {
		if k.Optional {
			out = append(out, k.Kind)
		}
	}
	return out
}

// billingEmail is the address the store writes to about the customer's account.
func (s *Service) billingEmail(ctx context.Context, p *auth.Principal) (string, error) {
	if p == nil || p.Login.Role != store.RoleUser || p.Login.AccountID == "" {
		return "", apperr.ErrForbidden
	}
	var e string
	err := s.db.R.QueryRowContext(ctx, `SELECT email FROM subscriptions WHERE account_id = ?`, p.Login.AccountID).Scan(&e)
	if errors.Is(err, sql.ErrNoRows) {
		err = s.db.R.QueryRowContext(ctx, `SELECT email FROM orders WHERE account_id = ? ORDER BY created_at DESC LIMIT 1`, p.Login.AccountID).Scan(&e)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", apperr.NewConflict("no_billing", "this account has no billing email")
	}
	return strings.ToLower(e), err
}

// MyMailPrefs returns the customer's choices.
func (s *Service) MyMailPrefs(ctx context.Context, p *auth.Principal) (MailPrefs, error) {
	e, err := s.billingEmail(ctx, p)
	if err != nil {
		return MailPrefs{}, err
	}
	out := MailPrefs{Email: e, Optional: optionalKinds(), Off: []string{}}
	var raw string
	if err := s.db.R.QueryRowContext(ctx, `SELECT off FROM billing_mail_prefs WHERE email = ?`, e).Scan(&raw); err == nil {
		_ = json.Unmarshal([]byte(raw), &out.Off)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	return out, nil
}

// SetMyMailPrefs saves which optional kinds the customer switched off.
func (s *Service) SetMyMailPrefs(ctx context.Context, c auth.Client, p *auth.Principal, off []string) (MailPrefs, error) {
	e, err := s.billingEmail(ctx, p)
	if err != nil {
		return MailPrefs{}, err
	}
	opt := optionalKinds()
	clean := []string{}
	for _, k := range off {
		if !slices.Contains(opt, k) {
			return MailPrefs{}, bad("off", k+" cannot be switched off")
		}
		if !slices.Contains(clean, k) {
			clean = append(clean, k)
		}
	}
	b, _ := json.Marshal(clean)
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO billing_mail_prefs (email, off, updated_at) VALUES (?, ?, ?)
			ON CONFLICT(email) DO UPDATE SET off = excluded.off, updated_at = excluded.updated_at`, e, string(b), store.FormatTime(s.now())); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.mail_prefs", p.Login.AccountID, map[string]any{"off": clean}))
	})
	if err != nil {
		return MailPrefs{}, err
	}
	return s.MyMailPrefs(ctx, p)
}
