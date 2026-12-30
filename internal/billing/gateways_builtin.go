package billing

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
)

// Built-in gateways (ADR-0254): XCP calls the provider itself, so a store needs only an API key. XCP never believes a callback or a buyer's
// return: both only make it ask the provider how the payment ended, over TLS and with the key.

// gwOpen is the payment page to make.
type gwOpen struct {
	OrderID, Email, Name, Currency, Return, Callback string
	Amount                                           int64
	Now                                              time.Time
}

// gwState is how a payment stands at the provider.
type gwState struct {
	Paid, Ended bool   // Ended: it can no longer be paid
	Payment     string // what a refund names
	Amount      int64
	Currency    string
}

// gwCall makes one signed-in request; in is sent as JSON, nil for none.
type gwCall func(ctx context.Context, method, path string, header map[string]string, in, out any) error

type builtinGateway struct {
	name, base string
	auth       func(r *http.Request, key string)
	keyOK      func(key string) bool
	keyHint    string
	open       func(ctx context.Context, call gwCall, in gwOpen) (ref, page string, err error)
	state      func(ctx context.Context, call gwCall, ref string) (gwState, error)
	refund     func(ctx context.Context, call gwCall, payment string, amount int64, cur, idem string) (string, error)
}

var builtinGateways = map[string]builtinGateway{
	"mollie": {
		name: "Mollie", base: "https://api.mollie.com",
		auth:    func(r *http.Request, key string) { r.Header.Set("Authorization", "Bearer "+key) },
		keyOK:   func(k string) bool { return len(k) >= 16 },
		keyHint: "the API key from Mollie's dashboard (Developers, API keys)",
		open:    mollieOpen, state: mollieState, refund: mollieRefund,
	},
	"razorpay": {
		name: "Razorpay", base: "https://api.razorpay.com",
		auth: func(r *http.Request, key string) {
			id, secret, _ := strings.Cut(key, ":")
			r.SetBasicAuth(id, secret)
		},
		keyOK: func(k string) bool {
			id, secret, ok := strings.Cut(k, ":")
			return ok && len(id) >= 8 && len(secret) >= 8
		},
		keyHint: "the key ID and key secret from Razorpay's dashboard, with a colon between: rzp_live_…:…",
		open:    razorpayOpen, state: razorpayState, refund: razorpayRefund,
	},
}

// ---- Mollie: https://docs.mollie.com/reference/create-payment ----

type mollieAmount struct {
	Currency string `json:"currency"`
	Value    string `json:"value"`
}

func mollieValue(minor int64, cur string) mollieAmount {
	return mollieAmount{strings.ToUpper(cur), fmt.Sprintf("%d.%02d", minor/100, minor%100)}
}

func mollieOpen(ctx context.Context, call gwCall, in gwOpen) (ref, page string, err error) {
	body := map[string]any{
		"amount": mollieValue(in.Amount, in.Currency), "description": truncate(in.Name, 200) + " (" + in.OrderID + ")",
		"redirectUrl": in.Return, "metadata": map[string]string{"invoice": in.OrderID},
	}
	if strings.HasPrefix(in.Callback, "https://") { // Mollie refuses an address it cannot reach; the sweep asks anyway
		body["webhookUrl"] = in.Callback
	}
	var out struct {
		ID    string `json:"id"`
		Links struct {
			Checkout struct{ Href string } `json:"checkout"`
		} `json:"_links"`
	}
	err = call(ctx, http.MethodPost, "/v2/payments", nil, body, &out)
	return out.ID, out.Links.Checkout.Href, err
}

func mollieState(ctx context.Context, call gwCall, ref string) (gwState, error) {
	var out struct {
		Status string       `json:"status"`
		Amount mollieAmount `json:"amount"`
	}
	if err := call(ctx, http.MethodGet, "/v2/payments/"+url.PathEscape(ref), nil, nil, &out); err != nil {
		return gwState{}, err
	}
	switch out.Status {
	case "paid":
		n, ok := parsePayPalValue(out.Amount.Value, "")
		if !ok {
			return gwState{}, fmt.Errorf("an amount of %q", out.Amount.Value)
		}
		return gwState{Paid: true, Payment: ref, Amount: n, Currency: out.Amount.Currency}, nil
	case "canceled", "expired", "failed":
		return gwState{Ended: true}, nil
	}
	return gwState{}, nil // open, pending, authorized
}

