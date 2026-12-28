package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// ---- saved cards and automatic collection (ADR-0222) ----

// SavedCard is the card a customer's invoices are charged to, as they are shown it.
type SavedCard struct {
	Brand string    `json:"brand"`
	Last4 string    `json:"last4"`
	Exp   string    `json:"exp"` // MM/YYYY
	Since time.Time `json:"since"`
}

// chargeAfter is the wait after each automatic attempt before the next: the due date, then 3 and 7 days after it.
var chargeAfter = []time.Duration{3 * 24 * time.Hour, 4 * 24 * time.Hour}

// stripeCall sends one form request to Stripe and decodes the answer into out. A refusal is an error with Stripe's message.
func stripeCall(ctx context.Context, hc *http.Client, base, key, method, path string, form url.Values, idem string, out any) error {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+path, body)
	if err != nil {
		return err
	}
	req.SetBasicAuth(key, "")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
	res, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != http.StatusOK {
		var e struct {
			Error struct{ Message, Code string }
		}
		_ = json.Unmarshal(b, &e)
		return fmt.Errorf("stripe: %d %s", res.StatusCode, firstNonEmpty(e.Error.Message, e.Error.Code, "refused"))
	}
	return json.Unmarshal(b, out)
}

// autoCharging is whether the store in ctx charges saved cards, with its Stripe key.
func (s *Service) autoCharging(ctx context.Context) (string, bool) {
	if !s.invoicing(ctx).AutoCharge {
		return "", false
	}
	key, _, _, err := s.secrets(ctx)
	return key, err == nil && key != ""
}

// checkoutSaving says how a Stripe page for an order saves the card: not at all, for a new Stripe customer, or for the one the
// order's account already has.
func (s *Service) checkoutSaving(ctx context.Context, orderID string) (save bool, customer string) {
	if _, ok := s.autoCharging(ctx); !ok {
		return false, ""
	}
	_ = s.db.R.QueryRowContext(ctx, `SELECT c.customer FROM orders o JOIN saved_cards c ON c.account_id = o.account_id AND c.seller_id = o.seller_id WHERE o.id = ?`, orderID).Scan(&customer)
	return true, customer
}

// rememberCard keeps the card a paid checkout saved: on the order, and on its account once it has one.
func (s *Service) rememberCard(ctx context.Context, orderID, customer, paymentIntent string) {
	key, ok := s.autoCharging(ctx)
	if !ok || customer == "" || paymentIntent == "" {
		return
	}
	var pi struct {
		PaymentMethod struct {
			ID   string `json:"id"`
			Card struct {
				Brand    string `json:"brand"`
				Last4    string `json:"last4"`
				ExpMonth int    `json:"exp_month"`
				ExpYear  int    `json:"exp_year"`
			} `json:"card"`
		} `json:"payment_method"`
	}
	if err := stripeCall(ctx, s.hc, s.api, key, http.MethodGet, "/v1/payment_intents/"+url.PathEscape(paymentIntent)+"?expand[]=payment_method", nil, "", &pi); err != nil {
		s.log.Warn("stripe: the saved card could not be read", "order", orderID, "error", err)
		return
	}
	pm := pi.PaymentMethod
	if pm.ID == "" || pm.Card.Last4 == "" { // not a card (a bank debit, say): nothing to charge later
		return
	}
	card, _ := json.Marshal(map[string]string{
		"customer": customer, "method": pm.ID, "brand": pm.Card.Brand, "last4": pm.Card.Last4,
		"exp": fmt.Sprintf("%02d/%d", pm.Card.ExpMonth, pm.Card.ExpYear),
	})
	if _, err := s.db.W.ExecContext(ctx, `UPDATE orders SET card = ? WHERE id = ?`, string(card), orderID); err != nil {
		s.log.Warn("saved card", "order", orderID, "error", err)
		return
	}
	if err := s.saveCard(ctx, s.db.W, orderID); err != nil {
		s.log.Warn("saved card", "order", orderID, "error", err)
	}
}

// saveCard moves the card an order's checkout saved onto its account; before the account is made it does nothing, and the
// provisioning calls it again.
func (s *Service) saveCard(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, orderID string,
) error {
	_, err := db.ExecContext(ctx, `INSERT INTO saved_cards (account_id, seller_id, customer, method, brand, last4, exp, created_at)
		SELECT o.account_id, o.seller_id, json_extract(o.card, '$.customer'), json_extract(o.card, '$.method'), json_extract(o.card, '$.brand'),
			json_extract(o.card, '$.last4'), json_extract(o.card, '$.exp'), ?
		FROM orders o WHERE o.id = ? AND o.account_id <> '' AND o.card <> ''
		ON CONFLICT (account_id) DO UPDATE SET seller_id = excluded.seller_id, customer = excluded.customer, method = excluded.method,
			brand = excluded.brand, last4 = excluded.last4, exp = excluded.exp, created_at = excluded.created_at`, store.FormatTime(s.now()), orderID)
	return err
}

