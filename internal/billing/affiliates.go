package billing

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
)

// Affiliates (ADR-0178). A customer joins and gets a link to the store with their code. An order made through it remembers them; when it is
// paid they earn a percent of its amount before tax. With "every payment", the referred account's later invoices earn it too. The admin
// pays the balance out by hand and marks it paid.

// AffiliateConf is the program; nil, or a zero percent, is no program.
type AffiliateConf struct {
	PercentBP int  `json:"percent_bp"` // basis points of the amount before tax: 1000 = 10%
	Recurring bool `json:"recurring"`  // every payment of a referred account, not only the first
}

const maxAffiliateBP = 5000

func cleanAffiliates(in AffiliateConf) (*AffiliateConf, error) {
	if in.PercentBP < 0 || in.PercentBP > maxAffiliateBP {
		return nil, bad("affiliates", "a commission from 0 to 50%")
	}
	if in.PercentBP == 0 {
		return nil, nil
	}
	return &in, nil
}

func (s *Service) affiliateConf(ctx context.Context) AffiliateConf {
	st, err := s.stored(ctx)
	if err != nil || st.Affiliates == nil {
		return AffiliateConf{}
	}
	return *st.Affiliates
}

// referrer is the affiliate a ref code names: "" when it names none, so a stale link still orders, without a commission.
func referrer(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, code string,
) string {
	code = strings.ToLower(strings.TrimSpace(code))
	if code == "" || len(code) > 32 {
		return ""
	}
	var id string
	_ = q.QueryRowContext(ctx, `SELECT account_id FROM affiliates WHERE code = ?`, code).Scan(&id)
	return id
}

// commission records what a paid order earns its affiliate, inside the payment's transaction; once per order.
func (s *Service) commission(ctx context.Context, tx *sql.Tx, orderID string) error {
	conf := s.affiliateConf(ctx)
	if conf.PercentBP <= 0 {
		return nil
	}
	var aff, account, cur string
	var net int64
	if err := tx.QueryRowContext(ctx, `SELECT affiliate, account_id, currency, COALESCE(net_minor, amount_minor) FROM orders WHERE id = ?`, orderID).Scan(&aff, &account, &cur, &net); err != nil {
		return err
	}
	if aff == "" && account != "" && conf.Recurring {
		err := tx.QueryRowContext(ctx, `SELECT affiliate_id FROM affiliate_referrals WHERE account_id = ?`, account).Scan(&aff)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if aff == "" || aff == account {
		return nil
	}
	var ok int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM affiliates WHERE account_id = ?`, aff).Scan(&ok); err != nil || ok == 0 {
		return err
	}
	amount := net * int64(conf.PercentBP) / 10000
	if amount <= 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO affiliate_commissions (id, affiliate_id, order_id, amount_minor, currency, status, created_at) VALUES (?, ?, ?, ?, ?, 'pending', ?)
		ON CONFLICT (order_id) DO NOTHING`, ids.New(), aff, orderID, amount, cur, store.FormatTime(s.now()))
	return err
}

// Amount is money in one currency.
type Amount struct {
	Currency string `json:"currency"`
	Minor    int64  `json:"minor"`
}

// Commission is one order's earning.
type Commission struct {
	AmountMinor int64     `json:"amount_minor"`
	Currency    string    `json:"currency"`
	Status      string    `json:"status"` // pending or paid
	CreatedAt   time.Time `json:"created_at"`
}

// MyAffiliate is the customer's side of the program.
type MyAffiliate struct {
	Program     bool         `json:"program"` // the store runs one
	PercentBP   int          `json:"percent_bp"`
	Recurring   bool         `json:"recurring"`
	Code        string       `json:"code"` // "" until the customer joins
	Link        string       `json:"link"`
	Referrals   int          `json:"referrals"`
	Pending     []Amount     `json:"pending"`
	PaidOut     []Amount     `json:"paid_out"`
	Commissions []Commission `json:"commissions"` // the latest 50
}

func customerOnly(p *auth.Principal) error {
	if p == nil || p.Login.AccountID == "" || p.Login.Role != store.RoleUser {
		return apperr.ErrForbidden
	}
	return nil
}

