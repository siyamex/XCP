package billing

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/netguard"
)

// Gateway is a payment gateway outside XCP (ADR-0210): a small web service, in any language, that speaks the gateway bridge. XCP posts
// it a signed "pay" or "refund" request; it posts back a signed "paid" event. Both are signed like Stripe's events: the header
// X-XCP-Signature is "t=<unix time>,v1=<hex HMAC-SHA256 of t + "." + body>" with the gateway's secret.
type Gateway struct {
	ID           string `json:"id"`             // also the payment method on invoices and payments
	Kind         string `json:"kind,omitempty"` // a built-in provider (ADR-0254): the secret is its API key; "": a bridge
	Name         string `json:"name"`           // what the buyer sees
	URL          string `json:"url"`
	SecretSealed []byte `json:"secret,omitempty"`
}

// GatewayView is a gateway as the admin sees it: never the secret.
type GatewayView struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	SecretSet bool   `json:"secret_set"`
}

// GatewayInput sets one gateway; an empty secret keeps the saved one of the same id.
type GatewayInput struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	URL    string `json:"url"`
	Secret string `json:"secret"`
}

// GatewayOption is a gateway an invoice can be paid with.
type GatewayOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

const (
	gatewayAD   = "billing.gateway"
	maxGateways = 10
	sigHeader   = "X-XCP-Signature"
)

var gatewayIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,19}$`)

func gatewayViews(gs []Gateway) []GatewayView {
	out := make([]GatewayView, 0, len(gs))
	for _, g := range gs {
		out = append(out, GatewayView{ID: g.ID, Kind: g.Kind, Name: g.Name, URL: g.URL, SecretSet: len(g.SecretSealed) > 0})
	}
	return out
}

// setGateways replaces the store's gateways with these.
func (s *Service) setGateways(st *stored, in []GatewayInput) error {
	if len(in) > maxGateways {
		return bad("gateways", "at most "+strconv.Itoa(maxGateways))
	}
	old := map[string]Gateway{}
	for _, g := range st.Gateways {
		old[g.ID] = g
	}
	out := make([]Gateway, 0, len(in))
	for i, g := range in {
		f := fmt.Sprintf("gateways[%d].", i)
		g.ID, g.Name, g.URL, g.Secret = strings.TrimSpace(g.ID), strings.TrimSpace(g.Name), strings.TrimSpace(g.URL), strings.TrimSpace(g.Secret)
		if !gatewayIDRe.MatchString(g.ID) || slices.Contains(ManualMethods, g.ID) || g.ID == "credit" || g.ID == "free" {
			return bad(f+"id", "2 to 20 lower-case letters, digits or dashes, starting with a letter, and not a built-in way to pay")
		}
		if slices.ContainsFunc(out, func(o Gateway) bool { return o.ID == g.ID }) {
			return bad(f+"id", "used twice")
		}
		if g.Name == "" || len(g.Name) > 40 {
			return bad(f+"name", "1 to 40 characters")
		}
		b, builtin := builtinGateways[g.Kind]
		switch {
		case g.Kind != "" && !builtin:
			return bad(f+"kind", "mollie, razorpay or empty for a bridge")
		case builtin:
			g.URL = ""
		case !gatewayURLOK(g.URL):
			return bad(f+"url", "an https:// address (http:// only on this server: localhost or 127.0.0.1)")
		}
		var sealed []byte
		if old[g.ID].Kind == g.Kind { // another provider needs its own key
			sealed = old[g.ID].SecretSealed
		}
		if g.Secret != "" {
			if builtin && (!b.keyOK(g.Secret) || strings.ContainsAny(g.Secret, " \t\r\n")) {
				return bad(f+"secret", b.keyHint)
			}
			if len(g.Secret) < 16 {
				return bad(f+"secret", "at least 16 characters")
			}
			sealed = s.box.Seal([]byte(g.Secret), []byte(gatewayAD))
		}
		if len(sealed) == 0 && builtin {
			return bad(f+"secret", b.keyHint)
		}
		if len(sealed) == 0 {
			return bad(f+"secret", "the shared secret both sides sign with")
		}
		out = append(out, Gateway{ID: g.ID, Kind: g.Kind, Name: g.Name, URL: g.URL, SecretSealed: sealed})
	}
	st.Gateways = out
	return nil
}

func gatewayURLOK(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	h := u.Hostname()
	return u.Scheme == "https" || (u.Scheme == "http" && (h == "localhost" || h == "127.0.0.1" || h == "::1"))
}

// gateway is the store's gateway of this id and its secret.
func (s *Service) gateway(ctx context.Context, id string) (Gateway, string, error) {
	st, err := s.stored(ctx)
	if err != nil {
		return Gateway{}, "", err
	}
	for _, g := range st.Gateways {
		if g.ID == id {
			b, err := s.box.Open(g.SecretSealed, []byte(gatewayAD))
			return g, string(b), err
		}
	}
	return Gateway{}, "", noGateway(id)
}

func noGateway(id string) error {
	return apperr.NewConflict("no_gateway", "no payment gateway "+strconv.Quote(id)+" in this store")
}

// gatewayClient: a reseller's gateway may only be on a public address, so a reseller cannot make the panel call its own network.
func (s *Service) gatewayClient(ctx context.Context) *http.Client {
	if sellerOf(ctx) == "" {
		return s.hc
	}
	return &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{
		DialContext: (&net.Dialer{Timeout: 5 * time.Second, Control: netguard.Control(nil)}).DialContext,
	}}
}

func signGateway(secret string, body []byte, at time.Time) string {
	ts := strconv.FormatInt(at.Unix(), 10)
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(ts + "."))
	m.Write(body)
	return "t=" + ts + ",v1=" + hex.EncodeToString(m.Sum(nil))
}

// callGateway posts one signed request to a gateway and reads its JSON answer.
func (s *Service) callGateway(ctx context.Context, id string, in map[string]any, out any) error {
	g, secret, err := s.gateway(ctx, id)
	if err != nil {
		return err
	}
	err = s.postSigned(ctx, s.gatewayClient(ctx), g.Name, g.URL, secret, in, out)
	action, _ := in["action"].(string)
	order, _ := in["invoice"].(string)
	detail := "ok"
	if err != nil {
		detail = err.Error()
	} else if b, mErr := json.Marshal(out); mErr == nil {
		detail = string(b)
	}
	s.gwLog(ctx, id, "out", action, order, err == nil, detail, "")
	return err
}

// postSigned posts JSON signed with the secret to a bridge and reads its JSON answer; name is the bridge in error messages.
func (s *Service) postSigned(ctx context.Context, hc *http.Client, name, addr, secret string, in map[string]any, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, addr, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "XCP-bridge/1")
	req.Header.Set(sigHeader, signGateway(secret, body, s.now()))
	resp, err := hc.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("%s: %w", name, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s answered %d: %s", name, resp.StatusCode, truncate(strings.TrimSpace(string(b)), 200))
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("%s answered with no JSON", name)
	}
	return nil
}

// openGateway asks a gateway for the page where the buyer pays.
func (s *Service) openGateway(ctx context.Context, gw, orderID, email, name, cur string, amount int64) (string, error) {
	_, _, site, err := s.secrets(ctx)
	if err != nil {
		return "", err
	}
	g, key, err := s.gateway(ctx, gw)
	if err != nil {
		return "", err
	}
	callback := site + "/api/v1/store/gateways/" + gw + "/callback"
	if g.Kind != "" {
		addr, err := s.openBuiltin(ctx, g, key, gwOpen{
			OrderID: orderID, Email: email, Name: name, Currency: cur, Amount: amount, Now: s.now(),
			Return: s.storeLink(ctx, site, "invoice="+orderID+"&check=1"), Callback: callback + "?invoice=" + orderID,
		})
		if err != nil {
			s.log.Warn("gateway pay", "gateway", gw, "order", orderID, "error", err)
			return "", apperr.NewConflict("payments_failed", "the payment page could not be opened; pay by another way or try again later")
		}
		return addr, nil
	}
	var out struct {
		URL string `json:"url"`
	}
	err = s.callGateway(ctx, gw, map[string]any{
		"action": "pay", "invoice": orderID, "amount_minor": amount, "currency": cur, "email": email, "description": name,
		"return_url": s.storeLink(ctx, site, "invoice="+orderID), "callback_url": callback,
	}, &out)
	if err == nil && !strings.HasPrefix(out.URL, "https://") && !strings.HasPrefix(out.URL, "http://") {
		err = errors.New("no payment page in the answer")
	}
	if err != nil {
		s.log.Warn("gateway pay", "gateway", gw, "order", orderID, "error", err)
		return "", apperr.NewConflict("payments_failed", "the payment page could not be opened; pay by another way or try again later")
	}
	return out.URL, nil
}

// refundGateway asks a gateway to send money back; the key makes a retry the same refund.
func (s *Service) refundGateway(ctx context.Context, gw, orderID, ref string, amount int64, cur, idem string) (string, error) {
	g, key, err := s.gateway(ctx, gw)
	if err != nil {
		return "", err
	}
	if g.Kind != "" {
		got, err := builtinGateways[g.Kind].refund(ctx, s.gwCaller(g.Kind, key), ref, amount, cur, idem)
		detail := got
		if err != nil {
			detail = err.Error()
		}
		s.gwLog(ctx, gw, "out", "refund", orderID, err == nil, detail, "")
		return got, err
	}
	var out struct {
		Reference string `json:"reference"`
	}
	if err := s.callGateway(ctx, gw, map[string]any{
		"action": "refund", "invoice": orderID, "reference": ref, "amount_minor": amount, "currency": cur, "idempotency_key": idem,
	}, &out); err != nil {
		return "", err
	}
	return out.Reference, nil
}

// GatewayCallback is a gateway saying an invoice was paid. The invoice picks the store, the store's gateway its secret; then it is the same
// as Stripe's event: the amount must be the amount due, and the same event twice counts once.
func (s *Service) GatewayCallback(ctx context.Context, c auth.Client, gw string, body []byte, sig string) error {
	var ev struct {
		EventID     string `json:"event_id"`
		Invoice     string `json:"invoice"`
		Status      string `json:"status"`
		AmountMinor int64  `json:"amount_minor"`
		Currency    string `json:"currency"`
		Reference   string `json:"reference"`
	}
	if err := json.Unmarshal(body, &ev); err != nil || ev.Invoice == "" {
		return errSignature
	}
	ctx = s.byOrder(ctx, ev.Invoice)
	g, secret, err := s.gateway(ctx, gw)
	if err != nil || g.Kind != "" { // a built-in gateway is asked, never told
		return errSignature
	}
	if err := VerifySignature(secret, body, sig, s.now()); err != nil {
		return err
	}
	s.gwLog(ctx, gw, "in", "callback", ev.Invoice, true, string(body), "")
	if ev.Status == "failed" && ev.EventID != "" {
		var reason struct {
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(body, &reason)
		s.paymentFailed(ctx, gw, ev.Invoice, "gw:"+gw+":"+ev.EventID, truncate(reason.Reason, 200))
	}
	if ev.Status != "paid" {
		return nil // pending, failed: the invoice stays unpaid
	}
	if ev.EventID == "" || ev.Reference == "" || len(ev.Reference) > 200 {
		return errors.New("a paid event needs event_id and reference")
	}
	if _, err := s.db.W.ExecContext(ctx, `UPDATE orders SET payment_intent = ? WHERE id = ? AND status = ?`, "gw:"+gw+":"+ev.Reference, ev.Invoice, AwaitingPayment); err != nil {
		return err
	}
	return s.markPaidWith(ctx, c, system, ev.Invoice, "gw:"+gw+":"+ev.EventID, "", ev.AmountMinor, ev.Currency, payInfo{Method: gw, Reference: ev.Reference})
}