// autoCharge charges the open invoices of the store's accounts with a saved card: on the due date, then twice more.
func (s *Service) autoCharge(ctx context.Context) (int, error) {
	key, ok := s.autoCharging(ctx)
	if !ok {
		return 0, nil
	}
	now := store.FormatTime(s.now())
	type due struct {
		id, cur, customer, method, account string
		amount                             int64
		tries                              int
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT o.id, o.amount_minor - o.credit_minor - o.part_minor, o.currency, c.customer, c.method, o.charge_tries, o.account_id
		FROM orders o JOIN saved_cards c ON c.account_id = o.account_id AND c.seller_id = o.seller_id
		WHERE o.seller_id = ? AND o.status = ? AND o.charge_tries < ? AND COALESCE(o.charge_next, o.due_at, o.created_at) <= ?
		ORDER BY o.created_at`, sellerOf(ctx), AwaitingPayment, len(chargeAfter)+1, now)
	if err != nil {
		return 0, err
	}
	var list []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.id, &d.amount, &d.cur, &d.customer, &d.method, &d.tries, &d.account); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	paid := 0
	for _, d := range list {
		if d.amount <= 0 {
			continue
		}
		// The attempt is counted before it is made, so a crash in between never charges twice in a day.
		var next any
		if d.tries < len(chargeAfter) {
			next = store.FormatTime(s.now().Add(chargeAfter[d.tries]))
		}
		if _, err := s.db.W.ExecContext(ctx, `UPDATE orders SET charge_tries = charge_tries + 1, charge_next = ? WHERE id = ? AND charge_tries = ?`, next, d.id, d.tries); err != nil {
			return paid, err
		}
		var pi struct{ ID, Status string }
		err := stripeCall(ctx, s.hc, s.api, key, http.MethodPost, "/v1/payment_intents", url.Values{
			"amount": {strconv.FormatInt(d.amount, 10)}, "currency": {strings.ToLower(d.cur)}, "customer": {d.customer}, "payment_method": {d.method},
			"off_session": {"true"}, "confirm": {"true"}, "metadata[order_id]": {d.id}, "metadata[auto]": {"1"},
		}, fmt.Sprintf("charge-%s-%d", d.id, d.tries+1), &pi)
		if err == nil && pi.Status != "succeeded" {
			err = errors.New("the bank asked the customer to confirm the payment") // requires_action: they pay the invoice themselves
		}
		attempt := "stripe:charge-" + d.id + "-" + strconv.Itoa(d.tries+1)
		if err != nil {
			s.paymentFailed(ctx, "stripe", d.id, attempt, "the saved card was not charged: "+strings.TrimPrefix(err.Error(), "stripe: "))
			continue
		}
		s.gwLog(ctx, "stripe", "out", "charge", d.id, true, pi.ID, attempt)
		if _, err := s.db.W.ExecContext(ctx, `UPDATE orders SET payment_intent = ? WHERE id = ? AND payment_intent = ''`, pi.ID, d.id); err != nil {
			return paid, err
		}
		if err := s.markPaidWith(ctx, auth.Client{RequestID: "renewals"}, system, d.id, "", "", 0, "", payInfo{Method: "stripe", Reference: pi.ID, Note: "charged to the saved card"}); err != nil {
			return paid, err
		}
		paid++
	}
	return paid, nil
}

// chargeSeen settles an invoice whose automatic charge succeeded at Stripe when the run did not learn it (a lost answer).
func (s *Service) chargeSeen(ctx context.Context, c auth.Client, eventID, orderID, paymentIntent string, amount int64, currency string) error {
	var sess string
	if err := s.db.R.QueryRowContext(ctx, `SELECT stripe_session FROM orders WHERE id = ? AND seller_id = ?`, orderID, sellerOf(ctx)).Scan(&sess); errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := s.db.W.ExecContext(ctx, `UPDATE orders SET payment_intent = ? WHERE id = ? AND payment_intent = '' AND status = ?`, paymentIntent, orderID, AwaitingPayment); err != nil {
		return err
	}
	return s.markPaidWith(ctx, c, system, orderID, eventID, sess, amount, currency, payInfo{Method: "stripe", Reference: paymentIntent, Note: "charged to the saved card"})
}

// MyCard is the card the signed-in customer's invoices are charged to; nil when there is none.
func (s *Service) MyCard(ctx context.Context, p *auth.Principal) (*SavedCard, error) {
	account, err := myAccount(p)
	if err != nil {
		return nil, err
	}
	var c SavedCard
	var since string
	err = s.db.R.QueryRowContext(ctx, `SELECT brand, last4, exp, created_at FROM saved_cards WHERE account_id = ?`, account).Scan(&c.Brand, &c.Last4, &c.Exp, &since)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c.Since, err = store.ParseTime(since)
	return &c, err
}

// RemoveMyCard forgets the customer's card here and at Stripe; their invoices are then paid by hand again.
func (s *Service) RemoveMyCard(ctx context.Context, c auth.Client, p *auth.Principal) error {
	account, err := myAccount(p)
	if err != nil {
		return err
	}
	var seller, method string
	if err := s.db.R.QueryRowContext(ctx, `SELECT seller_id, method FROM saved_cards WHERE account_id = ?`, account).Scan(&seller, &method); errors.Is(err, sql.ErrNoRows) {
		return store.ErrNotFound
	} else if err != nil {
		return err
	}
	ctx = withSeller(ctx, seller)
	if key, _, _, err := s.secrets(ctx); err == nil && key != "" {
		var out struct{ ID string }
		if err := stripeCall(ctx, s.hc, s.api, key, http.MethodPost, "/v1/payment_methods/"+url.PathEscape(method)+"/detach", url.Values{}, "", &out); err != nil {
			s.log.Warn("stripe: the card could not be removed there", "account", account, "error", err) // forgotten here all the same
		}
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM saved_cards WHERE account_id = ?`, account); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE orders SET card = '' WHERE account_id = ? AND card <> ''`, account); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "billing.card_removed", account, nil))
	})
}

// myAccount is the hosting account of a signed-in customer.
func myAccount(p *auth.Principal) (string, error) {
	if p == nil || p.Login.Role != store.RoleUser || p.Login.AccountID == "" {
		return "", apperr.ErrForbidden
	}
	return p.Login.AccountID, nil
}
