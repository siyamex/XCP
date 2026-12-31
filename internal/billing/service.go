// Package billing is the storefront (ADR-0127): packages for sale, orders, Stripe Checkout and the account that a paid order becomes.
package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/siyamex/XCP/internal/accounts"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Order statuses.
const (
	AwaitingPayment = "awaiting_payment"
	Paid            = "paid"
	Active          = "active"
	NeedsAttention  = "needs_attention"
)

// JobProvision turns a paid order into an account.
const JobProvision = "billing.provision"

const (
	settingKey = "billing.stripe"
	secretAD   = "billing.stripe"
	orderAD    = "billing.order"
	// maxOpenOrders caps unpaid orders made in the last hour, so the public form cannot fill the database or Stripe.
	maxOpenOrders = 200
)

// Provisioner makes accounts (accounts.Service).
type Provisioner interface {
	Create(ctx context.Context, c auth.Client, p *auth.Principal, in accounts.CreateInput) (accounts.Account, error)
	Suspend(ctx context.Context, c auth.Client, p *auth.Principal, id, reason string) (accounts.Account, error)
	Unsuspend(ctx context.Context, c auth.Client, p *auth.Principal, id string) (accounts.Account, error)
	Get(ctx context.Context, p *auth.Principal, id string) (accounts.Account, error)
	Terminate(ctx context.Context, c auth.Client, p *auth.Principal, id, confirm string) (accounts.Account, error)
	Update(ctx context.Context, c auth.Client, p *auth.Principal, id string, in accounts.UpdateInput) (accounts.Account, error)
	ApplyNow(ctx context.Context, accountID string) error // re-applies limits after an add-on starts or ends
}

// Service is the storefront.
type Service struct {
	db        *store.DB
	audit     *audit.Recorder
	jobs      *jobs.Queue
	box       *secretbox.Box
	accts     Provisioner
	log       *slog.Logger
	hc        *http.Client
	api       string
	mail      func(ctx context.Context, to, subject, body string) error                   // nil: no emails
	mailFiles func(ctx context.Context, to, subject, body string, files []MailFile) error // emails with the invoice PDF (ADR-0219)
	lim       *auth.Limiter                                                               // per client address: every order or renewal request counts
	rdap      *rdap
	now       func() time.Time
	limits    func(ctx context.Context, packageID, accountID string) (plans.Limits, error) // nil: traffic is not charged (ADR-0255)
	offered   func(ctx context.Context, name string) (bool, error)                         // nil: no free subdomains (ADR-0261)
	event     func(ctx context.Context, sellerID, ev string, data map[string]any)          // nil: no webhooks (ADR-0190)
	// paypalAPI and registrarAPI replace PayPal's and the registrar's addresses (tests).
	paypalAPI    string
	registrarAPI string
	gatewayBase  string // the built-in gateways' (tests)
	ratesAPI     string // the ECB's rates (tests)
	viesAPI      string // VIES's address (tests)
	vies         viesCache
}

// UseRegistrarAPI points registrar calls at another address ("" for the registrar's own).
func (s *Service) UseRegistrarAPI(base string) { s.registrarAPI = base }

// UseRatesAPI replaces the ECB's exchange rates address (tests).
func (s *Service) UseRatesAPI(addr string) { s.ratesAPI = addr }

// UsePayPalAPI points PayPal calls at another address ("" for PayPal's own).
func (s *Service) UsePayPalAPI(base string) { s.paypalAPI = strings.TrimRight(base, "/") }

// NewService returns the storefront; api is Stripe's address ("" for the real one).
func NewService(db *store.DB, rec *audit.Recorder, q *jobs.Queue, box *secretbox.Box, accts Provisioner, api string, log *slog.Logger) *Service {
	if api == "" {
		api = StripeAPI
	}
	return &Service{
		db: db, audit: rec, jobs: q, box: box, accts: accts, log: log, api: api, now: time.Now,
		hc:   &http.Client{Timeout: 20 * time.Second},
		lim:  auth.NewLimiter(20, 10*time.Minute, 10*time.Minute),
		rdap: &rdap{hc: &http.Client{Timeout: 8 * time.Second}, bootURL: rdapBootstrap},
	}
}

// UseOffered sets who checks the names below the provider's own domains.
func (s *Service) UseOffered(check func(ctx context.Context, name string) (bool, error)) {
	s.offered = check
}

// UseEvents sets where store events (order.paid, invoice.overdue) go: the seller's webhooks.
func (s *Service) UseEvents(f func(ctx context.Context, sellerID, ev string, data map[string]any)) {
	s.event = f
}

func (s *Service) emit(ctx context.Context, ev string, data map[string]any) {
	if s.event != nil {
		s.event(ctx, sellerOf(ctx), ev, data)
	}
}

// UseMail sets how customers are written to: welcome, reminder before the end, suspension, thanks for a renewal.
func (s *Service) UseMail(f func(ctx context.Context, to, subject, body string) error) { s.mail = f }

// MailFile is a file attached to a store email.
type MailFile struct {
	Name, Type string
	Data       []byte
}

// UseMailFiles sets how an email about an invoice is sent with the invoice's PDF attached (ADR-0219); without it, it is sent plain.
func (s *Service) UseMailFiles(f func(ctx context.Context, to, subject, body string, files []MailFile) error) {
	s.mailFiles = f
}

// JobMail sends one of the store's emails; the queue retries it while the mail server is down (B8).
const JobMail = "billing.mail"

// mailJob sends a queued email; an error makes the queue try again later, and the last failure marks the email failed.
func (s *Service) mailJob(ctx context.Context, j *jobs.Job, _ jobs.Reporter) (any, error) {
	var in struct{ ID string }
	if err := json.Unmarshal(j.Payload, &in); err != nil {
		return nil, err
	}
	var to, subject, body, status, orderID, seller string
	if err := s.db.R.QueryRowContext(ctx, `SELECT to_addr, subject, body, status, order_id, seller_id FROM billing_emails WHERE id = ?`, in.ID).Scan(&to, &subject, &body, &status, &orderID, &seller); err != nil {
		return nil, err
	}
	if status == "sent" || s.mail == nil {
		return nil, nil
	}
	send := s.mail
	if orderID != "" && s.mailFiles != nil {
		if inv, err := s.Invoice(withSeller(ctx, seller), orderID); err == nil {
			name := "invoice-" + inv.ID + ".pdf"
			if inv.Number > 0 {
				name = "invoice-" + strconv.FormatInt(inv.Number, 10) + ".pdf"
			}
			files := []MailFile{{Name: name, Type: "application/pdf", Data: InvoicePDF(inv)}}
			send = func(ctx context.Context, to, subject, body string) error {
				return s.mailFiles(ctx, to, subject, body, files)
			}
		}
	}
	if err := send(ctx, to, subject, body); err != nil {
		st := "queued"
		if j.Attempts >= j.MaxAttempts {
			st = "failed"
		}
		_, _ = s.db.W.ExecContext(ctx, `UPDATE billing_emails SET attempts = attempts + 1, error = ?, status = ? WHERE id = ?`, err.Error(), st, in.ID)
		return nil, err
	}
	_, err := s.db.W.ExecContext(ctx, `UPDATE billing_emails SET attempts = attempts + 1, error = '', status = 'sent', sent_at = ? WHERE id = ?`, store.FormatTime(s.now()), in.ID)
	return nil, err
}

// storeURL is the public store page, "" until the address is saved.
func (s *Service) storeURL(ctx context.Context) string {
	if _, _, site, err := s.secrets(ctx); err == nil && site != "" {
		return s.storeLink(ctx, site, "")
	}
	return ""
}

// RegisterJobs adds the job handler.
func (s *Service) RegisterJobs(w *jobs.Worker) {
	w.Register(JobProvision, 2, s.provisionJob)
	w.Register(JobRenewals, 1, s.renewalsJob)
	w.Register(JobMail, 2, s.mailJob)
	w.Register(JobPayPalSweep, 1, s.paypalSweepJob)
	w.Register(JobFulfil, 2, s.fulfilJob)
}

var system = &auth.Principal{Login: &store.Login{ID: "system", Role: store.RoleAdmin}, Session: &store.Session{}}

