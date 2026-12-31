package httpapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/billing"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// The storefront (ADR-0127): public pages for visitors, admin pages for prices, keys and orders.

// sellerCtx is the store a public request names with ?seller= (a reseller's username); none is the admins' store (ADR-0182).
func (s *Server) sellerCtx(r *http.Request) (context.Context, error) {
	return s.Billing.Seller(r.Context(), r.URL.Query().Get("seller"))
}

func (s *Server) storePlans(w http.ResponseWriter, r *http.Request) error {
	ctx, err := s.sellerCtx(r)
	if err != nil {
		return err
	}
	pl, err := s.Billing.Catalogue(ctx)
	if err != nil {
		return err
	}
	// A package sold only by its link is in the list when the link names it (ADR-0215).
	if id := r.URL.Query().Get("package"); id != "" {
		if p, err := s.Billing.CataloguePlan(ctx, id); err == nil && p.Hidden {
			pl = append(pl, p)
		}
	}
	pg, err := s.Billing.StorePage(ctx)
	if err != nil {
		return err
	}
	pt, err := s.Zones.Pointing(ctx, billing.SellerID(ctx))
	if err != nil {
		return err
	}
	ad, err := s.Billing.StoreAddons(ctx)
	if err != nil {
		return err
	}
	cur, err := s.Billing.StoreCurrencies(ctx)
	if err != nil {
		return err
	}
	bu, err := s.Billing.StoreBundles(ctx)
	if err != nil {
		return err
	}
	of, err := s.Offered.Domains(ctx)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"offered": of, "items": pl, "page": pg, "pointing": pt, "addons": ad, "currencies": cur, "bundles": bu})
	return nil
}

