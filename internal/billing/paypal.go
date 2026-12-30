package billing

import (
	"bytes"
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

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

// PayPal's REST addresses (ADR-0171); tests point paypalAPI elsewhere.
const (
	PayPalLive    = "https://api-m.paypal.com"
	PayPalSandbox = "https://api-m.sandbox.paypal.com"
	paypalAD      = "billing.paypal"
)

// PayPal is the saved PayPal app. The secret is sealed and never shown.
type PayPal struct {
	ClientID     string `json:"client_id"`
	SecretSealed []byte `json:"secret,omitempty"`
	Sandbox      bool   `json:"sandbox"`
}

// PayPalInput sets the PayPal app; an empty secret keeps the saved one, an empty client id turns PayPal off.
type PayPalInput struct {
	ClientID string `json:"client_id"`
	Secret   string `json:"secret"`
	Sandbox  bool   `json:"sandbox"`
}

func (s *Service) paypalConf(ctx context.Context) (id, secret, base string, err error) {
	st, err := s.stored(ctx)
	if err != nil || st.PayPal == nil || st.PayPal.ClientID == "" || len(st.PayPal.SecretSealed) == 0 {
		return "", "", "", err
	}
	b, err := s.box.Open(st.PayPal.SecretSealed, []byte(paypalAD))
	if err != nil {
		return "", "", "", err
	}
	base = PayPalLive
	if st.PayPal.Sandbox {
		base = PayPalSandbox
	}
	if s.paypalAPI != "" {
		base = s.paypalAPI
	}
	return st.PayPal.ClientID, string(b), base, nil
}

func (s *Service) paypalReady(ctx context.Context) bool {
	id, _, _, err := s.paypalConf(ctx)
	_, _, site, _ := s.secrets(ctx)
	return err == nil && id != "" && site != ""
}

// paypalWhole: the store keeps these in cents like any other, but PayPal takes them in whole units only.
var paypalWhole = map[string]bool{"huf": true, "twd": true}

// paypalPayable reports whether PayPal can take this amount: not one with cents in a currency PayPal takes in whole units.
func paypalPayable(minor int64, cur string) bool {
	return !paypalWhole[strings.ToLower(cur)] || minor%100 == 0
}

func paypalValue(minor int64, cur string) string {
	if paypalWhole[strings.ToLower(cur)] {
		return strconv.FormatInt(minor/100, 10)
	}
	return fmt.Sprintf("%d.%02d", minor/100, minor%100)
}

func parsePayPalValue(v, cur string) (int64, bool) {
	if paypalWhole[strings.ToLower(cur)] {
		n, err := strconv.ParseInt(v, 10, 64)
		return n * 100, err == nil
	}
	whole, frac, ok := strings.Cut(v, ".")
	if !ok || len(frac) != 2 {
		return 0, false
	}
	w, err1 := strconv.ParseInt(whole, 10, 64)
	f, err2 := strconv.ParseInt(frac, 10, 64)
	return w*100 + f, err1 == nil && err2 == nil
}

// paypalCall makes one authenticated call: a token first, then the request.
func (s *Service) paypalCall(ctx context.Context, method, path, idem string, in, out any) error {
	id, secret, base, err := s.paypalConf(ctx)
	if err != nil {
		return err
	}
	if id == "" {
		return errors.New("PayPal is not set up")
	}
	treq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/oauth2/token", strings.NewReader(url.Values{"grant_type": {"client_credentials"}}.Encode()))
	if err != nil {
		return err
	}
	treq.SetBasicAuth(id, secret)
	treq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if err := s.paypalDo(treq, &tok); err != nil || tok.AccessToken == "" {
		return fmt.Errorf("PayPal sign-in: %w", errors.Join(err, errors.New("no token")))
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	if idem != "" {
		req.Header.Set("PayPal-Request-Id", idem) // a retry gets the same answer, not a second order or capture
	}
	return s.paypalDo(req, out)
}

func (s *Service) paypalDo(req *http.Request, out any) error {
	res, err := s.hc.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode/100 != 2 {
		var e struct {
			Name, Message string
		}
		_ = json.Unmarshal(b, &e)
		return fmt.Errorf("PayPal answered %d: %s %s", res.StatusCode, e.Name, e.Message)
	}
	return json.Unmarshal(b, out)
}

// openPayPal makes a PayPal order for an invoice and returns where the customer approves it.
func (s *Service) openPayPal(ctx context.Context, orderID, name, cur string, amount int64) (string, error) {
	_, _, site, err := s.secrets(ctx)
	if err != nil {
		return "", err
	}
	back := s.storeLink(ctx, site, "invoice="+orderID)
	in := map[string]any{
		"intent": "CAPTURE",
		"purchase_units": []any{map[string]any{
			"reference_id": orderID, "custom_id": orderID, "description": truncate(name, 127),
			"amount": map[string]string{"currency_code": strings.ToUpper(cur), "value": paypalValue(amount, cur)},
		}},
		"payment_source": map[string]any{"paypal": map[string]any{"experience_context": map[string]string{
			"return_url": back + "&paypal=1", "cancel_url": back + "&canceled=1", "user_action": "PAY_NOW", "shipping_preference": "NO_SHIPPING",
		}}},
	}
	var out struct {
		ID    string `json:"id"`
		Links []struct{ Rel, Href string }
	}
	if err := s.paypalCall(ctx, http.MethodPost, "/v2/checkout/orders", "order-"+orderID+"-"+strconv.FormatInt(amount, 10), in, &out); err != nil {
		s.log.Warn("paypal order", "order", orderID, "error", err)
		return "", apperr.NewConflict("payments_failed", "the PayPal page could not be opened; try again later")
	}
	for _, l := range out.Links {
		if (l.Rel == "payer-action" || l.Rel == "approve") && strings.HasPrefix(l.Href, "https://") && out.ID != "" {
			if _, err := s.db.W.ExecContext(ctx, `UPDATE orders SET paypal_order = ? WHERE id = ?`, out.ID, orderID); err != nil {
				return "", err
			}
			return l.Href, nil
		}
	}
	return "", apperr.NewConflict("payments_failed", "PayPal gave no page to approve the payment")
}

// CapturePayPal takes the money of an approved PayPal order; the store page calls it when the customer comes back. Paying twice is not possible:
// PayPal captures an order once, and the invoice is marked paid once.
func (s *Service) CapturePayPal(ctx context.Context, c auth.Client, orderID string) (string, error) {
	ctx = s.byOrder(ctx, orderID) // that store's PayPal account
	var ppID, st, cur string
	var due int64
	err := s.db.R.QueryRowContext(ctx, `SELECT paypal_order, status, currency, amount_minor - credit_minor - part_minor FROM orders WHERE id = ?`, orderID).Scan(&ppID, &st, &cur, &due)
	if errors.Is(err, sql.ErrNoRows) {
		return "", store.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if st != AwaitingPayment {
		return st, nil
	}
	if ppID == "" {
		return "", apperr.NewConflict("no_paypal_order", "no PayPal payment was started for this invoice")
	}
	var out struct {
		Status        string `json:"status"`
		PurchaseUnits []struct {
			ReferenceID string `json:"reference_id"`
			Payments    struct {
				Captures []struct {
					ID     string `json:"id"`
					Status string `json:"status"`
					Amount struct {
						Currency string `json:"currency_code"`
						Value    string `json:"value"`
					} `json:"amount"`
				} `json:"captures"`
			} `json:"payments"`
		} `json:"purchase_units"`
	}
	if err := s.paypalCall(ctx, http.MethodPost, "/v2/checkout/orders/"+url.PathEscape(ppID)+"/capture", "capture-"+orderID, map[string]any{}, &out); err != nil {
		return "", apperr.NewConflict("payment_not_taken", err.Error())
	}
	if out.Status != "COMPLETED" || len(out.PurchaseUnits) != 1 || len(out.PurchaseUnits[0].Payments.Captures) != 1 {
		return "", apperr.NewConflict("payment_not_taken", "PayPal did not complete the payment ("+out.Status+")")
	}
	pu, cp := out.PurchaseUnits[0], out.PurchaseUnits[0].Payments.Captures[0]
	got, ok := parsePayPalValue(cp.Amount.Value, cp.Amount.Currency)
	if pu.ReferenceID != orderID || cp.Status != "COMPLETED" || !ok || got != due || !strings.EqualFold(cp.Amount.Currency, cur) {
		_, err := s.db.W.ExecContext(ctx, `UPDATE orders SET status = ?, detail = ? WHERE id = ? AND status = ?`, NeedsAttention,
			fmt.Sprintf("PayPal captured %s %s (%s) for %s; the invoice is %d %s", cp.Amount.Value, cp.Amount.Currency, cp.Status, pu.ReferenceID, due, cur), orderID, AwaitingPayment)
		return NeedsAttention, err
	}
	if _, err := s.db.W.ExecContext(ctx, `UPDATE orders SET payment_intent = ? WHERE id = ?`, "paypal:"+cp.ID, orderID); err != nil {
		return "", err
	}
	if err := s.markPaid(ctx, c, system, orderID, "", "", 0, "", "paypal"); err != nil {
		return "", err
	}
	return Paid, nil
}

// JobPayPalSweep takes the money of PayPal payments the buyer approved but never came back from (B7, ADR-0204).
const JobPayPalSweep = "billing.paypal_sweep"

// paypalSweepJob finds the unpaid invoices with a PayPal payment started in the last three days, asks PayPal for each one's state, and
// captures those that were approved, as the buyer's return would have. The capture's idempotency key is the same, so a buyer coming back at
// the same moment cannot be charged twice. shortcut: polled every ten minutes instead of PayPal's webhook, which would need a public
// address, a webhook id and a signature check; add it if a store has many open PayPal payments.
func (s *Service) paypalSweepJob(ctx context.Context, _ *jobs.Job, r jobs.Reporter) (any, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT id, paypal_order FROM orders WHERE status = ? AND paypal_order <> '' AND created_at > ?`,
		AwaitingPayment, store.FormatTime(s.now().AddDate(0, 0, -3)))
	if err != nil {
		return nil, err
	}
	type open struct{ id, pp string }
	var list []open
	for rows.Next() {
		var o open
		if err := rows.Scan(&o.id, &o.pp); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	captured := 0
	for _, o := range list {
		octx := s.byOrder(ctx, o.id)
		var st struct {
			Status string `json:"status"`
		}
		if err := s.paypalCall(octx, http.MethodGet, "/v2/checkout/orders/"+url.PathEscape(o.pp), "", nil, &st); err != nil {
			r.Logf("order %s: %v", o.id, err)
			continue
		}
		if st.Status != "APPROVED" {
			continue // not approved yet, or let go
		}
		if got, err := s.CapturePayPal(octx, auth.Client{RequestID: "paypal-sweep"}, o.id); err != nil {
			r.Logf("order %s: %v", o.id, err)
		} else if got == Paid {
			captured++
		}
	}
	checked, paid, err := s.sweepGateways(ctx) // the built-in gateways' open payments (ADR-0254)
	return map[string]int{"checked": len(list) + checked, "captured": captured + paid}, err
}

// refundPayPal gives amount back to the buyer's PayPal; idem keeps a retried request from refunding twice. It returns PayPal's refund id.
func (s *Service) refundPayPal(ctx context.Context, captureID string, amount int64, cur, idem string) (string, error) {
	var out struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	body := map[string]any{"amount": map[string]string{"currency_code": strings.ToUpper(cur), "value": paypalValue(amount, cur)}}
	if err := s.paypalCall(ctx, http.MethodPost, "/v2/payments/captures/"+url.PathEscape(captureID)+"/refund", idem, body, &out); err != nil {
		return "", err
	}
	if out.Status != "COMPLETED" && out.Status != "PENDING" {
		return "", fmt.Errorf("PayPal refund is %s", out.Status)
	}
	return out.ID, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// setPayPal applies the admin's PayPal input to the stored settings.
func (s *Service) setPayPal(st *stored, in PayPalInput) error {
	id := strings.TrimSpace(in.ClientID)
	if id == "" {
		st.PayPal = nil
		return nil
	}
	if len(id) > 200 || strings.ContainsAny(id, " \t\r\n") {
		return bad("paypal", "the client id of your PayPal app")
	}
	pp := PayPal{ClientID: id, Sandbox: in.Sandbox}
	if st.PayPal != nil {
		pp.SecretSealed = st.PayPal.SecretSealed
	}
	if sec := strings.TrimSpace(in.Secret); sec != "" {
		pp.SecretSealed = s.box.Seal([]byte(sec), []byte(paypalAD))
	}
	if len(pp.SecretSealed) == 0 {
		return bad("paypal", "the secret of your PayPal app")
	}
	st.PayPal = &pp
	return nil
}