// owner is who makes and manages the store's accounts: the reseller whose store it is, or else the oldest active admin (the account and
// its login need a real login as their creator, a foreign key, and "system" is not one).
func (s *Service) owner(ctx context.Context) (*auth.Principal, error) {
	var id string
	if sid := sellerOf(ctx); sid != "" {
		if err := s.db.R.QueryRowContext(ctx, `SELECT id FROM logins WHERE id = ? AND role = 'reseller' AND status = 'active'`, sid).Scan(&id); err != nil {
			return nil, fmt.Errorf("the reseller who sold this cannot manage accounts now: %w", err)
		}
		return &auth.Principal{Login: &store.Login{ID: id, Role: store.RoleReseller}, Session: &store.Session{}}, nil
	}
	err := s.db.R.QueryRowContext(ctx, `SELECT id FROM logins WHERE role = 'admin' AND status = 'active' ORDER BY created_at, id LIMIT 1`).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("no admin login to own the new account: %w", err)
	}
	return &auth.Principal{Login: &store.Login{ID: id, Role: store.RoleAdmin}, Session: &store.Session{}}, nil
}

func admin(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return apperr.ErrForbidden
	}
	return nil
}

func bad(field, msg string) error {
	return &validate.Error{Field: field, Code: validate.CodeFormat, Message: msg}
}