func mollieRefund(ctx context.Context, call gwCall, payment string, amount int64, cur, idem string) (string, error) {
	var out struct{ ID, Status string }
	err := call(ctx, http.MethodPost, "/v2/payments/"+url.PathEscape(payment)+"/refunds", map[string]string{"Idempotency-Key": idem},
		map[string]any{"amount": mollieValue(amount, cur), "description": idem}, &out)
	if err == nil && (out.Status == "failed" || out.Status == "canceled") {
		err = errors.New("the refund is " + out.Status)
	}
	return out.ID, err
}

// ---- Razorpay payment links: https://razorpay.com/docs/api/payments/payment-links/ ----

func razorpayOpen(ctx context.Context, call gwCall, in gwOpen) (ref, page string, err error) {
	var out struct {
		ID       string `json:"id"`
		ShortURL string `json:"short_url"`
	}
	id := ids.New()
	err = call(ctx, http.MethodPost, "/v1/payment_links/", nil, map[string]any{
		"amount": in.Amount, "currency": strings.ToUpper(in.Currency), "description": truncate(in.Name, 200),
		"reference_id": in.OrderID + "-" + id[len(id)-8:], // unique per link, at most 40 characters
		"customer":     map[string]string{"email": in.Email}, "notes": map[string]string{"invoice": in.OrderID},
		"notify": map[string]bool{"sms": false, "email": false}, "expire_by": in.Now.Add(24 * time.Hour).Unix(),
		"callback_url": in.Return, "callback_method": "get",
	}, &out)
	return out.ID, out.ShortURL, err
}

func razorpayState(ctx context.Context, call gwCall, ref string) (gwState, error) {
	var out struct {
		Status     string `json:"status"`
		AmountPaid int64  `json:"amount_paid"`
		Currency   string `json:"currency"`
		Payments   []struct {
			PaymentID string `json:"payment_id"`
		} `json:"payments"`
	}
	if err := call(ctx, http.MethodGet, "/v1/payment_links/"+url.PathEscape(ref), nil, nil, &out); err != nil {
		return gwState{}, err
	}
	switch out.Status {
	case "paid":
		if len(out.Payments) == 0 {
			return gwState{}, errors.New("a paid link without a payment")
		}
		return gwState{Paid: true, Payment: out.Payments[0].PaymentID, Amount: out.AmountPaid, Currency: out.Currency}, nil
	case "expired", "cancelled":
		return gwState{Ended: true}, nil
	}
	return gwState{}, nil
}

func razorpayRefund(ctx context.Context, call gwCall, payment string, amount int64, _, idem string) (string, error) {
	var out struct{ ID, Status string }
	// The idempotency header works in some countries only; a second refund with the same receipt is refused in all.
	err := call(ctx, http.MethodPost, "/v1/payments/"+url.PathEscape(payment)+"/refund", map[string]string{"X-Refund-Idempotency": idem},
		map[string]any{"amount": amount, "receipt": idem}, &out)
	if err == nil && out.Status == "failed" {
		err = errors.New("the refund failed")
	}
	return out.ID, err
}

// ---- the store's side ----

