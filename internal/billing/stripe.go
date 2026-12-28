package billing

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// StripeAPI is Stripe's address; tests and staging point it elsewhere.
const StripeAPI = "https://api.stripe.com"

// webhookTolerance is how old a signed event may be (Stripe's own default).
const webhookTolerance = 5 * time.Minute

// session is what a hosted Checkout Session is made from.
type session struct {
	OrderID, Email, Name, Currency string
	Amount                         int64
	Success, Cancel                string
	Save                           bool   // keep the card for charges made without the customer (ADR-0222)
	Customer                       string // the Stripe customer to keep it for; "": a new one
}

// newCheckout asks Stripe for a hosted Checkout page and returns its id and address.
func newCheckout(ctx context.Context, hc *http.Client, base, key string, s session) (id, addr string, err error) {
	f := url.Values{
		"mode": {"payment"}, "client_reference_id": {s.OrderID}, "customer_email": {s.Email},
		"success_url": {s.Success}, "cancel_url": {s.Cancel}, "metadata[order_id]": {s.OrderID},
		"line_items[0][quantity]":                       {"1"},
		"line_items[0][price_data][currency]":           {s.Currency},
		"line_items[0][price_data][unit_amount]":        {strconv.FormatInt(s.Amount, 10)},
		"line_items[0][price_data][product_data][name]": {s.Name},
	}
	if s.Save {
		f.Set("payment_intent_data[setup_future_usage]", "off_session")
		if s.Customer != "" {
			f.Del("customer_email") // Stripe takes one or the other
			f.Set("customer", s.Customer)
		} else {
			f.Set("customer_creation", "always")
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/v1/checkout/sessions", strings.NewReader(f.Encode()))
	if err != nil {
		return "", "", err
	}
	req.SetBasicAuth(key, "")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Idempotency-Key", "order-"+s.OrderID) // a retry makes the same page, not a second one
	res, err := hc.Do(req)
	if err != nil {
		return "", "", err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var out struct {
		ID, URL string
		Error   struct{ Message string }
	}
	if err := json.Unmarshal(body, &out); err != nil || res.StatusCode != http.StatusOK || out.ID == "" || out.URL == "" {
		return "", "", fmt.Errorf("stripe: %d %s", res.StatusCode, firstNonEmpty(out.Error.Message, "no checkout page returned"))
	}
	return out.ID, out.URL, nil
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

// errSignature is returned for any event that is not proven to come from Stripe.
var errSignature = errors.New("bad signature")

// VerifySignature checks a Stripe-Signature header (and the same header of the bridges and of inbound ticket mail, ADR-0213) ("t=...,v1=...") against the raw body.
func VerifySignature(secret string, body []byte, header string, now time.Time) error {
	var ts string
	var sigs []string
	for _, part := range strings.Split(header, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch k {
		case "t":
			ts = v
		case "v1":
			sigs = append(sigs, v)
		}
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || secret == "" || len(sigs) == 0 {
		return errSignature
	}
	if d := now.Sub(time.Unix(sec, 0)); d > webhookTolerance || d < -webhookTolerance {
		return errSignature
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(ts + "."))
	m.Write(body)
	want := []byte(hex.EncodeToString(m.Sum(nil)))
	for _, s := range sigs {
		if subtle.ConstantTimeCompare(want, []byte(s)) == 1 {
			return nil
		}
	}
	return errSignature
}

// refund returns the whole payment; the idempotency key makes a retry the same refund, not a second one.
// refund gives amount back to the card; idem keeps a retried request from refunding twice. It returns Stripe's refund id.
func refund(ctx context.Context, hc *http.Client, base, key, paymentIntent, orderID string, amount int64, idem string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/v1/refunds", strings.NewReader(url.Values{
		"payment_intent": {paymentIntent}, "amount": {strconv.FormatInt(amount, 10)}, "metadata[order_id]": {orderID},
	}.Encode()))
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(key, "")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Idempotency-Key", idem)
	res, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var out struct {
		ID, Status string
		Error      struct{ Message string }
	}
	if err := json.Unmarshal(body, &out); err != nil || res.StatusCode != http.StatusOK || out.ID == "" || out.Status == "failed" || out.Status == "canceled" {
		return "", fmt.Errorf("stripe: %d %s", res.StatusCode, firstNonEmpty(out.Error.Message, "the refund was not made"))
	}
	return out.ID, nil
}