func event(c auth.Client, p *auth.Principal, action, target string, d map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "order", TargetID: target, Details: d,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

// ---- prices ----

// Plan is a package as the public store shows it.
type Plan struct {
	PackageID  string            `json:"package_id"`
	Name       string            `json:"name"`
	PriceMinor int64             `json:"price_minor"`
	Currency   string            `json:"currency"`
	ForSale    bool              `json:"for_sale"`
	Cycle      string            `json:"cycle"`  // the default cycle, whose price is PriceMinor
	Limits     map[string]*int64 `json:"limits"` // what the package gives: a number, or null for unlimited
	Blurb      string            `json:"blurb"`
	Cycles     []CyclePrice      `json:"cycles"` // every cycle it is sold on (ADR-0170)
	// ADR-0215.
	Category        string  `json:"category"`
	SetupMinor      int64   `json:"setup_minor"`       // charged once, with the first invoice
	Hidden          bool    `json:"hidden"`            // on sale but not listed: ordered by its link
	TrialDays       int     `json:"trial_days"`        // the first days are free; the first invoice comes when they end
	Stock           int     `json:"stock"`             // -1: no limit
	OncePerCustomer bool    `json:"once_per_customer"` // one order per email address
	Approval        bool    `json:"approval"`          // a person approves each paid order before it is set up
	Fields          []Field `json:"fields"`            // questions asked with the order
	OverMinor       int64   `json:"over_minor"`        // each started GB of traffic over the monthly limit; 0: not charged (ADR-0255)
}

func (s *Service) plans(ctx context.Context, onlyForSale bool, packageID string) ([]Plan, error) {
	q := `SELECT p.id, p.name, p.limits, COALESCE(s.price_minor, 0), COALESCE(s.currency, 'usd'), COALESCE(s.for_sale, 0), COALESCE(s.blurb, ''), COALESCE(s.cycle, 'once'),
		COALESCE(s.category, ''), COALESCE(s.setup_minor, 0), COALESCE(s.hidden, 0), COALESCE(s.trial_days, 0), COALESCE(s.stock, -1), COALESCE(s.once_per_customer, 0), COALESCE(s.approval, 0), COALESCE(s.fields, '[]'), COALESCE(s.over_minor, 0)
		FROM packages p LEFT JOIN store_prices s ON s.package_id = p.id
		WHERE COALESCE(p.owner_id, '') = ? AND (? = '' OR p.id = ?) AND (? = 0 OR s.for_sale = 1) ORDER BY p.name`
	sale := 0
	if onlyForSale {
		sale = 1
	}
	rows, err := s.db.R.QueryContext(ctx, q, sellerOf(ctx), packageID, packageID, sale)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Plan{}
	for rows.Next() {
		var p Plan
		var lim, fields string
		if err := rows.Scan(&p.PackageID, &p.Name, &lim, &p.PriceMinor, &p.Currency, &p.ForSale, &p.Blurb, &p.Cycle,
			&p.Category, &p.SetupMinor, &p.Hidden, &p.TrialDays, &p.Stock, &p.OncePerCustomer, &p.Approval, &fields, &p.OverMinor); err != nil {
			return nil, err
		}
		p.Fields = []Field{}
		_ = json.Unmarshal([]byte(fields), &p.Fields)
		p.Limits = showLimits(lim)
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range out {
		cs, err := s.cycles(ctx, out[i].PackageID)
		if err != nil {
			return nil, err
		}
		if len(cs) == 0 { // never priced: its default
			cs = []CyclePrice{{Cycle: out[i].Cycle, PriceMinor: out[i].PriceMinor}}
		}
		out[i].Cycles = cs
	}
	return out, nil
}

// Catalogue is what a visitor may buy: the hidden packages are left out, and are ordered by their link (ADR-0215).
func (s *Service) Catalogue(ctx context.Context) ([]Plan, error) {
	pl, err := s.plans(ctx, true, "")
	return slices.DeleteFunc(pl, func(p Plan) bool { return p.Hidden }), err
}

// CataloguePlan is one package for sale, hidden or not, for its own order link.
func (s *Service) CataloguePlan(ctx context.Context, id string) (Plan, error) {
	pl, err := s.plans(ctx, true, id)
	if err == nil && len(pl) == 0 {
		err = store.ErrNotFound
	}
	if err != nil {
		return Plan{}, err
	}
	return pl[0], nil
}

// Prices lists every package of the admin's or reseller's store with its price.
func (s *Service) Prices(ctx context.Context, p *auth.Principal) ([]Plan, error) {
	ctx, err := scope(ctx, p)
	if err != nil {
		return nil, err
	}
	return s.plans(ctx, false, "")
}

// PriceInput sets one package's price.
type PriceInput struct {
	PriceMinor int64  `json:"price_minor"`
	Currency   string `json:"currency"`
	ForSale    bool   `json:"for_sale"`
	Blurb      string `json:"blurb"`
	Cycle      string `json:"cycle"` // once (default), monthly or yearly
	// Cycles, when given, are every cycle the package is sold on with their prices; the first is the default and replaces PriceMinor and Cycle.
	Cycles []CyclePrice `json:"cycles,omitempty"`
	// ADR-0215; nil keeps what is saved.
	Category        *string  `json:"category,omitempty"`
	SetupMinor      *int64   `json:"setup_minor,omitempty"`
	Hidden          *bool    `json:"hidden,omitempty"`
	TrialDays       *int     `json:"trial_days,omitempty"`
	Stock           *int     `json:"stock,omitempty"`
	OncePerCustomer *bool    `json:"once_per_customer,omitempty"`
	Approval        *bool    `json:"approval,omitempty"`
	Fields          *[]Field `json:"fields,omitempty"`
	OverMinor       *int64   `json:"over_minor,omitempty"` // ADR-0255
}

// SetPrice puts one of the store's own packages on sale, or takes it off.
func (s *Service) SetPrice(ctx context.Context, c auth.Client, p *auth.Principal, packageID string, in PriceInput) (Plan, error) {
	ctx, err := scope(ctx, p)
	if err != nil {
		return Plan{}, err
	}
	cur := strings.ToLower(strings.TrimSpace(in.Currency))
	if in.Cycle == "" {
		in.Cycle = "once"
	}
	cycles := []CyclePrice{{Cycle: in.Cycle, PriceMinor: in.PriceMinor}}
	if len(in.Cycles) > 0 {
		var err error
		if cycles, err = cleanCycles(in.Cycles); err != nil {
			return Plan{}, err
		}
		in.Cycle, in.PriceMinor = cycles[0].Cycle, cycles[0].PriceMinor
	}
	switch {
	case in.PriceMinor < 0 || in.PriceMinor > 100_000_000:
		return Plan{}, bad("price_minor", "price must be between 0 and 1000000.00")
	case !validCurrency(cur):
		return Plan{}, bad("currency", "a three-letter code with cents, such as usd or eur (currencies without cents, such as jpy, are not sold yet)")
	case !validCycle(in.Cycle):
		return Plan{}, bad("cycle", "once, monthly, quarterly, semiannually, yearly, biennially or triennially")
	case len(in.Blurb) > 300:
		return Plan{}, bad("blurb", "at most 300 characters")
	}
	pl, err := s.plans(ctx, false, packageID)
	if err != nil {
		return Plan{}, err
	} else if len(pl) == 0 {
		return Plan{}, store.ErrNotFound
	}
	cur0 := pl[0]
	if in.Category != nil {
		cur0.Category = strings.Join(strings.Fields(*in.Category), " ")
		if utf8.RuneCountInString(cur0.Category) > MaxCategoryName || strings.ContainsAny(cur0.Category, "<>") {
			return Plan{}, bad("category", "at most 60 characters, without < or >")
		}
	}
	if in.SetupMinor != nil {
		if cur0.SetupMinor = *in.SetupMinor; cur0.SetupMinor < 0 || cur0.SetupMinor > 100_000_000 {
			return Plan{}, bad("setup_minor", "a setup fee between 0 and 1000000.00")
		}
	}
	if in.OverMinor != nil {
		if cur0.OverMinor = *in.OverMinor; cur0.OverMinor < 0 || cur0.OverMinor > 100_000_000 {
			return Plan{}, bad("over_minor", "a price between 0 and 1000000.00")
		}
	}
	if cur0.OverMinor > 0 && in.Cycle == "once" {
		return Plan{}, bad("over_minor", "charging traffic needs a renewing cycle")
	}
	if in.TrialDays != nil {
		if cur0.TrialDays = *in.TrialDays; cur0.TrialDays < 0 || cur0.TrialDays > MaxTrialDays {
			return Plan{}, bad("trial_days", "0 to 90 days")
		}
	}
	if cur0.TrialDays > 0 && in.Cycle == "once" {
		return Plan{}, bad("trial_days", "a trial needs a renewing cycle")
	}
	if in.Stock != nil {
		if cur0.Stock = *in.Stock; cur0.Stock < -1 || cur0.Stock > 1_000_000 {
			return Plan{}, bad("stock", "-1 (no limit) to 1000000")
		}
	}
	if in.Fields != nil {
		if cur0.Fields, err = cleanFields(*in.Fields); err != nil {
			return Plan{}, err
		}
	}
	for _, b := range []struct {
		in  *bool
		out *bool
	}{{in.Hidden, &cur0.Hidden}, {in.OncePerCustomer, &cur0.OncePerCustomer}, {in.Approval, &cur0.Approval}} {
		if b.in != nil {
			*b.out = *b.in
		}
	}
	fieldsJSON, _ := json.Marshal(cur0.Fields)
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO store_prices (package_id, price_minor, currency, for_sale, blurb, cycle) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(package_id) DO UPDATE SET price_minor = excluded.price_minor, currency = excluded.currency, for_sale = excluded.for_sale, blurb = excluded.blurb, cycle = excluded.cycle`,
			packageID, in.PriceMinor, cur, in.ForSale, strings.TrimSpace(in.Blurb), in.Cycle); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE store_prices SET category = ?, setup_minor = ?, hidden = ?, trial_days = ?, stock = ?, once_per_customer = ?, approval = ?, fields = ? WHERE package_id = ?`,
			cur0.Category, cur0.SetupMinor, cur0.Hidden, cur0.TrialDays, cur0.Stock, cur0.OncePerCustomer, cur0.Approval, string(fieldsJSON), packageID); err != nil {
			return err
		}
		// A new or higher price counts from now on, so never for a month that began without it.
		if _, err := tx.ExecContext(ctx, `UPDATE store_prices SET over_since = CASE WHEN ?1 = 0 THEN '' WHEN ?1 <= over_minor THEN over_since ELSE ?2 END, over_minor = ?1 WHERE package_id = ?3`,
			cur0.OverMinor, store.FormatTime(s.now()), packageID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM store_cycles WHERE package_id = ?`, packageID); err != nil {
			return err
		}
		for _, c := range cycles {
			if _, err := tx.ExecContext(ctx, `INSERT INTO store_cycles (package_id, cycle, price_minor) VALUES (?, ?, ?)`, packageID, c.Cycle, c.PriceMinor); err != nil {
				return err
			}
		}
		e := event(c, p, "store.price", packageID, map[string]any{"price_minor": in.PriceMinor, "currency": cur, "for_sale": in.ForSale})
		e.TargetType = "package"
		return s.audit.RecordTx(ctx, tx, e)
	})
	if err != nil {
		return Plan{}, err
	}
	pl, err = s.plans(ctx, false, packageID)
	return pl[0], err
}

// ---- Stripe settings ----

type stored struct {
	KeySealed      []byte              `json:"key"`
	WebhookSealed  []byte              `json:"webhook"`
	SiteURL        string              `json:"site_url"`
	Seller         Seller              `json:"seller"`
	Page           Page                `json:"page"`
	Tax            Tax                 `json:"tax"`
	Invoicing      *Invoicing          `json:"invoicing,omitempty"` // nil: the defaults (no early invoices, 3 grace days)
	PayPal         *PayPal             `json:"paypal,omitempty"`
	Gateways       []Gateway           `json:"gateways,omitempty"`
	Registrar      *RegistrarConf      `json:"registrar,omitempty"`
	TLDRegistrars  []TLDRegistrar      `json:"tld_registrars,omitempty"` // ADR-0224
	Affiliates     *AffiliateConf      `json:"affiliates,omitempty"`
	Templates      map[string]Template `json:"templates,omitempty"`       // the store's own text per email kind (ADR-0214)
	Fraud          *FraudConf          `json:"fraud,omitempty"`           // checks on new orders (ADR-0215)
	Privacy        *Privacy            `json:"privacy,omitempty"`         // how long gone customers stay on invoices (ADR-0217)
	Currencies     *Currencies         `json:"currencies,omitempty"`      // others customers may order in (ADR-0228)
	CustomerFields []CustomField       `json:"customer_fields,omitempty"` // ADR-0231
}

// Settings is what the admin sees: never the secrets.
type Settings struct {
	KeySet     bool      `json:"stripe_key_set"`
	WebhookSet bool      `json:"stripe_webhook_set"`
	SiteURL    string    `json:"site_url"`
	Seller     Seller    `json:"seller"`
	Page       Page      `json:"page"`
	Tax        Tax       `json:"tax"`
	Invoicing  Invoicing `json:"invoicing"`
	PayPal     struct {
		ClientID  string `json:"client_id"`
		SecretSet bool   `json:"secret_set"`
		Sandbox   bool   `json:"sandbox"`
	} `json:"paypal"`
	Gateways       []GatewayView       `json:"gateways"`
	Registrar      RegistrarView       `json:"registrar"`
	TLDRegs        []TLDRegistrarView  `json:"tld_registrars"` // ADR-0224
	Affiliates     AffiliateConf       `json:"affiliates"`
	Templates      map[string]Template `json:"templates"`
	MailKinds      []MailKind          `json:"mail_kinds"`
	Fraud          FraudConf           `json:"fraud"`
	Privacy        Privacy             `json:"privacy"`
	Currencies     Currencies          `json:"currencies"`      // ADR-0228
	CustomerFields []CustomField       `json:"customer_fields"` // ADR-0231
}

// SettingsInput saves the Stripe keys; an empty secret keeps the saved one.
type SettingsInput struct {
	StripeKey      string               `json:"stripe_key"`
	StripeWebhook  string               `json:"stripe_webhook_secret"`
	StripeRemove   bool                 `json:"stripe_remove"` // forget both Stripe secrets: the store stops taking cards
	SiteURL        string               `json:"site_url"`
	Seller         *Seller              `json:"seller"`          // nil keeps the saved one
	Page           *Page                `json:"page"`            // nil keeps the saved one
	Tax            *Tax                 `json:"tax"`             // nil keeps the saved one
	Invoicing      *Invoicing           `json:"invoicing"`       // nil keeps the saved one
	PayPal         *PayPalInput         `json:"paypal"`          // nil keeps the saved one
	Gateways       *[]GatewayInput      `json:"gateways"`        // nil keeps the saved ones; the list replaces them
	Registrar      *RegistrarInput      `json:"registrar"`       // nil keeps the saved one
	TLDRegistrars  *[]TLDRegistrarInput `json:"tld_registrars"`  // nil keeps the saved ones; the list replaces them (ADR-0224)
	Affiliates     *AffiliateConf       `json:"affiliates"`      // nil keeps the saved one; a zero percent ends the program
	Templates      *map[string]Template `json:"templates"`       // nil keeps the saved ones; the map replaces them, an empty one is the built-in text
	Fraud          *FraudConf           `json:"fraud"`           // nil keeps the saved checks
	Privacy        *Privacy             `json:"privacy"`         // nil keeps the saved retention
	Currencies     *Currencies          `json:"currencies"`      // nil keeps the saved ones; no rates: one currency (ADR-0228)
	CustomerFields *[]CustomField       `json:"customer_fields"` // nil keeps them; the list replaces them (ADR-0231)
}

func (s *Service) stored(ctx context.Context) (stored, error) {
	var st stored
	err := s.db.GetSetting(ctx, storeKey(ctx), &st)
	if errors.Is(err, store.ErrNotFound) {
		return st, nil
	}
	return st, err
}

// GetSettings reports what is set.
func (s *Service) GetSettings(ctx context.Context, p *auth.Principal) (Settings, error) {
	ctx, err := scope(ctx, p)
	if err != nil {
		return Settings{}, err
	}
	st, err := s.stored(ctx)
	out := Settings{KeySet: len(st.KeySealed) > 0, WebhookSet: len(st.WebhookSealed) > 0, SiteURL: st.SiteURL, Seller: st.Seller, Page: st.Page, Tax: st.Tax, Invoicing: s.invoicing(ctx), Registrar: registrarView(st.Registrar), TLDRegs: tldRegistrarViews(st.TLDRegistrars), Gateways: gatewayViews(st.Gateways), Templates: st.Templates, MailKinds: MailKinds}
	if out.Templates == nil {
		out.Templates = map[string]Template{}
	}
	out.Fraud = FraudConf{ReviewCountries: []string{}, Block: []string{}}
	out.Currencies = Currencies{Rates: []CurrencyRate{}}
	out.CustomerFields = st.CustomerFields
	if out.CustomerFields == nil {
		out.CustomerFields = []CustomField{}
	}
	if st.Currencies != nil {
		out.Currencies = *st.Currencies
	}
	if st.Privacy != nil {
		out.Privacy = *st.Privacy
	}
	if st.Fraud != nil {
		out.Fraud = *st.Fraud
	}
	if st.Affiliates != nil {
		out.Affiliates = *st.Affiliates
	}
	if st.PayPal != nil {
		out.PayPal.ClientID, out.PayPal.SecretSet, out.PayPal.Sandbox = st.PayPal.ClientID, len(st.PayPal.SecretSealed) > 0, st.PayPal.Sandbox
	}
	return out, err
}

// SaveSettings stores the keys sealed.
func (s *Service) SaveSettings(ctx context.Context, c auth.Client, p *auth.Principal, in SettingsInput) (Settings, error) {
	ctx, err := scope(ctx, p)
	if err != nil {
		return Settings{}, err
	}
	if sellerOf(ctx) != "" { // the admins' alone: domains are bought from their registrar, and affiliates earn on their store
		in.Registrar, in.TLDRegistrars, in.Affiliates, in.Currencies = nil, nil, nil, nil
	}
	st, err := s.stored(ctx)
	if err != nil {
		return Settings{}, err
	}
	if in.StripeRemove {
		st.KeySealed, st.WebhookSealed = nil, nil
	}
	if k := strings.TrimSpace(in.StripeKey); k != "" {
		if !strings.HasPrefix(k, "sk_") && !strings.HasPrefix(k, "rk_") {
			return Settings{}, bad("stripe_key", "a Stripe secret key starts with sk_ (or rk_ for a restricted key)")
		}
		st.KeySealed = s.box.Seal([]byte(k), []byte(secretAD))
	}
	if w := strings.TrimSpace(in.StripeWebhook); w != "" {
		if !strings.HasPrefix(w, "whsec_") {
			return Settings{}, bad("stripe_webhook_secret", "a webhook signing secret starts with whsec_")
		}
		st.WebhookSealed = s.box.Seal([]byte(w), []byte(secretAD))
	}
	if u, err := url.Parse(strings.TrimSpace(in.SiteURL)); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return Settings{}, bad("site_url", "the address of the store page, such as https://panel.example.com")
	}
	st.SiteURL = strings.TrimRight(strings.TrimSpace(in.SiteURL), "/")
	if in.Seller != nil {
		sl, err := cleanSeller(*in.Seller)
		if err != nil {
			return Settings{}, err
		}
		st.Seller = sl
	}
	if in.Invoicing != nil {
		iv, err := cleanInvoicing(*in.Invoicing)
		if err != nil {
			return Settings{}, err
		}
		st.Invoicing = &iv
	}
	if in.PayPal != nil {
		if err := s.setPayPal(&st, *in.PayPal); err != nil {
			return Settings{}, err
		}
	}
	if in.Gateways != nil {
		if err := s.setGateways(&st, *in.Gateways); err != nil {
			return Settings{}, err
		}
	}
	if in.Registrar != nil {
		if err := s.setRegistrar(&st, *in.Registrar); err != nil {
			return Settings{}, err
		}
	}
	if in.TLDRegistrars != nil {
		if err := s.setTLDRegistrars(&st, *in.TLDRegistrars); err != nil {
			return Settings{}, err
		}
	}
	if in.Affiliates != nil {
		if st.Affiliates, err = cleanAffiliates(*in.Affiliates); err != nil {
			return Settings{}, err
		}
	}
	if in.Templates != nil {
		if st.Templates, err = cleanTemplates(*in.Templates); err != nil {
			return Settings{}, err
		}
	}
	if in.CustomerFields != nil {
		if st.CustomerFields, err = cleanCustomFields(*in.CustomerFields); err != nil {
			return Settings{}, err
		}
	}
	if in.Currencies != nil {
		if st.Currencies, err = cleanCurrencies(*in.Currencies, st.Currencies); err != nil {
			return Settings{}, err
		}
	}
	if in.Privacy != nil {
		if st.Privacy, err = cleanPrivacy(*in.Privacy); err != nil {
			return Settings{}, err
		}
	}
	if in.Fraud != nil {
		if st.Fraud, err = cleanFraud(*in.Fraud); err != nil {
			return Settings{}, err
		}
	}
	if in.Tax != nil {
		t, err := cleanTax(*in.Tax)
		if err != nil {
			return Settings{}, err
		}
		st.Tax = t
	}
	if in.Page != nil {
		pg, err := cleanPage(*in.Page)
		if err != nil {
			return Settings{}, err
		}
		st.Page = pg
	}
	if err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.PutSetting(ctx, tx, storeKey(ctx), st); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.settings", "stripe", map[string]any{"site_url": st.SiteURL}))
	}); err != nil {
		return Settings{}, err
	}
	return s.GetSettings(ctx, p)
}

func (s *Service) secrets(ctx context.Context) (key, webhook, site string, err error) {
	st, err := s.stored(ctx)
	if err != nil {
		return "", "", "", err
	}
	if len(st.KeySealed) > 0 {
		b, err := s.box.Open(st.KeySealed, []byte(secretAD))
		if err != nil {
			return "", "", "", err
		}
		key = string(b)
	}
	if len(st.WebhookSealed) > 0 {
		b, err := s.box.Open(st.WebhookSealed, []byte(secretAD))
		if err != nil {
			return "", "", "", err
		}
		webhook = string(b)
	}
	return key, webhook, st.SiteURL, nil
}

// ---- orders ----

// Order is an order as the admin sees it.
type Order struct {
	ID          string     `json:"id"`
	PackageName string     `json:"package"`
	Email       string     `json:"email"`
	Username    string     `json:"username"`
	Domain      string     `json:"domain"`
	AmountMinor int64      `json:"amount_minor"`
	Currency    string     `json:"currency"`
	Status      string     `json:"status"`
	Kind        string     `json:"kind"`
	Detail      string     `json:"detail"`
	AccountID   string     `json:"account_id,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	PaidAt      *time.Time `json:"paid_at,omitempty"`
	Refunded    bool       `json:"refunded"`
	// RefundedMinor is what went back so far, whole or in parts (ADR-0203).
	RefundedMinor int64 `json:"refunded_minor"`
	Disputed      bool  `json:"disputed"` // the customer disputed the payment with their bank
	// TransferCode: a domain transfer whose auth code is still kept, for an admin to read and transfer by hand (ADR-0211).
	TransferCode bool `json:"transfer_code,omitempty"`
	// ADR-0215: why it waits for approval, the buyer's answers, and the free days of a trial.
	Review    string   `json:"review,omitempty"`
	Answers   []Answer `json:"answers,omitempty"`
	TrialDays int      `json:"trial_days,omitempty"`
}

const orderColumns = `id, package_name, email, username, domain, amount_minor, currency, status, detail, account_id, created_at, COALESCE(paid_at, ''), kind, refunded_at IS NOT NULL, refunded_minor, disputed_at IS NOT NULL, transfer_code IS NOT NULL, review, answers, trial_days`

func scanOrder(sc interface{ Scan(...any) error }) (Order, error) {
	var o Order
	var created, paid, answers string
	if err := sc.Scan(&o.ID, &o.PackageName, &o.Email, &o.Username, &o.Domain, &o.AmountMinor, &o.Currency, &o.Status, &o.Detail, &o.AccountID, &created, &paid, &o.Kind, &o.Refunded, &o.RefundedMinor, &o.Disputed, &o.TransferCode,
		&o.Review, &answers, &o.TrialDays); err != nil {
		return o, err
	}
	if answers != "" {
		_ = json.Unmarshal([]byte(answers), &o.Answers)
	}
	var err error
	if o.CreatedAt, err = store.ParseTime(created); err != nil {
		return o, err
	}
	if paid != "" {
		t, err := store.ParseTime(paid)
		if err != nil {
			return o, err
		}
		o.PaidAt = &t
	}
	return o, nil
}

// Orders lists the store's newest orders.
func (s *Service) Orders(ctx context.Context, p *auth.Principal) ([]Order, error) {
	ctx, err := scope(ctx, p)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT `+orderColumns+` FROM orders WHERE seller_id = ? ORDER BY created_at DESC, id LIMIT 500`, sellerOf(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Order{}
	for rows.Next() {
		o, err := scanOrder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// OrderInput is what a visitor sends to buy a package.
type OrderInput struct {
	PackageID string   `json:"package_id"`
	Email     string   `json:"email"`
	Username  string   `json:"username"`
	Domain    string   `json:"domain"`
	Password  string   `json:"password"`
	Cycle     string   `json:"cycle,omitempty"`   // one of the package's cycles; empty for its default
	Profile   *Profile `json:"profile,omitempty"` // the customer's billing details, for the invoice and its tax
	Coupon    string   `json:"coupon,omitempty"`
	Ref       string   `json:"ref,omitempty"` // an affiliate's code, from their link
	// LinkLogin is the signed-in customer who ordered: the new account is linked to their login (ADR-0207). Set by the server only.
	LinkLogin string `json:"-"`
	// ADR-0215.
	Addons      []string          `json:"addons,omitempty"`  // add-ons bought with the package
	Answers     map[string]string `json:"answers,omitempty"` // by question id
	AcceptTerms bool              `json:"accept_terms,omitempty"`
	Currency    string            `json:"currency,omitempty"` // one the store offers (ADR-0228); empty: the package's own
	// ADR-0229: the order's domain registered ("register") or transferred ("transfer") here too, on the same invoice.
	DomainAction string `json:"domain_action,omitempty"`
	DomainYears  int    `json:"domain_years,omitempty"`
	AuthCode     string `json:"auth_code,omitempty"`
	Bundle       string `json:"bundle,omitempty"` // ADR-0238: its package, cycle, add-ons and coupon replace those given
}

// OrderResult tells the page where to go: the Stripe page, or on when nothing is to be paid.
type OrderResult struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	CheckoutURL string `json:"checkout_url,omitempty"`
}

// Place records an order and, for a package with a price, opens a Stripe Checkout page for it.
func (s *Service) Place(ctx context.Context, c auth.Client, in OrderInput) (OrderResult, error) {
	if err := s.limit(c); err != nil {
		return OrderResult{}, err
	}
	email, err := validate.Email(in.Email)
	if err != nil {
		return OrderResult{}, validate.WithField(err, "email")
	}
	username := strings.ToLower(strings.TrimSpace(in.Username))
	if err := validate.Username(username); err != nil {
		return OrderResult{}, validate.WithField(err, "username")
	}
	domain, err := validate.Domain(in.Domain)
	if err != nil {
		return OrderResult{}, validate.WithField(err, "domain")
	}
	if err := validate.Password(in.Password); err != nil {
		return OrderResult{}, validate.WithField(err, "password")
	}
	if err := s.applyBundle(ctx, in.Bundle, &in.PackageID, &in.Cycle, &in.Coupon, &in.Addons); err != nil {
		return OrderResult{}, err
	}
	pl, err := s.plans(ctx, true, in.PackageID)
	if err != nil {
		return OrderResult{}, err
	}
	if len(pl) == 0 {
		return OrderResult{}, bad("package_id", "this package is not for sale")
	}
	plan, err := s.inCurrency(ctx, pl[0], in.Currency)
	if err != nil {
		return OrderResult{}, err
	}
	if in.Cycle == "" {
		in.Cycle = plan.Cycle
	}
	price, ok := priceFor(plan, in.Cycle)
	if !ok {
		return OrderResult{}, bad("cycle", "this package is not sold on that cycle")
	}
	var buyer Profile
	if in.Profile != nil {
		if buyer, err = cleanProfile(*in.Profile); err != nil {
			return OrderResult{}, err
		}
	}
	// ADR-0215: limits, questions, terms, add-ons, a trial, and the store's checks.
	if err := s.checkLimits(ctx, plan, email); err != nil {
		return OrderResult{}, err
	}
	answers, err := cleanAnswers(plan.Fields, in.Answers)
	if err != nil {
		return OrderResult{}, err
	}
	pg, err := s.StorePage(ctx)
	if err != nil {
		return OrderResult{}, err
	}
	if pg.TermsURL != "" && !in.AcceptTerms {
		return OrderResult{}, bad("accept_terms", "please read and accept the terms")
	}
	pr, err := s.pricing(ctx, plan, price, in.Cycle, domain, in.Coupon, in.Addons, buyer)
	if err != nil {
		return OrderResult{}, err
	}
	review, err := s.screen(ctx, email, c.IP, buyer.Country, plan)
	if err != nil {
		return OrderResult{}, err
	}
	lines, trial, addons, ch := pr.Lines, pr.Trial, pr.Addons, pr.Charge
	var dom *domainBuy
	if in.DomainAction != "" {
		var line Line
		if dom, line, err = s.bundledDomain(ctx, in.DomainAction, domain, in.AuthCode, in.DomainYears, trial, plan.Currency, buyer); err != nil {
			return OrderResult{}, err
		}
		lines = append(lines, line)
		if ch, err = s.chargeFor(ctx, ch.PriceMinor+line.AmountMinor, ch.DiscountMinor, buyer); err != nil {
			return OrderResult{}, err
		}
	}
	if sellerOf(ctx) != "" {
		in.Ref = "" // affiliates earn on the admins' store only
	}
	if taken, err := store.UsernameTaken(ctx, s.db.R, username); err != nil {
		return OrderResult{}, err
	} else if taken {
		return OrderResult{}, apperr.NewConflict("username_taken", "this username is already used")
	}
	if s.offered != nil { // a name below one of the provider's own domains (ADR-0261)
		if free, err := s.offered(ctx, domain); err != nil {
			return OrderResult{}, err
		} else if free && in.DomainAction != "" {
			return OrderResult{}, bad("domain_action", "this name is free with the package: there is nothing to register")
		}
	}
	if _, err := s.db.DomainByName(ctx, domain); err == nil {
		return OrderResult{}, apperr.NewConflict("domain_taken", "another account already uses this domain")
	} else if !errors.Is(err, store.ErrNotFound) {
		return OrderResult{}, err
	}
	key, _, site, err := s.secrets(ctx)
	if err != nil {
		return OrderResult{}, err
	}
	stripe := key != "" && site != ""
	if ch.TotalMinor > 0 && !stripe && !s.otherWays(ctx, ch.TotalMinor, plan.Currency) {
		return OrderResult{}, apperr.NewConflict("payments_off", "no way to pay is set up yet")
	}
	var open int
	if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders WHERE status = ? AND created_at > ?`, AwaitingPayment,
		store.FormatTime(s.now().Add(-time.Hour))).Scan(&open); err != nil {
		return OrderResult{}, err
	}
	if open >= maxOpenOrders {
		return OrderResult{}, apperr.NewConflict("busy", "too many orders are open right now; try again later")
	}
	o := Order{ID: ids.New(), PackageName: plan.Name, Email: email, Username: username, Domain: domain, AmountMinor: ch.TotalMinor, Currency: plan.Currency, Status: AwaitingPayment}
	now := store.FormatTime(s.now())
	linesJSON, addonsJSON, answersJSON := "", "", ""
	if len(lines) > 1 || trial > 0 {
		b, _ := json.Marshal(lines)
		linesJSON = string(b)
	}
	if len(addons) > 0 {
		var idl []string
		for _, a := range addons {
			idl = append(idl, a.ID)
		}
		b, _ := json.Marshal(idl)
		addonsJSON = string(b)
	}
	if len(answers) > 0 {
		b, _ := json.Marshal(answers)
		answersJSON = string(b)
	}
	var termsAt any
	if pg.TermsURL != "" {
		termsAt = now
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO orders (id, package_id, package_name, email, username, domain, password_sealed, amount_minor, currency, status, created_at, cycle, buyer, coupon, affiliate, seller_id, link_login)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, o.ID, plan.PackageID, plan.Name, email, username, domain,
			s.box.Seal([]byte(in.Password), []byte(orderAD+o.ID)), o.AmountMinor, o.Currency, AwaitingPayment, now, in.Cycle, profileJSON(buyer.onInvoice()), couponCode(in.Coupon), referrer(ctx, tx, in.Ref), sellerOf(ctx), in.LinkLogin); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE orders SET recurring_minor = ?, trial_days = ?, addons = ?, answers = ?, review = ?, ip = ?, terms_at = ?, terms_url = ?, lines = ? WHERE id = ?`,
			price, trial, addonsJSON, answersJSON, strings.Join(review, "; "), c.IP, termsAt, pg.TermsURL, linesJSON, o.ID); err != nil {
			return err
		}
		if err := setCharge(ctx, tx, o.ID, ch); err != nil {
			return err
		}
		if dom != nil { // its price is on this order's invoice; the domain order is paid with it
			name := "Domain " + dom.Domain
			if dom.Sealed != nil {
				name = "Domain transfer " + dom.Domain
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO orders (id, package_id, package_name, email, username, domain, amount_minor, currency, status, created_at, cycle, kind, years, buyer, transfer, transfer_code, seller_id, parent_id)
				VALUES (?, '', ?, ?, '', ?, 0, ?, ?, ?, 'once', 'domain', ?, ?, ?, ?, ?, ?)`, ids.New(), name, email, dom.Domain, o.Currency, AwaitingPayment, now, dom.Years, profileJSON(buyer.onInvoice()),
				dom.Sealed != nil, dom.Sealed, sellerOf(ctx), o.ID); err != nil {
				return err
			}
		}
		return s.audit.RecordTx(ctx, tx, event(c, system, "store.order", o.ID, map[string]any{"package": plan.Name, "amount_minor": o.AmountMinor, "email": email, "review": review}))
	})
	if err != nil {
		return OrderResult{}, err
	}
	if ch.TotalMinor == 0 {
		if err := s.markPaid(ctx, c, system, o.ID, "", "", 0, "", "free"); err != nil {
			return OrderResult{}, err
		}
		return OrderResult{ID: o.ID, Status: Paid}, nil
	}
	if !stripe { // the store page shows the invoice with its PayPal or bank transfer details
		return OrderResult{ID: o.ID, Status: AwaitingPayment}, nil
	}
	addr, err := s.openCheckout(ctx, key, site, o.ID, email, plan.Name+" hosting", o.Currency, o.AmountMinor)
	if err != nil {
		return OrderResult{}, err
	}
	return OrderResult{ID: o.ID, Status: AwaitingPayment, CheckoutURL: addr}, nil
}