func (s *Server) storeOrder(w http.ResponseWriter, r *http.Request) error {
	var in billing.OrderInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	ctx, err := s.sellerCtx(r)
	if err != nil {
		return err
	}
	in.LinkLogin = s.signedInCustomer(r)
	res, err := s.Billing.Place(ctx, client(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, res)
	return nil
}

// signedInCustomer is the customer's login when the store page is used while signed in, with the CSRF header that proves the page is
// ours; "" otherwise. Their new account is then linked to that login (ADR-0207).
func (s *Server) signedInCustomer(r *http.Request) string {
	c, err := r.Cookie(s.cookieName)
	if err != nil || c.Value == "" || !auth.CheckCSRF(c.Value, r.Header.Get("X-CSRF-Token")) {
		return ""
	}
	p, err := s.Auth.Authenticate(r.Context(), c.Value)
	if err != nil || p.Login.Role != store.RoleUser || p.Session.ImpersonatorID != "" {
		return ""
	}
	return p.Login.ID
}

func (s *Server) storeOrderStatus(w http.ResponseWriter, r *http.Request) error {
	st, err := s.Billing.PublicStatus(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": st})
	return nil
}

// storeCheckPayment is a buyer coming back from a built-in gateway (ADR-0254).
func (s *Server) storeCheckPayment(w http.ResponseWriter, r *http.Request) error {
	st, err := s.Billing.CheckGateways(r.Context(), client(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": st})
	return nil
}

// storeWebhook reads the raw body: the signature is over exactly these bytes.
func (s *Server) storeWebhook(w http.ResponseWriter, r *http.Request) error {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		return err
	}
	ctx, err := s.sellerCtx(r)
	if err != nil {
		return err
	}
	if err := s.Billing.Webhook(ctx, client(r), body, r.Header.Get("Stripe-Signature")); err != nil {
		return newAPIError(http.StatusBadRequest, "bad_webhook", err.Error())
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// storeGatewayCallback is a payment gateway's signed event (ADR-0210); the invoice in it picks the store.
func (s *Server) storeGatewayCallback(w http.ResponseWriter, r *http.Request) error {
	if id := r.URL.Query().Get("invoice"); id != "" { // a built-in gateway (ADR-0254): the message is only a hint to ask it
		if _, err := s.Billing.CheckGateways(r.Context(), client(r), id); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err // the provider sends it again
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		return err
	}
	if err := s.Billing.GatewayCallback(r.Context(), client(r), r.PathValue("gateway"), body, r.Header.Get("X-XCP-Signature")); err != nil {
		return newAPIError(http.StatusBadRequest, "bad_callback", err.Error())
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) getBillingSettings(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.GetSettings(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putBillingSettings(w http.ResponseWriter, r *http.Request) error {
	var in billing.SettingsInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Billing.SaveSettings(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) listBillingPrices(w http.ResponseWriter, r *http.Request) error {
	pl, err := s.Billing.Prices(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": pl})
	return nil
}

func (s *Server) putBillingPrice(w http.ResponseWriter, r *http.Request) error {
	var in billing.PriceInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Billing.SetPrice(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) listBillingOrders(w http.ResponseWriter, r *http.Request) error {
	os, err := s.Billing.Orders(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": os})
	return nil
}

func (s *Server) markOrderPaid(w http.ResponseWriter, r *http.Request) error {
	var in billing.MarkPaidInput
	if r.ContentLength != 0 { // no body: a bank transfer of the amount due, as before
		if err := decodeJSON(w, r, &in); err != nil {
			return err
		}
	}
	if err := s.Billing.MarkPaid(r.Context(), client(r), principal(r), r.PathValue("id"), in); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) retryOrder(w http.ResponseWriter, r *http.Request) error {
	if err := s.Billing.Retry(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) storeRenew(w http.ResponseWriter, r *http.Request) error {
	var in billing.RenewInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	res, err := s.Billing.Renew(r.Context(), client(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, res)
	return nil
}

func (s *Server) listSubscriptions(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Billing.Subscriptions(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) putSubscription(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		PaidUntil   *time.Time `json:"paid_until"`
		AmountMinor *int64     `json:"amount_minor"` // ADR-0231: the customer's own renewal price
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	if in.PaidUntil != nil {
		if err := s.Billing.SetPaidUntil(r.Context(), client(r), principal(r), r.PathValue("id"), *in.PaidUntil); err != nil {
			return err
		}
	}
	if in.AmountMinor != nil {
		if err := s.Billing.SetSubscriptionPrice(r.Context(), client(r), principal(r), r.PathValue("id"), *in.AmountMinor); err != nil {
			return err
		}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) deleteSubscription(w http.ResponseWriter, r *http.Request) error {
	if err := s.Billing.CancelSubscription(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) storeReceipt(w http.ResponseWriter, r *http.Request) error {
	x, err := s.Billing.Receipt(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, x)
	return nil
}

func (s *Server) refundOrder(w http.ResponseWriter, r *http.Request) error {
	var in billing.RefundInput
	if r.ContentLength != 0 { // the body is optional: none refunds to the card or PayPal
		if err := decodeJSON(w, r, &in); err != nil {
			return err
		}
	}
	if err := s.Billing.Refund(r.Context(), client(r), principal(r), r.PathValue("id"), in); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) myBilling(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.Billing(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) myRenew(w http.ResponseWriter, r *http.Request) error {
	res, err := s.Billing.RenewMine(r.Context(), client(r), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, res)
	return nil
}

func (s *Server) cancelMine(w http.ResponseWriter, r *http.Request) error {
	if err := s.Billing.SetCancelled(r.Context(), client(r), principal(r), true); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) resumeMine(w http.ResponseWriter, r *http.Request) error {
	if err := s.Billing.SetCancelled(r.Context(), client(r), principal(r), false); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) setMyPlan(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		PackageID string `json:"package_id"`
		Cycle     string `json:"cycle"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	if err := s.Billing.SetNextPlan(r.Context(), client(r), principal(r), in.PackageID, in.Cycle); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) searchDomain(w http.ResponseWriter, r *http.Request) error {
	res, err := s.Billing.SearchDomain(r.Context(), client(r), r.URL.Query().Get("name"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

func (s *Server) orderDomain(w http.ResponseWriter, r *http.Request) error {
	var in billing.DomainOrderInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	res, err := s.Billing.PlaceDomain(r.Context(), client(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, res)
	return nil
}

func (s *Server) listDomainPrices(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Billing.DomainPrices(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) listDomainRegistrations(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Billing.DomainRegistrations(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

// getDomainNameservers and putDomainNameservers serve both the admin's and the owning customer's routes; the service checks who may.
func (s *Server) getDomainNameservers(w http.ResponseWriter, r *http.Request) error {
	ns, err := s.Billing.DomainNameservers(r.Context(), principal(r), r.PathValue("domain"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"nameservers": ns})
	return nil
}

func (s *Server) putDomainProtection(w http.ResponseWriter, r *http.Request) error {
	var in billing.DomainProtection
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Billing.SetDomainProtection(r.Context(), client(r), principal(r), r.PathValue("domain"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) domainAuthCode(w http.ResponseWriter, r *http.Request) error {
	code, err := s.Billing.DomainAuthCode(r.Context(), client(r), principal(r), r.PathValue("domain"))
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"auth_code": code})
	return nil
}

func (s *Server) putDomainContact(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Contact billing.Profile `json:"contact"`
		Email   string          `json:"email"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	if err := s.Billing.SetDomainContact(r.Context(), client(r), principal(r), r.PathValue("domain"), in.Contact, in.Email); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) putDomainNameservers(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Nameservers []string `json:"nameservers"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	ns, err := s.Billing.SetDomainNameservers(r.Context(), client(r), principal(r), r.PathValue("domain"), in.Nameservers)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"nameservers": ns})
	return nil
}

func (s *Server) getTransferCode(w http.ResponseWriter, r *http.Request) error {
	code, err := s.Billing.TransferCode(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]string{"auth_code": code})
	return nil
}

func (s *Server) listMyDomains(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Billing.MyDomains(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) listAffiliates(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Billing.Affiliates(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) payOutAffiliate(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Billing.PayOutAffiliate(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) getMyAffiliate(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.MyAffiliate(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) joinAffiliates(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.JoinAffiliates(r.Context(), client(r), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putDomainPrice(w http.ResponseWriter, r *http.Request) error {
	var in billing.DomainPrice
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	in.TLD = r.PathValue("tld")
	v, err := s.Billing.SetDomainPrice(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) deleteDomainPrice(w http.ResponseWriter, r *http.Request) error {
	if err := s.Billing.DeleteDomainPrice(r.Context(), client(r), principal(r), r.PathValue("tld")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) markDomainRegistered(w http.ResponseWriter, r *http.Request) error {
	if err := s.Billing.MarkRegistered(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) billingSummary(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.Summary(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) clearDispute(w http.ResponseWriter, r *http.Request) error {
	if err := s.Billing.ClearDispute(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// Billing details (ADR-0170).

func (s *Server) getMyBillingProfile(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.MyProfile(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putMyBillingProfile(w http.ResponseWriter, r *http.Request) error {
	var in billing.Profile
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Billing.SetMyProfile(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) exportCustomer(w http.ResponseWriter, r *http.Request, accountID string) error {
	v, err := s.Billing.ExportCustomer(r.Context(), principal(r), accountID)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Disposition", `attachment; filename="customer-data.json"`)
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) exportAccountCustomer(w http.ResponseWriter, r *http.Request) error {
	return s.exportCustomer(w, r, r.PathValue("id"))
}

func (s *Server) getMyCard(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.MyCard(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"card": v})
	return nil
}

func (s *Server) removeMyCard(w http.ResponseWriter, r *http.Request) error {
	if err := s.Billing.RemoveMyCard(r.Context(), client(r), principal(r)); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) exportMyData(w http.ResponseWriter, r *http.Request) error {
	return s.exportCustomer(w, r, principal(r).Login.AccountID)
}

func (s *Server) accountTimeline(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.Timeline(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": v})
	return nil
}

func (s *Server) eraseCustomer(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Email string `json:"email"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Billing.EraseCustomer(r.Context(), client(r), principal(r), in.Email)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) getAccountBillingProfile(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.AccountProfile(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putAccountBillingProfile(w http.ResponseWriter, r *http.Request) error {
	var in billing.Profile
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Billing.SetAccountProfile(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

// Invoices, payment and credit (ADR-0171).

func (s *Server) storeInvoice(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.Invoice(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) storeInvoicePDF(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.Invoice(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	name := "invoice-" + v.ID + ".pdf"
	if v.Number > 0 {
		name = "invoice-" + strconv.FormatInt(v.Number, 10) + ".pdf"
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, err = w.Write(billing.InvoicePDF(v)) //nolint:gosec // G705: a PDF sent as application/pdf with nosniff, not HTML
	return err
}

func (s *Server) storeCreditNotePDF(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.Invoice(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	no, _ := strconv.ParseInt(r.PathValue("number"), 10, 64)
	b, ok := billing.CreditNotePDF(v, no)
	if no <= 0 || !ok {
		return store.ErrNotFound
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="credit-note-`+strconv.FormatInt(no, 10)+`.pdf"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, err = w.Write(b) //nolint:gosec // G705: a PDF sent as application/pdf with nosniff, not HTML
	return err
}

func (s *Server) storePay(w http.ResponseWriter, r *http.Request) error {
	var in billing.PayInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	res, err := s.Billing.Pay(r.Context(), client(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, res)
	return nil
}

func (s *Server) storePayPalCapture(w http.ResponseWriter, r *http.Request) error {
	st, err := s.Billing.CapturePayPal(r.Context(), client(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": st})
	return nil
}

func (s *Server) cancelInvoice(w http.ResponseWriter, r *http.Request) error {
	if err := s.Billing.CancelInvoice(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) editInvoice(w http.ResponseWriter, r *http.Request) error {
	var in billing.EditInvoiceInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Billing.EditInvoice(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) getAccountCredit(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.AccountCredit(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) addAccountCredit(w http.ResponseWriter, r *http.Request) error {
	var in billing.CreditInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Billing.AddCredit(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) useMyCredit(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.UseMyCredit(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) listCoupons(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Billing.Coupons(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) putCoupon(w http.ResponseWriter, r *http.Request) error {
	var in billing.Coupon
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	in.Code = r.PathValue("code")
	v, err := s.Billing.SaveCoupon(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) deleteCoupon(w http.ResponseWriter, r *http.Request) error {
	if err := s.Billing.DeleteCoupon(r.Context(), client(r), principal(r), r.PathValue("code")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) storeQuote(w http.ResponseWriter, r *http.Request) error {
	var in billing.QuoteInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	ctx, err := s.sellerCtx(r)
	if err != nil {
		return err
	}
	v, err := s.Billing.Quote(ctx, client(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) createInvoice(w http.ResponseWriter, r *http.Request) error {
	var in billing.ManualInvoiceInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Billing.CreateInvoice(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, v)
	return nil
}

// Billable items (ADR-0255).

func (s *Server) listBillableItems(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.Items(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": v})
	return nil
}

func (s *Server) addBillableItem(w http.ResponseWriter, r *http.Request) error {
	var in billing.ItemInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Billing.AddItem(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, v)
	return nil
}

func (s *Server) deleteBillableItem(w http.ResponseWriter, r *http.Request) error {
	if err := s.Billing.DeleteItem(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) invoiceBillableItems(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.InvoiceItems(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, v)
	return nil
}

func (s *Server) upgradeMine(w http.ResponseWriter, r *http.Request) error {
	var in billing.UpgradeInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Billing.UpgradeMine(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, v)
	return nil
}

func (s *Server) downgradeMine(w http.ResponseWriter, r *http.Request) error {
	var in billing.UpgradeInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Billing.DowngradeMine(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) listAddons(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Billing.Addons(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) listDeliveries(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Billing.Deliveries(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) deliver(w http.ResponseWriter, r *http.Request) error {
	var in billing.DeliverInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	if err := s.Billing.Deliver(r.Context(), client(r), principal(r), r.PathValue("id"), in); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) saveAddon(w http.ResponseWriter, r *http.Request) error {
	var in billing.Addon
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	in.ID = r.PathValue("id") // empty on POST: a new one
	v, err := s.Billing.SaveAddon(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) deleteAddon(w http.ResponseWriter, r *http.Request) error {
	if err := s.Billing.DeleteAddon(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) accountAddons(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Billing.AccountAddons(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) myAddons(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.AddonsMine(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) buyAddon(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		AddonID string `json:"addon_id"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Billing.BuyAddon(r.Context(), client(r), principal(r), in.AddonID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, v)
	return nil
}

func (s *Server) cancelMyAddon(w http.ResponseWriter, r *http.Request) error {
	if err := s.Billing.CancelMyAddon(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// reportRange reads ?from= and ?to= (dates, UTC); to is the last day counted. By default: this year so far.
func reportRange(r *http.Request, now time.Time) (time.Time, time.Time, error) {
	from := time.Date(now.Year(), 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
	if v := r.URL.Query().Get("from"); v != "" {
		t, err := time.Parse(time.DateOnly, v)
		if err != nil {
			return from, to, &validate.Error{Field: "from", Code: validate.CodeFormat, Message: "a date such as 2026-01-01"}
		}
		from = t
	}
	if v := r.URL.Query().Get("to"); v != "" {
		t, err := time.Parse(time.DateOnly, v)
		if err != nil {
			return from, to, &validate.Error{Field: "to", Code: validate.CodeFormat, Message: "a date such as 2026-12-31"}
		}
		to = t.AddDate(0, 0, 1)
	}
	return from, to, nil
}

func (s *Server) billingReport(w http.ResponseWriter, r *http.Request) error {
	from, to, err := reportRange(r, time.Now().UTC())
	if err != nil {
		return err
	}
	v, err := s.Billing.Report(r.Context(), principal(r), from, to)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) billingInsights(w http.ResponseWriter, r *http.Request) error {
	from, to, err := reportRange(r, time.Now().UTC())
	if err != nil {
		return err
	}
	v, err := s.Billing.Insights(r.Context(), principal(r), from, to)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) billingReportPDF(w http.ResponseWriter, r *http.Request) error {
	from, to, err := reportRange(r, time.Now().UTC())
	if err != nil {
		return err
	}
	rep, err := s.Billing.Report(r.Context(), principal(r), from, to)
	if err != nil {
		return err
	}
	in, err := s.Billing.Insights(r.Context(), principal(r), from, to)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="report-`+from.Format(time.DateOnly)+`-`+to.AddDate(0, 0, -1).Format(time.DateOnly)+`.pdf"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, err = w.Write(billing.ReportPDF(rep, in)) //nolint:gosec // G705: a PDF sent as application/pdf with nosniff, not HTML
	return err
}

func (s *Server) billingReconcile(w http.ResponseWriter, r *http.Request) error {
	from, to, err := reportRange(r, time.Now().UTC())
	if err != nil {
		return err
	}
	v, err := s.Billing.Reconcile(r.Context(), principal(r), from, to)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) billingBulk(w http.ResponseWriter, r *http.Request) error {
	var in billing.BulkInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Billing.Bulk(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": v})
	return nil
}

func (s *Server) billingInvoicesCSV(w http.ResponseWriter, r *http.Request) error {
	from, to, err := reportRange(r, time.Now().UTC())
	if err != nil {
		return err
	}
	var buf bytes.Buffer // written whole, so an error is still a proper problem response
	if err := s.Billing.InvoicesCSV(r.Context(), principal(r), from, to, &buf); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="invoices-`+from.Format(time.DateOnly)+`-`+to.AddDate(0, 0, -1).Format(time.DateOnly)+`.csv"`)
	_, err = w.Write(buf.Bytes())
	return err
}

func (s *Server) listCustomerGroups(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Billing.CustomerGroups(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) saveCustomerGroup(w http.ResponseWriter, r *http.Request) error {
	var in billing.CustomerGroup
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	in.ID = r.PathValue("id")
	g, err := s.Billing.SaveCustomerGroup(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, g)
	return nil
}

func (s *Server) deleteCustomerGroup(w http.ResponseWriter, r *http.Request) error {
	if err := s.Billing.DeleteCustomerGroup(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) getCustomerMeta(w http.ResponseWriter, r *http.Request) error {
	m, err := s.Billing.CustomerMetaOf(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, m)
	return nil
}

func (s *Server) putCustomerMeta(w http.ResponseWriter, r *http.Request) error {
	var in billing.CustomerMetaInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	m, err := s.Billing.SetCustomerMeta(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, m)
	return nil
}

func (s *Server) listDuplicates(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Billing.Duplicates(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) getMyAddresses(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Billing.MyAddresses(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) putMyAddresses(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Items []billing.Address `json:"items"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	l, err := s.Billing.SetMyAddresses(r.Context(), client(r), principal(r), in.Items)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) listDownloads(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Billing.Downloads(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

// addDownload takes the file as the raw body and what describes it in the query (ADR-0234).
func (s *Server) addDownload(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
	d, err := s.Billing.AddDownload(r.Context(), client(r), principal(r), billing.DownloadInput{
		Title: q.Get("title"), Description: q.Get("description"), FileName: q.Get("file_name"), PackageID: q.Get("package_id"), AddonID: q.Get("addon_id"),
	}, http.MaxBytesReader(w, r.Body, billing.MaxDownload+1))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, d)
	return nil
}

func (s *Server) deleteDownload(w http.ResponseWriter, r *http.Request) error {
	if err := s.Billing.DeleteDownload(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) myDownloads(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Billing.MyDownloads(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) myDownload(w http.ResponseWriter, r *http.Request) error {
	name, data, err := s.Billing.MyDownload(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	_, err = w.Write(data) //nolint:gosec // G705: sent as an octet-stream attachment with nosniff, not rendered
	return err
}

func (s *Server) listQuotes(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Billing.Quotes(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) offerQuote(w http.ResponseWriter, r *http.Request) error {
	var in billing.QuoteOfferInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	q, err := s.Billing.OfferQuote(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, q)
	return nil
}

func (s *Server) withdrawQuote(w http.ResponseWriter, r *http.Request) error {
	if err := s.Billing.WithdrawQuote(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) myQuotes(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Billing.MyQuotes(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) decideQuote(accept bool) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		q, err := s.Billing.DecideQuote(r.Context(), client(r), principal(r), r.PathValue("id"), accept)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, q)
		return nil
	}
}

func (s *Server) listBundles(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Billing.Bundles(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) saveBundle(w http.ResponseWriter, r *http.Request) error {
	var in billing.Bundle
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	in.ID = r.PathValue("id")
	b, err := s.Billing.SaveBundle(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, b)
	return nil
}

func (s *Server) deleteBundle(w http.ResponseWriter, r *http.Request) error {
	if err := s.Billing.DeleteBundle(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