func (s *Service) affiliateSums(ctx context.Context, affiliate, status string) ([]Amount, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT currency, SUM(amount_minor) FROM affiliate_commissions WHERE affiliate_id = ? AND status = ? GROUP BY currency ORDER BY currency`, affiliate, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Amount{}
	for rows.Next() {
		var a Amount
		if err := rows.Scan(&a.Currency, &a.Minor); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// MyAffiliate shows the signed-in customer's link, referrals and earnings.
func (s *Service) MyAffiliate(ctx context.Context, p *auth.Principal) (MyAffiliate, error) {
	if err := customerOnly(p); err != nil {
		return MyAffiliate{}, err
	}
	ctx = s.byAccount(ctx, p.Login.AccountID) // a reseller's store has no program: its settings hold none
	conf := s.affiliateConf(ctx)
	out := MyAffiliate{Program: conf.PercentBP > 0, PercentBP: conf.PercentBP, Recurring: conf.Recurring, Pending: []Amount{}, PaidOut: []Amount{}, Commissions: []Commission{}}
	id := p.Login.AccountID
	err := s.db.R.QueryRowContext(ctx, `SELECT code FROM affiliates WHERE account_id = ?`, id).Scan(&out.Code)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if _, _, site, err := s.secrets(ctx); err == nil && site != "" {
		out.Link = site + "/store?ref=" + out.Code
	}
	if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM affiliate_referrals WHERE affiliate_id = ?`, id).Scan(&out.Referrals); err != nil {
		return out, err
	}
	if out.Pending, err = s.affiliateSums(ctx, id, "pending"); err != nil {
		return out, err
	}
	if out.PaidOut, err = s.affiliateSums(ctx, id, "paid"); err != nil {
		return out, err
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT amount_minor, currency, status, created_at FROM affiliate_commissions WHERE affiliate_id = ? ORDER BY created_at DESC LIMIT 50`, id)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var c Commission
		var at string
		if err := rows.Scan(&c.AmountMinor, &c.Currency, &c.Status, &at); err != nil {
			return out, err
		}
		c.CreatedAt, _ = store.ParseTime(at)
		out.Commissions = append(out.Commissions, c)
	}
	return out, rows.Err()
}

const codeChars = "abcdefghjkmnpqrstuvwxyz23456789"

func affiliateCode() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = codeChars[int(b[i])%len(codeChars)]
	}
	return string(b)
}

// JoinAffiliates gives the signed-in customer a code; joining again returns the same one.
func (s *Service) JoinAffiliates(ctx context.Context, c auth.Client, p *auth.Principal) (MyAffiliate, error) {
	if err := customerOnly(p); err != nil {
		return MyAffiliate{}, err
	}
	ctx = s.byAccount(ctx, p.Login.AccountID)
	if s.affiliateConf(ctx).PercentBP <= 0 {
		return MyAffiliate{}, apperr.NewConflict("no_program", "this store has no affiliate program")
	}
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `INSERT INTO affiliates (account_id, code, created_at) VALUES (?, ?, ?) ON CONFLICT (account_id) DO NOTHING`, p.Login.AccountID, affiliateCode(), store.FormatTime(s.now()))
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return nil
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.affiliate_join", p.Login.AccountID, nil))
	})
	if err != nil {
		return MyAffiliate{}, err
	}
	return s.MyAffiliate(ctx, p)
}

// AffiliateRow is one affiliate, for the admin.
type AffiliateRow struct {
	AccountID string    `json:"account_id"`
	Username  string    `json:"username"`
	Code      string    `json:"code"`
	Referrals int       `json:"referrals"`
	Pending   []Amount  `json:"pending"`
	PaidOut   []Amount  `json:"paid_out"`
	CreatedAt time.Time `json:"created_at"`
}

// Affiliates lists the affiliates, those owed the most first by count of pending commissions.
func (s *Service) Affiliates(ctx context.Context, p *auth.Principal) ([]AffiliateRow, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT f.account_id, COALESCE(a.username, ''), f.code, f.created_at,
		(SELECT COUNT(*) FROM affiliate_referrals r WHERE r.affiliate_id = f.account_id),
		(SELECT COUNT(*) FROM affiliate_commissions m WHERE m.affiliate_id = f.account_id AND m.status = 'pending') AS owed
		FROM affiliates f LEFT JOIN accounts a ON a.id = f.account_id ORDER BY owed DESC, f.created_at`)
	if err != nil {
		return nil, err
	}
	out := []AffiliateRow{}
	for rows.Next() {
		var a AffiliateRow
		var at string
		var owed int
		if err := rows.Scan(&a.AccountID, &a.Username, &a.Code, &at, &a.Referrals, &owed); err != nil {
			rows.Close()
			return nil, err
		}
		a.CreatedAt, _ = store.ParseTime(at)
		out = append(out, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Pending, err = s.affiliateSums(ctx, out[i].AccountID, "pending"); err != nil {
			return nil, err
		}
		if out[i].PaidOut, err = s.affiliateSums(ctx, out[i].AccountID, "paid"); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// PayOutAffiliate is the admin saying an affiliate's pending balance was paid to them: it is marked paid.
func (s *Service) PayOutAffiliate(ctx context.Context, c auth.Client, p *auth.Principal, accountID string) ([]Amount, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	owed, err := s.affiliateSums(ctx, accountID, "pending")
	if err != nil {
		return nil, err
	}
	if len(owed) == 0 {
		return nil, apperr.NewConflict("nothing_owed", "this affiliate is owed nothing")
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE affiliate_commissions SET status = 'paid', paid_at = ? WHERE affiliate_id = ? AND status = 'pending'`, store.FormatTime(s.now()), accountID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.affiliate_payout", accountID, map[string]any{"amounts": owed}))
	})
	return owed, err
}