// openCheckout makes the Stripe page for an order and remembers its session. On a failure the order stays open with no page when it can
// still be paid by PayPal or a bank transfer; otherwise it is left for a person.
func (s *Service) openCheckout(ctx context.Context, key, site, orderID, email, name, currency string, amount int64) (string, error) {
	save, customer := s.checkoutSaving(ctx, orderID)
	id, addr, err := newCheckout(ctx, s.hc, s.api, key, session{
		OrderID: orderID, Email: email, Name: name, Currency: currency, Amount: amount, Save: save, Customer: customer,
		Success: s.storeLink(ctx, site, "order="+orderID+"&paid=1"), Cancel: s.storeLink(ctx, site, "order="+orderID+"&canceled=1"),
	})
	if err != nil {
		s.log.Warn("stripe checkout", "order", orderID, "error", err)
		if s.otherWays(ctx, amount, currency) {
			return "", nil // the store page shows the invoice with its PayPal or bank transfer details
		}
		_, _ = s.db.W.ExecContext(ctx, `UPDATE orders SET status = ?, detail = ? WHERE id = ? AND status = ?`, NeedsAttention, "Stripe: "+err.Error(), orderID, AwaitingPayment)
		return "", apperr.NewConflict("payments_failed", "the payment page could not be opened; try again later")
	}
	if _, err := s.db.W.ExecContext(ctx, `UPDATE orders SET stripe_session = ? WHERE id = ?`, id, orderID); err != nil {
		return "", err
	}
	return addr, nil
}