// gwCaller is the way to call a built-in gateway with its key.
func (s *Service) gwCaller(kind, key string) gwCall {
	b := builtinGateways[kind]
	base := cmp.Or(s.gatewayBase, b.base)
	return func(ctx context.Context, method, path string, header map[string]string, in, out any) error {
		var body io.Reader
		if in != nil {
			raw, err := json.Marshal(in)
			if err != nil {
				return err
			}
			body = bytes.NewReader(raw)
		}
		req, err := http.NewRequestWithContext(ctx, method, base+path, body)
		if err != nil {
			return err
		}
		b.auth(req, key)
		req.Header.Set("Content-Type", "application/json")
		for k, v := range header {
			req.Header.Set(k, v)
		}
		res, err := s.hc.Do(req)
		if err != nil {
			return fmt.Errorf("%s: %w", b.name, err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		if res.StatusCode/100 != 2 {
			return fmt.Errorf("%s answered %d: %s", b.name, res.StatusCode, truncate(strings.TrimSpace(string(raw)), 300))
		}
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("%s answered with no JSON", b.name)
		}
		return nil
	}
}

// openBuiltin makes a payment page at a built-in gateway and remembers it, to ask later how it ended.
func (s *Service) openBuiltin(ctx context.Context, g Gateway, key string, in gwOpen) (string, error) {
	ref, page, err := builtinGateways[g.Kind].open(ctx, s.gwCaller(g.Kind, key), in)
	if err == nil && (ref == "" || !strings.HasPrefix(page, "https://")) {
		err = errors.New("no payment page in the answer")
	}
	if err == nil {
		_, err = s.db.W.ExecContext(ctx, `INSERT INTO gateway_payments (gateway, ref, order_id, created_at) VALUES (?, ?, ?, ?)`, g.ID, ref, in.OrderID, store.FormatTime(s.now()))
	}
	detail := ref
	if err != nil {
		detail = err.Error()
	}
	s.gwLog(ctx, g.ID, "out", "pay", in.OrderID, err == nil, detail, "")
	return page, err
}

// CheckGateways asks the built-in gateways how an invoice's open payments ended and marks it paid when one did. Anyone may ask: it only
// reads the gateway's own answer. It returns the invoice's status.
func (s *Service) CheckGateways(ctx context.Context, c auth.Client, orderID string) (string, error) {
	ctx = s.byOrder(ctx, orderID)
	rows, err := s.db.R.QueryContext(ctx, `SELECT gateway, ref FROM gateway_payments WHERE order_id = ? AND state = 'open' ORDER BY created_at DESC LIMIT 20`, orderID)
	if err != nil {
		return "", err
	}
	type open struct{ gw, ref string }
	var list []open
	for rows.Next() {
		var o open
		if err := rows.Scan(&o.gw, &o.ref); err != nil {
			rows.Close()
			return "", err
		}
		list = append(list, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	var errs []error
	for _, o := range list {
		if err := s.checkPayment(ctx, c, orderID, o.gw, o.ref); err != nil {
			s.gwLog(ctx, o.gw, "out", "check", orderID, false, err.Error(), "")
			errs = append(errs, err)
		}
	}
	st, err := s.PublicStatus(ctx, orderID)
	if err == nil && st == AwaitingPayment && len(errs) > 0 {
		return st, apperr.NewConflict("payment_unknown", "the payment provider did not answer; the invoice is marked paid as soon as it does")
	}
	return st, err
}

func (s *Service) checkPayment(ctx context.Context, c auth.Client, orderID, gw, ref string) error {
	g, key, err := s.gateway(ctx, gw)
	b, ok := builtinGateways[g.Kind]
	var gone *apperr.Conflict
	if errors.As(err, &gone) || (err == nil && !ok) { // removed from the store: nobody left to ask
		_, err = s.db.W.ExecContext(ctx, `UPDATE gateway_payments SET state = 'ended' WHERE gateway = ? AND ref = ?`, gw, ref)
		return err
	}
	if err != nil {
		return err
	}
	st, err := b.state(ctx, s.gwCaller(g.Kind, key), ref)
	if err != nil || (!st.Paid && !st.Ended) {
		return err
	}
	to := "ended"
	if st.Paid {
		to = "paid"
		event := "gw:" + gw + ":" + st.Payment
		if _, err := s.db.W.ExecContext(ctx, `UPDATE orders SET payment_intent = ? WHERE id = ? AND status = ?`, event, orderID, AwaitingPayment); err != nil {
			return err
		}
		if err := s.markPaidWith(ctx, c, system, orderID, event, "", st.Amount, st.Currency, payInfo{Method: gw, Reference: st.Payment}); err != nil {
			return err
		}
		var pi string
		if err := s.db.R.QueryRowContext(ctx, `SELECT payment_intent FROM orders WHERE id = ?`, orderID).Scan(&pi); err != nil {
			return err
		}
		// shortcut: a buyer who pays two open pages has paid twice; it is shown in the gateway log and refunded by hand at the provider.
		detail := "paid " + st.Payment
		if pi != event {
			detail = "paid again with " + st.Payment + " after the invoice was settled: refund it at " + b.name
		}
		s.gwLog(ctx, gw, "in", "paid", orderID, pi == event, detail, "")
	}
	_, err = s.db.W.ExecContext(ctx, `UPDATE gateway_payments SET state = ? WHERE gateway = ? AND ref = ?`, to, gw, ref)
	return err
}

// sweepGateways asks about every open payment, for buyers who never came back. Bank transfers at Mollie can take two weeks.
func (s *Service) sweepGateways(ctx context.Context) (checked, paid int, err error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT DISTINCT order_id FROM gateway_payments WHERE state = 'open' AND created_at > ? LIMIT 500`, store.FormatTime(s.now().AddDate(0, 0, -15)))
	if err != nil {
		return 0, 0, err
	}
	var list []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, 0, err
		}
		list = append(list, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	for _, id := range list {
		before, _ := s.PublicStatus(ctx, id)
		if st, err := s.CheckGateways(ctx, auth.Client{RequestID: "gateway-sweep"}, id); err == nil && before == AwaitingPayment && st != AwaitingPayment {
			paid++
		}
	}
	return len(list), paid, nil
}