// PublicStatus is all a visitor learns about an order from its id.
func (s *Service) PublicStatus(ctx context.Context, id string) (string, error) {
	var st string
	err := s.db.R.QueryRowContext(ctx, `SELECT status FROM orders WHERE id = ?`, id).Scan(&st)
	if errors.Is(err, sql.ErrNoRows) {
		return "", store.ErrNotFound
	}
	if st == NeedsAttention {
		st = Paid // the visitor has nothing to do about it; the admin does
	}
	return st, err
}

// markPaid moves an order from awaiting_payment to paid and queues its account, once: a replayed event or a second click changes nothing.
// A Stripe event is remembered by id in the same transaction, and counts only for an order of the store whose webhook secret signed it.
func (s *Service) markPaid(ctx context.Context, c auth.Client, p *auth.Principal, orderID, eventID, session string, amount int64, currency, method string) error {
	return s.markPaidWith(ctx, c, p, orderID, eventID, session, amount, currency, payInfo{Method: method})
}

// payInfo is how an invoice was paid, for its payment record.
type payInfo struct{ Method, Reference, Note string }

func (s *Service) markPaidWith(ctx context.Context, c auth.Client, p *auth.Principal, orderID, eventID, session string, amount int64, currency string, pay payInfo) error {
	method := pay.Method
	var sid string
	if err := s.db.R.QueryRowContext(ctx, `SELECT seller_id FROM orders WHERE id = ?`, orderID).Scan(&sid); errors.Is(err, sql.ErrNoRows) {
		return nil // not ours
	} else if err != nil {
		return err
	}
	if eventID != "" && sid != sellerOf(ctx) {
		s.log.Warn("stripe: an event for another store's order", "order", orderID, "event", eventID)
		return nil
	}
	ctx = withSeller(ctx, sid)
	var paid map[string]any // set once the order is paid here, for the webhook after the commit
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		paid = nil
		if eventID != "" {
			r, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO stripe_events (id, created_at) VALUES (?, ?)`, eventID, store.FormatTime(s.now()))
			if err != nil {
				return err
			}
			if n, _ := r.RowsAffected(); n == 0 {
				return nil // seen before
			}
		}
		var o Order
		var sess, pi string
		if err := tx.QueryRowContext(ctx, `SELECT amount_minor - credit_minor - part_minor, currency, status, stripe_session, kind, account_id, email, payment_intent FROM orders WHERE id = ?`, orderID).Scan(&o.AmountMinor, &o.Currency, &o.Status, &sess, &o.Kind, &o.AccountID, &o.Email, &pi); errors.Is(err, sql.ErrNoRows) {
			return nil // not ours
		} else if err != nil {
			return err
		}
		if o.Status != AwaitingPayment {
			return nil
		}
		if eventID != "" && ((method == "stripe" && sess != session) || amount != o.AmountMinor || !strings.EqualFold(currency, o.Currency)) {
			// Paid, but not what was asked for: a person must look.
			who, on := "Stripe", "session "+session
			if method != "stripe" {
				who, on = "Gateway "+method, "payment "+pay.Reference
			}
			_, err := tx.ExecContext(ctx, `UPDATE orders SET status = ?, detail = ? WHERE id = ?`, NeedsAttention,
				fmt.Sprintf("%s reported %d %s on %s; the order is %d %s", who, amount, currency, on, o.AmountMinor, o.Currency), orderID)
			return err
		}
		now := store.FormatTime(s.now())
		if _, err := tx.ExecContext(ctx, `UPDATE orders SET status = ?, paid_at = ?, invoice_no = (SELECT COALESCE(MAX(invoice_no), 0) + 1 FROM orders WHERE seller_id = ?), seller = ?, method = ? WHERE id = ?`, Paid, now, sid, s.sellerJSON(ctx), method, orderID); err != nil {
			return err
		}
		by := ""
		if p != nil && p != system {
			by = p.Login.ID
		}
		// The part not paid from credit came from outside the store (credit and free invoices have none).
		if err := recordPayment(ctx, tx, orderID, sid, payIn, method, o.AmountMinor, o.Currency, firstNonEmpty(pay.Reference, strings.TrimPrefix(pi, "paypal:"), session), pay.Note, by, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE coupons SET uses = uses + 1 WHERE code = (SELECT coupon FROM orders WHERE id = ? AND kind = 'new')`, orderID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE store_prices SET stock = stock - 1 WHERE stock > 0 AND package_id = (SELECT package_id FROM orders WHERE id = ? AND kind = 'new')`, orderID); err != nil {
			return err
		}
		if err := s.commission(ctx, tx, orderID); err != nil {
			return err
		}
		if err := s.payBundled(ctx, tx, orderID, method, now); err != nil { // ADR-0229
			return err
		}
		if _, err := s.jobs.EnqueueTx(ctx, tx, JobProvision, map[string]string{"order_id": orderID},
			jobs.EnqueueOptions{LockKey: "order:" + orderID, Unique: true, MaxAttempts: 3, CreatedBy: "system"}); err != nil {
			return err
		}
		paid = map[string]any{"order_id": orderID, "kind": o.Kind, "amount_minor": o.AmountMinor, "currency": o.Currency, "method": method, "account_id": o.AccountID, "email": o.Email}
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.paid", orderID, map[string]any{"stripe_event": eventID}))
	})
	if err == nil && paid != nil {
		s.emit(ctx, "order.paid", paid)
	}
	return err
}

// MarkPaid is the admin saying the money arrived (bank transfer, or Stripe's event never came).
func (s *Service) MarkPaid(ctx context.Context, c auth.Client, p *auth.Principal, id string, in MarkPaidInput) error {
	ctx, err := scope(ctx, p)
	if err != nil {
		return err
	}
	in.Method, in.Reference, in.Note = strings.TrimSpace(in.Method), strings.TrimSpace(in.Reference), strings.TrimSpace(in.Note)
	if in.Method == "" {
		in.Method = "bank"
	}
	switch {
	case !slices.Contains(ManualMethods, in.Method):
		return bad("method", "one of "+strings.Join(ManualMethods, ", "))
	case len(in.Reference) > 100:
		return bad("reference", "at most 100 characters")
	case len(in.Note) > 500:
		return bad("note", "at most 500 characters")
	}
	var st string
	var due int64
	if err := s.db.R.QueryRowContext(ctx, `SELECT status, amount_minor - credit_minor - part_minor FROM orders WHERE id = ? AND seller_id = ?`, id, sellerOf(ctx)).Scan(&st, &due); errors.Is(err, sql.ErrNoRows) {
		return store.ErrNotFound
	} else if err != nil {
		return err
	}
	if st != AwaitingPayment {
		return apperr.NewConflict("not_awaiting_payment", "this order is not waiting for payment")
	}
	if in.AmountMinor < 0 || in.AmountMinor > due {
		return bad("amount_minor", "at most what is due: "+strconv.FormatInt(due, 10))
	}
	if in.AmountMinor != 0 && in.AmountMinor < due {
		return s.partPayment(ctx, c, p, id, in)
	}
	return s.markPaidWith(ctx, c, p, id, "", "", 0, "", payInfo{Method: in.Method, Reference: in.Reference, Note: in.Note})
}

// MarkPaidInput is how the money of an invoice arrived, when the admin records it (B6).
type MarkPaidInput struct {
	Method      string `json:"method"` // bank (the default), cash, cheque, card, stripe, paypal, other
	Reference   string `json:"reference"`
	Note        string `json:"note"`
	AmountMinor int64  `json:"amount_minor"` // what arrived; 0 is what is due. Less is a part payment (an account's invoice only, ADR-0216)
}

// Retry queues a needs_attention order again, after the admin fixed what was wrong (a taken name, say).
func (s *Service) Retry(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	ctx, err := scope(ctx, p)
	if err != nil {
		return err
	}
	sid := sellerOf(ctx)
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `UPDATE orders SET status = ?, detail = '', approved = 1, paid_at = COALESCE(paid_at, ?), invoice_no = COALESCE(invoice_no, (SELECT COALESCE(MAX(invoice_no), 0) + 1 FROM orders WHERE seller_id = ?)), seller = CASE WHEN seller = '' THEN ? ELSE seller END WHERE id = ? AND status = ? AND seller_id = ?`, Paid, store.FormatTime(s.now()), sid, s.sellerJSON(ctx), id, NeedsAttention, sid)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return apperr.NewConflict("not_retryable", "only an order that needs attention can be retried")
		}
		if _, err := s.jobs.EnqueueTx(ctx, tx, JobProvision, map[string]string{"order_id": id}, jobs.EnqueueOptions{LockKey: "order:" + id, Unique: true, MaxAttempts: 3, CreatedBy: p.Login.ID}); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "store.retry", id, nil))
	})
}

// ---- Stripe webhook ----

// Webhook handles one event from Stripe for the store in ctx (see Seller). body is the exact bytes received.
func (s *Service) Webhook(ctx context.Context, c auth.Client, body []byte, header string) error {
	_, secret, _, err := s.secrets(ctx)
	if err != nil {
		return err
	}
	if err := VerifySignature(secret, body, header, s.now()); err != nil {
		return err
	}
	var raw struct {
		ID, Type string
		Data     struct {
			Object struct {
				ID                string `json:"id"`
				PaymentStatus     string `json:"payment_status"`
				AmountTotal       int64  `json:"amount_total"`
				Currency          string `json:"currency"`
				ClientReferenceID string `json:"client_reference_id"`
				PaymentIntent     string `json:"payment_intent"`
				Amount            int64  `json:"amount"`
				AmountRefunded    int64  `json:"amount_refunded"`
				Refunded          bool   `json:"refunded"`
				Reason            string `json:"reason"`
				Customer          string `json:"customer"`
				Status            string `json:"status"`
				Metadata          struct {
					OrderID string `json:"order_id"`
					Auto    string `json:"auto"`
				} `json:"metadata"`
			} `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &raw); err != nil || raw.ID == "" {
		return errors.New("bad event")
	}
	o := raw.Data.Object
	switch raw.Type {
	case "checkout.session.completed", "checkout.session.async_payment_succeeded":
		if o.PaymentStatus == "paid" && o.ClientReferenceID != "" {
			if err := s.markPaidWith(ctx, c, system, o.ClientReferenceID, raw.ID, o.ID, o.AmountTotal, o.Currency, payInfo{Method: "stripe", Reference: o.PaymentIntent}); err != nil {
				return err
			}
			if o.PaymentIntent != "" { // kept so the admin can refund; only an order's own session may set it
				r, err := s.db.W.ExecContext(ctx, `UPDATE orders SET payment_intent = ? WHERE id = ? AND payment_intent = '' AND stripe_session = ? AND seller_id = ?`, o.PaymentIntent, o.ClientReferenceID, o.ID, sellerOf(ctx))
				if err != nil {
					return err
				}
				if n, _ := r.RowsAffected(); n == 1 {
					s.rememberCard(ctx, o.ClientReferenceID, o.Customer, o.PaymentIntent)
				}
			}
			return nil
		}
	case "payment_intent.succeeded": // a charge to a saved card whose answer the daily run did not get (ADR-0222)
		if o.Metadata.Auto == "1" && o.Metadata.OrderID != "" && o.Status == "succeeded" {
			return s.chargeSeen(ctx, c, raw.ID, o.Metadata.OrderID, o.ID, o.Amount, o.Currency)
		}
	case "checkout.session.async_payment_failed": // a bank debit or transfer that did not go through (ADR-0214)
		if o.ClientReferenceID != "" {
			s.paymentFailed(s.byOrder(ctx, o.ClientReferenceID), "stripe", o.ClientReferenceID, "stripe:"+raw.ID, "the bank did not complete the payment")
		}
	case "charge.refunded": // a refund made here or in the Stripe dashboard
		return s.onPayment(ctx, c, raw.ID, o.PaymentIntent, "store.refund_seen", func(tx *sql.Tx, id string) error {
			// amount_refunded is the total so far: record only what our own refunds (and earlier events) did not record yet.
			done, err := refundedOut(ctx, tx, id)
			if err != nil {
				return err
			}
			if delta := o.AmountRefunded - done; delta > 0 {
				now := store.FormatTime(s.now())
				var cur, sid string
				if err := tx.QueryRowContext(ctx, `SELECT currency, seller_id FROM orders WHERE id = ?`, id).Scan(&cur, &sid); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE orders SET refunded_minor = MIN(amount_minor, refunded_minor + ?) WHERE id = ?`, delta, id); err != nil {
					return err
				}
				if err := recordPayment(ctx, tx, id, sid, payOut, "stripe", delta, cur, o.ID, "refunded in the Stripe dashboard", "", now); err != nil {
					return err
				}
			}
			if o.Refunded {
				_, err := tx.ExecContext(ctx, `UPDATE orders SET refunded_at = COALESCE(refunded_at, ?) WHERE id = ?`, store.FormatTime(s.now()), id)
				return err
			}
			_, err = tx.ExecContext(ctx, `UPDATE orders SET detail = ?, refunded_at = CASE WHEN refunded_minor >= amount_minor THEN COALESCE(refunded_at, ?) END WHERE id = ?`,
				fmt.Sprintf("Partly refunded at Stripe: %d of %d", o.AmountRefunded, o.Amount), store.FormatTime(s.now()), id)
			return err
		})
	case "charge.dispute.created": // the customer disputed the payment with their bank
		return s.onPayment(ctx, c, raw.ID, o.PaymentIntent, "store.dispute", func(tx *sql.Tx, id string) error {
			_, err := tx.ExecContext(ctx, `UPDATE orders SET disputed_at = COALESCE(disputed_at, ?), detail = ? WHERE id = ?`, store.FormatTime(s.now()), "Disputed at Stripe ("+o.Reason+"): answer it in the Stripe dashboard", id)
			return err
		})
	}
	return nil // other events: nothing to do, and Stripe must not keep retrying them
}

// onPayment applies an event about a payment to the order that holds that payment, once per event id. An unknown payment is not ours and changes nothing.
func (s *Service) onPayment(ctx context.Context, c auth.Client, eventID, paymentIntent, action string, apply func(tx *sql.Tx, orderID string) error) error {
	if paymentIntent == "" {
		return nil
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO stripe_events (id, created_at) VALUES (?, ?)`, eventID, store.FormatTime(s.now()))
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return nil // seen before
		}
		var id string
		if err := tx.QueryRowContext(ctx, `SELECT id FROM orders WHERE payment_intent = ? AND seller_id = ?`, paymentIntent, sellerOf(ctx)).Scan(&id); errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		if err := apply(tx, id); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, system, action, id, map[string]any{"stripe_event": eventID}))
	})
}

// ---- the account ----

func (s *Service) attention(ctx context.Context, id, why string) error {
	_, err := s.db.W.ExecContext(ctx, `UPDATE orders SET status = ?, detail = ? WHERE id = ? AND status = ?`, NeedsAttention, why, id, Paid)
	return err
}

func (s *Service) provisionJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var in struct {
		OrderID string `json:"order_id"`
	}
	if err := json.Unmarshal(j.Payload, &in); err != nil || in.OrderID == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	var o struct {
		PackageID, PackageName, Email, Username, Domain, Status, Kind, Cycle, AccountID, Currency, Buyer, Coupon, Seller, Review, Addons string
		Amount                                                                                                                           int64
		Trial                                                                                                                            int
		Approved                                                                                                                         bool
		Sealed                                                                                                                           []byte
	}
	if err := s.db.R.QueryRowContext(ctx, `SELECT package_id, package_name, email, username, domain, status, kind, cycle, account_id, currency, COALESCE(recurring_minor, price_minor, amount_minor), COALESCE(password_sealed, x''), buyer, coupon, seller_id,
		review, approved, trial_days, addons FROM orders WHERE id = ?`, in.OrderID).
		Scan(&o.PackageID, &o.PackageName, &o.Email, &o.Username, &o.Domain, &o.Status, &o.Kind, &o.Cycle, &o.AccountID, &o.Currency, &o.Amount, &o.Sealed, &o.Buyer, &o.Coupon, &o.Seller,
			&o.Review, &o.Approved, &o.Trial, &o.Addons); err != nil {
		return nil, jobs.Permanent(err)
	}
	ctx = withSeller(ctx, o.Seller)
	if o.Status != Paid {
		return "nothing to do", nil
	}
	if o.Kind == "new" && o.Review != "" && !o.Approved { // ADR-0215: a person approves it with Try again
		return "waits for approval", s.attention(ctx, in.OrderID, "Waits for your approval: "+o.Review+". Approve it with Try again, or cancel and refund it.")
	}
	if o.Kind == "domain" || o.Kind == "domain_renewal" {
		return s.domainPaid(ctx, in.OrderID, o.Kind, o.Domain, o.Email, r)
	}
	owner, err := s.owner(ctx)
	if err != nil {
		return nil, err
	}
	switch o.Kind {
	case "renewal":
		return nil, s.renewed(ctx, owner, in.OrderID, o.AccountID, r)
	case "manual": // nothing to set up: paid is the end of it
		_, err := s.db.W.ExecContext(ctx, `UPDATE orders SET status = ?, detail = '' WHERE id = ?`, Active, in.OrderID)
		return nil, err
	case "upgrade":
		return nil, s.upgraded(ctx, owner, in.OrderID, o.AccountID, o.PackageID, r)
	case "addon":
		return nil, s.addonPaid(ctx, in.OrderID, o.AccountID, o.PackageID, o.Domain, o.Cycle, r)
	}
	pw, err := s.box.Open(o.Sealed, []byte(orderAD+in.OrderID))
	if err != nil {
		return nil, jobs.Permanent(s.attentionErr(ctx, in.OrderID, "the password could not be read"))
	}
	a, err := s.accts.Create(ctx, auth.Client{RequestID: "order-" + in.OrderID}, owner, accounts.CreateInput{
		Username: o.Username, Domain: o.Domain, PackageID: o.PackageID, Email: o.Email, Password: string(pw),
	})
	if err != nil {
		var conflict *apperr.Conflict
		var inv *validate.Error
		if errors.As(err, &conflict) || errors.As(err, &inv) || errors.Is(err, apperr.ErrForbidden) { // forbidden: a reseller without the right to make accounts
			return nil, jobs.Permanent(s.attentionErr(ctx, in.OrderID, "the account could not be made: "+err.Error()))
		}
		return nil, err // temporary: tried again
	}
	r.Logf("order %s became account %s", in.OrderID, a.ID)
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE orders SET status = ?, account_id = ?, password_sealed = NULL, detail = '' WHERE id = ?`, Active, a.ID, in.OrderID); err != nil {
			return err
		}
		// Ordered while signed in as a customer: the new account is one more of theirs (ADR-0207).
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO login_accounts (login_id, account_id, created_at)
			SELECT l.id, ?, ? FROM orders o JOIN logins l ON l.id = o.link_login AND l.role = 'user' WHERE o.id = ?`, a.ID, store.FormatTime(s.now()), in.OrderID); err != nil {
			return err
		}
		// The account remembers who referred it, for commissions on its later payments.
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO affiliate_referrals (account_id, affiliate_id, created_at) SELECT ?, affiliate, ? FROM orders WHERE id = ? AND affiliate <> ''`,
			a.ID, store.FormatTime(s.now()), in.OrderID); err != nil {
			return err
		}
		if o.Buyer != "" {
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO billing_profiles (account_id, details, updated_at) VALUES (?, ?, ?)`, a.ID, o.Buyer, store.FormatTime(s.now())); err != nil {
				return err
			}
		}
		if err := s.orderExtras(ctx, tx, in.OrderID, a.ID, o.Addons); err != nil {
			return err
		}
		// A domain bought with it belongs to the new account (ADR-0229), whichever of the two jobs finishes first.
		if _, err := tx.ExecContext(ctx, `UPDATE orders SET account_id = ? WHERE parent_id = ?`, a.ID, in.OrderID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE domain_registrations SET account_id = ? WHERE account_id = '' AND domain IN (SELECT domain FROM orders WHERE parent_id = ?)`, a.ID, in.OrderID); err != nil {
			return err
		}
		if err := s.saveCard(ctx, tx, in.OrderID); err != nil { // the card its checkout saved, now that there is an account (ADR-0222)
			return err
		}
		if o.Cycle == "once" {
			return nil
		}
		until := addCycle(s.now(), o.Cycle)
		if o.Trial > 0 {
			until = s.now().AddDate(0, 0, o.Trial)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM subscriptions WHERE username = ? AND account_id <> ?`, o.Username, a.ID); err != nil { // left by an account of that name that was removed
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO subscriptions (account_id, username, email, package_name, amount_minor, currency, cycle, paid_until, state, package_id, coupon, seller_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?, ?)`, a.ID, o.Username, strings.ToLower(o.Email), o.PackageName, o.Amount, o.Currency, o.Cycle, store.FormatTime(until), o.PackageID, o.Coupon, o.Seller)
		return err
	})
	if err == nil && o.Addons != "" {
		err = s.accts.ApplyNow(ctx, a.ID)
	}
	if err == nil {
		s.notify(ctx, o.Email, "hosting_ready", kv("invoice_id", in.OrderID, "package", o.PackageName, "domain", o.Domain, "username", o.Username), "Your hosting is ready", "Your "+o.PackageName+" hosting for "+o.Domain+" is ready.\n\nSign in to the control panel with the username "+o.Username+" and the password you chose when you ordered.\n"+s.renewHint(ctx, o.Cycle))
	}
	return map[string]string{"account_id": a.ID}, err
}

func (s *Service) attentionErr(ctx context.Context, id, why string) error {
	if err := s.attention(ctx, id, why); err != nil {
		s.log.Error("store: marking an order", "order", id, "error", err)
	}
	return errors.New(why)
}

// setCharge records the parts of an order's amount.
func setCharge(ctx context.Context, tx *sql.Tx, id string, c Charge) error {
	_, err := tx.ExecContext(ctx, `UPDATE orders SET price_minor = ?, discount_minor = ?, net_minor = ?, tax_minor = ?, tax_name = ?, tax_bp = ?, reverse_charge = ?, amount_minor = ?,
		tax2_name = ?, tax2_bp = ?, tax2_minor = ? WHERE id = ?`,
		c.PriceMinor, c.DiscountMinor, c.NetMinor, c.TaxMinor, c.TaxName, c.TaxBP, c.ReverseCharge, c.TotalMinor, c.Tax2Name, c.Tax2BP, c.Tax2Minor, id)
	return err
}

func couponCode(c string) string { return strings.ToUpper(strings.TrimSpace(c)) }
