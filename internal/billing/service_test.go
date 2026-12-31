package billing

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/accounts"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

const whsec = "whsec_testsecret"

type fakeAccts struct {
	mu                sync.Mutex
	made              []accounts.CreateInput
	fail              error
	suspendErr        error
	suspended, lifted []string
	applied           []string
	terminated        []string
	nextN             int
	updateErr         error
	updated           []accounts.UpdateInput
	owners            []string
}

func (f *fakeAccts) Create(_ context.Context, _ auth.Client, p *auth.Principal, in accounts.CreateInput) (accounts.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// The owner must be a real admin login (a foreign key), not "system", or the reseller whose store sold it.
	if (p.Login.Role != store.RoleAdmin || p.Login.ID != "ADM") && (p.Login.Role != store.RoleReseller || p.Login.ID != "RES") {
		return accounts.Account{}, apperr.ErrForbidden
	}
	if f.fail != nil {
		return accounts.Account{}, f.fail
	}
	f.made = append(f.made, in)
	f.owners = append(f.owners, p.Login.ID)
	f.nextN++
	return accounts.Account{ID: "ACC" + strconv.Itoa(f.nextN)}, nil
}

func (f *fakeAccts) Suspend(_ context.Context, _ auth.Client, p *auth.Principal, id, _ string) (accounts.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p.Login.ID != "ADM" && p.Login.ID != "RES" {
		return accounts.Account{}, apperr.ErrForbidden
	}
	if f.suspendErr != nil {
		return accounts.Account{}, f.suspendErr
	}
	f.suspended = append(f.suspended, id)
	return accounts.Account{ID: id}, nil
}

func (f *fakeAccts) Unsuspend(_ context.Context, _ auth.Client, p *auth.Principal, id string) (accounts.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p.Login.ID != "ADM" && p.Login.ID != "RES" {
		return accounts.Account{}, apperr.ErrForbidden
	}
	f.lifted = append(f.lifted, id)
	return accounts.Account{ID: id}, nil
}

func (f *fakeAccts) Get(_ context.Context, p *auth.Principal, id string) (accounts.Account, error) {
	if p.Login.ID != "ADM" && p.Login.ID != "RES" && p != system {
		return accounts.Account{}, apperr.ErrForbidden
	}
	return accounts.Account{ID: id, Email: "keep@example.com", PHPVersion: "8.3"}, nil
}

func (f *fakeAccts) Update(_ context.Context, _ auth.Client, p *auth.Principal, id string, in accounts.UpdateInput) (accounts.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p.Login.ID != "ADM" && p.Login.ID != "RES" {
		return accounts.Account{}, apperr.ErrForbidden
	}
	if f.updateErr != nil {
		return accounts.Account{}, f.updateErr
	}
	f.updated = append(f.updated, in)
	return accounts.Account{ID: id}, nil
}

func (f *fakeAccts) ApplyNow(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applied = append(f.applied, id)
	return nil
}

func (f *fakeAccts) Terminate(_ context.Context, _ auth.Client, p *auth.Principal, id, confirm string) (accounts.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if (p.Login.ID != "ADM" && p.Login.ID != "RES") || confirm == "" {
		return accounts.Account{}, apperr.ErrForbidden
	}
	f.terminated = append(f.terminated, id)
	return accounts.Account{ID: id}, nil
}

func (f *fakeAccts) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.made) }

type rig struct {
	sessions string // what Stripe lists as checkouts
	charges  []map[string][]string
	detached []string
	decline  bool // the saved card is declined
	t        *testing.T
	s        *Service
	db       *store.DB
	accts    *fakeAccts
	stripe   *httptest.Server
	forms    []map[string][]string
	idem     []string
	refunds  []string
	admin    *auth.Principal
}

func newRig(t *testing.T) *rig {
	t.Helper()
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: "F", Name: "F", Features: []string{"web"}}, true); err != nil {
			return err
		}
		if err := store.CreateLogin(ctx, tx, &store.Login{ID: "ADM", Username: "root1", Role: store.RoleAdmin, PasswordHash: "x"}); err != nil {
			return err
		}
		for _, id := range []string{"PBIG", "PFREE", "PHIDDEN"} {
			if err := store.SavePackage(ctx, tx, &store.Package{ID: id, Name: id, FeatureListID: "F", Limits: []byte("{}")}, true); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, db: db, accts: &fakeAccts{}, admin: &auth.Principal{Login: &store.Login{ID: "ADM", Role: store.RoleAdmin}, Session: &store.Session{}}}
	r.stripe = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_ = req.ParseForm()
		if u, _, _ := req.BasicAuth(); u != "sk_test_abc" || (req.URL.Path != "/v1/checkout/sessions" && req.URL.Path != "/v1/refunds" && !strings.HasPrefix(req.URL.Path, "/v1/payment_")) {
			http.Error(w, `{"error":{"message":"no"}}`, http.StatusUnauthorized)
			return
		}
		if strings.HasPrefix(req.URL.Path, "/v1/payment_") { // saved cards (ADR-0222)
			switch {
			case req.Method == http.MethodGet: // the payment of a checkout, with its card
				fmt.Fprint(w, `{"id":"pi_1","payment_method":{"id":"pm_1","card":{"brand":"visa","last4":"4242","exp_month":4,"exp_year":2030}}}`)
			case strings.HasSuffix(req.URL.Path, "/detach"):
				r.detached = append(r.detached, req.URL.Path)
				fmt.Fprint(w, `{"id":"pm_1"}`)
			default:
				r.charges = append(r.charges, req.PostForm)
				r.idem = append(r.idem, req.Header.Get("Idempotency-Key"))
				if r.decline {
					http.Error(w, `{"error":{"type":"card_error","code":"card_declined","message":"Your card was declined."}}`, http.StatusPaymentRequired)
					return
				}
				fmt.Fprintf(w, `{"id":"pi_auto%d","status":"succeeded"}`, len(r.charges))
			}
			return
		}
		if req.Method == http.MethodGet { // the list of checkouts, for reconciliation (ADR-0218)
			fmt.Fprint(w, firstNonEmpty(r.sessions, `{"data":[],"has_more":false}`))
			return
		}
		if req.URL.Path == "/v1/refunds" {
			r.refunds = append(r.refunds, req.PostForm.Get("payment_intent")+"|"+req.Header.Get("Idempotency-Key"))
			fmt.Fprint(w, `{"id":"re_1","status":"succeeded"}`)
			return
		}
		r.forms = append(r.forms, req.PostForm)
		r.idem = append(r.idem, req.Header.Get("Idempotency-Key"))
		fmt.Fprintf(w, `{"id":"cs_%d","url":"https://pay.example/c/%d"}`, len(r.forms), len(r.forms))
	}))
	t.Cleanup(r.stripe.Close)
	q := jobs.NewQueue(db)
	box, _ := secretbox.New(make([]byte, secretbox.KeySize))
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	r.s = NewService(db, audit.NewRecorder(db), q, box, r.accts, r.stripe.URL, log)
	w := jobs.NewWorker(q, "test", log)
	w.Poll = 10 * time.Millisecond
	r.s.RegisterJobs(w)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { _ = w.Run(runCtx); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	return r
}

func (r *rig) configure() {
	r.t.Helper()
	ctx, c := context.Background(), auth.Client{}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{StripeKey: "sk_test_abc", StripeWebhook: whsec, SiteURL: "https://panel.example.com/"}); err != nil {
		r.t.Fatal(err)
	}
	for id, pr := range map[string]PriceInput{
		"PBIG": {PriceMinor: 500, Currency: "USD", ForSale: true, Blurb: "big"}, "PFREE": {Currency: "usd", ForSale: true}, "PHIDDEN": {PriceMinor: 100, Currency: "usd"},
	} {
		if _, err := r.s.SetPrice(ctx, c, r.admin, id, pr); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r *rig) order(pkg, user string) OrderResult {
	r.t.Helper()
	res, err := r.s.Place(context.Background(), auth.Client{}, OrderInput{PackageID: pkg, Email: user + "@example.com", Username: user, Domain: user + ".example.com", Password: "a long enough password 1"})
	if err != nil {
		r.t.Fatal(err)
	}
	return res
}

func (r *rig) status(id string) (st, detail string) {
	r.t.Helper()
	if err := r.db.R.QueryRow(`SELECT status, detail FROM orders WHERE id = ?`, id).Scan(&st, &detail); err != nil {
		r.t.Fatal(err)
	}
	return st, detail
}

// mailed waits until the store's queued emails are sent (B8: they go through the job queue).
func (r *rig) mailed() {
	r.t.Helper()
	for range 6000 {
		var n int
		if err := r.db.R.QueryRow(`SELECT COUNT(*) FROM billing_emails WHERE status = 'queued'`).Scan(&n); err == nil && n == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.t.Fatal("emails still queued")
}

// idle reports whether no job is running: one sets an order's status before it writes the email about it.
func (r *rig) idle() bool {
	var n int
	return r.db.W.QueryRow(`SELECT COUNT(*) FROM jobs WHERE status = 'running'`).Scan(&n) == nil && n == 0
}

func (r *rig) waitStatus(id, want string) {
	r.t.Helper()
	for range 6000 {
		if st, _ := r.status(id); st == want && r.idle() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	st, d := r.status(id)
	r.t.Fatalf("order %s is %s (%s), want %s", id, st, d, want)
}

func sign(body string, at time.Time) string {
	ts := strconv.FormatInt(at.Unix(), 10)
	m := hmac.New(sha256.New, []byte(whsec))
	m.Write([]byte(ts + "." + body))
	return "t=" + ts + ",v1=" + hex.EncodeToString(m.Sum(nil))
}

func completed(evID, orderID, session string, amount int, cur string) string {
	return fmt.Sprintf(`{"id":%q,"type":"checkout.session.completed","data":{"object":{"id":%q,"payment_status":"paid","amount_total":%d,"currency":%q,"client_reference_id":%q}}}`, evID, session, amount, cur, orderID)
}

func (r *rig) hook(body string) error {
	return r.s.Webhook(context.Background(), auth.Client{}, []byte(body), sign(body, r.s.now()))
}

func TestPaidOrderBecomesOneAccount(t *testing.T) {
	r := newRig(t)
	r.configure()
	o := r.order("PBIG", "alice")
	if o.Status != AwaitingPayment || o.CheckoutURL != "https://pay.example/c/1" {
		t.Fatalf("order: %+v", o)
	}
	f := r.forms[0]
	if f["line_items[0][price_data][unit_amount]"][0] != "500" || f["line_items[0][price_data][currency]"][0] != "usd" ||
		f["client_reference_id"][0] != o.ID || f["success_url"][0] != "https://panel.example.com/store?order="+o.ID+"&paid=1" || r.idem[0] != "order-"+o.ID {
		t.Fatalf("form sent to Stripe: %v %v", f, r.idem)
	}
	if st, _ := r.s.PublicStatus(context.Background(), o.ID); st != AwaitingPayment || r.accts.count() != 0 {
		t.Fatal("an unpaid order must not make an account")
	}
	body := completed("evt_1", o.ID, "cs_1", 500, "usd")
	// The event must be signed by Stripe's secret, and fresh.
	if err := r.s.Webhook(context.Background(), auth.Client{}, []byte(body), "t=1,v1=00"); err == nil {
		t.Fatal("an unsigned event was accepted")
	}
	if err := r.s.Webhook(context.Background(), auth.Client{}, []byte(body), sign(body, time.Now().Add(-time.Hour))); err == nil {
		t.Fatal("an old event was accepted")
	}
	if err := r.s.Webhook(context.Background(), auth.Client{}, []byte(body+" "), sign(body, time.Now())); err == nil {
		t.Fatal("a changed body was accepted")
	}
	for range 3 { // Stripe retries; a second delivery of the same event, and a different event for the same order
		if err := r.hook(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.hook(completed("evt_2", o.ID, "cs_1", 500, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(o.ID, Active)
	time.Sleep(100 * time.Millisecond)
	if n := r.accts.count(); n != 1 {
		t.Fatalf("%d accounts for one payment", n)
	}
	in := r.accts.made[0]
	if in.Username != "alice" || in.Domain != "alice.example.com" || in.PackageID != "PBIG" || in.Password != "a long enough password 1" || in.Email != "alice@example.com" {
		t.Fatalf("account input: %+v", in)
	}
	var sealed []byte
	var acc string
	if err := r.db.R.QueryRow(`SELECT password_sealed, account_id FROM orders WHERE id = ?`, o.ID).Scan(&sealed, &acc); err != nil || sealed != nil || acc != "ACC1" {
		t.Fatalf("after: %v %v %v", sealed, acc, err)
	}
}

func TestWrongAmountNeedsAPerson(t *testing.T) {
	r := newRig(t)
	r.configure()
	o := r.order("PBIG", "bob")
	if err := r.hook(completed("evt_9", o.ID, "cs_1", 1, "usd")); err != nil {
		t.Fatal(err)
	}
	if st, d := r.status(o.ID); st != NeedsAttention || d == "" {
		t.Fatalf("%s %q", st, d)
	}
	o2 := r.order("PBIG", "carol") // a payment for another session than the one made for the order
	if err := r.hook(completed("evt_10", o2.ID, "cs_other", 500, "usd")); err != nil {
		t.Fatal(err)
	}
	if st, _ := r.status(o2.ID); st != NeedsAttention || r.accts.count() != 0 {
		t.Fatal("a payment for another session made an account")
	}
}

func TestTakenNameNeedsAttentionThenRetry(t *testing.T) {
	r := newRig(t)
	r.configure()
	o := r.order("PBIG", "dave")
	r.accts.fail = apperr.NewConflict("domain_taken", "another account already uses this domain")
	if err := r.s.MarkPaid(context.Background(), auth.Client{}, r.admin, o.ID, MarkPaidInput{}); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(o.ID, NeedsAttention)
	if err := r.s.MarkPaid(context.Background(), auth.Client{}, r.admin, o.ID, MarkPaidInput{}); err == nil {
		t.Fatal("a second mark-as-paid was accepted")
	}
	r.accts.mu.Lock()
	r.accts.fail = nil
	r.accts.mu.Unlock()
	if err := r.s.Retry(context.Background(), auth.Client{}, r.admin, o.ID); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(o.ID, Active)
}

func TestFreePlanAndRefusals(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	in := OrderInput{PackageID: "PBIG", Email: "e@example.com", Username: "erin", Domain: "erin.example.com", Password: "a long enough password 1"}
	if _, err := r.s.Place(ctx, auth.Client{}, in); err == nil {
		t.Fatal("an order for a package that is not for sale was accepted")
	}
	r.configure()
	var c *apperr.Conflict
	if _, err := r.s.Place(ctx, auth.Client{}, OrderInput{PackageID: "PHIDDEN", Email: "e@example.com", Username: "erin", Domain: "erin.example.com", Password: "a long enough password 1"}); err == nil {
		t.Fatal("a hidden package was sold")
	}
	free := in
	free.PackageID = "PFREE"
	res, err := r.s.Place(ctx, auth.Client{}, free)
	if err != nil || res.CheckoutURL != "" || len(r.forms) != 0 {
		t.Fatalf("free order: %+v %v, stripe calls %d", res, err, len(r.forms))
	}
	r.waitStatus(res.ID, Active)
	for _, bad := range []OrderInput{
		{PackageID: "PBIG", Email: "nope", Username: "x1", Domain: "x1.example.com", Password: "a long enough password 1"},
		{PackageID: "PBIG", Email: "a@example.com", Username: "x1", Domain: "x1.example.com", Password: "short"},
		{PackageID: "PBIG", Email: "a@example.com", Username: "Bad Name", Domain: "x1.example.com", Password: "a long enough password 1"},
	} {
		if _, err := r.s.Place(ctx, auth.Client{}, bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	// the name is taken by an account
	if err := r.db.Tx(ctx, func(tx *sql.Tx) error {
		return store.InsertAccount(ctx, tx, &store.Account{ID: "T", Username: "taken", UID: 10009, PackageID: "PBIG", PrimaryDomain: "t.example.com", Status: store.AccountActive})
	}); err != nil {
		t.Fatal(err)
	}
	in.PackageID, in.Username = "PBIG", "taken"
	if _, err := r.s.Place(ctx, auth.Client{}, in); !errors.As(err, &c) {
		t.Fatalf("a taken username: %v", err)
	}
	// only an admin sets prices, and only for admin-owned packages that exist
	user := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser}, Session: &store.Session{}}
	if _, err := r.s.SetPrice(ctx, auth.Client{}, user, "PBIG", PriceInput{Currency: "usd"}); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("%v", err)
	}
	if _, err := r.s.SetPrice(ctx, auth.Client{}, r.admin, "nope", PriceInput{Currency: "usd"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("%v", err)
	}
	if _, err := r.s.SetPrice(ctx, auth.Client{}, r.admin, "PBIG", PriceInput{Currency: "dollars"}); err == nil {
		t.Fatal("a bad currency was accepted")
	}
}

func TestPaymentsOffWithoutKeys(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, err := r.s.SetPrice(ctx, auth.Client{}, r.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: true}); err != nil {
		t.Fatal(err)
	}
	_, err := r.s.Place(ctx, auth.Client{}, OrderInput{PackageID: "PBIG", Email: "e@example.com", Username: "fay", Domain: "fay.example.com", Password: "a long enough password 1"})
	var c *apperr.Conflict
	if !errors.As(err, &c) || c.Code != "payments_off" {
		t.Fatalf("%v", err)
	}
	g, _ := r.s.GetSettings(ctx, r.admin)
	if g.KeySet || g.WebhookSet {
		t.Fatalf("%+v", g)
	}
	if err := r.s.Webhook(ctx, auth.Client{}, []byte("{}"), sign("{}", time.Now())); err == nil {
		t.Fatal("a webhook was accepted with no secret set")
	}
}

// A provider who takes only bank transfers still sells: the order waits on its invoice until the admin marks it paid.
func TestBankTransferOnlyStore(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, err := r.s.SetPrice(ctx, auth.Client{}, r.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: true}); err != nil {
		t.Fatal(err)
	}
	r.configure() // Stripe was set up once, then the provider turns it off
	if _, err := r.s.SaveSettings(ctx, auth.Client{}, r.admin, SettingsInput{StripeRemove: true, SiteURL: "https://panel.example.com", Invoicing: &Invoicing{DaysBefore: 7, GraceDays: 3, Bank: "IBAN DE00 1234"}}); err != nil {
		t.Fatal(err)
	}
	if g, _ := r.s.GetSettings(ctx, r.admin); g.KeySet || g.WebhookSet {
		t.Fatalf("Stripe still set: %+v", g)
	}
	res, err := r.s.Place(ctx, auth.Client{}, OrderInput{PackageID: "PBIG", Email: "e@example.com", Username: "fay", Domain: "fay.example.com", Password: "a long enough password 1"})
	if err != nil || res.Status != AwaitingPayment || res.CheckoutURL != "" {
		t.Fatalf("%+v %v", res, err)
	}
	inv, err := r.s.Invoice(ctx, res.ID)
	if err != nil || len(inv.Methods) != 1 || inv.Methods[0] != "bank" || inv.BankInstructions != "IBAN DE00 1234" {
		t.Fatalf("%+v %v", inv, err)
	}
	if err := r.s.MarkPaid(ctx, auth.Client{}, r.admin, res.ID, MarkPaidInput{}); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(res.ID, "active")
}

func TestStripeDownFallsBackToBankTransfer(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx := context.Background()
	// A key Stripe refuses, and bank details: the order becomes an invoice to pay by transfer instead of failing.
	if _, err := r.s.SaveSettings(ctx, auth.Client{}, r.admin, SettingsInput{StripeKey: "sk_test_revoked", SiteURL: "https://panel.example.com", Invoicing: &Invoicing{DaysBefore: 7, GraceDays: 3, Bank: "IBAN DE00 1234"}}); err != nil {
		t.Fatal(err)
	}
	res, err := r.s.Place(ctx, auth.Client{}, OrderInput{PackageID: "PBIG", Email: "e@example.com", Username: "hal", Domain: "hal.example.com", Password: "a long enough password 1"})
	if err != nil || res.Status != AwaitingPayment || res.CheckoutURL != "" {
		t.Fatalf("%+v %v", res, err)
	}
	if st, _ := r.status(res.ID); st != AwaitingPayment {
		t.Fatalf("status %s", st)
	}
	if _, err := r.s.Pay(ctx, auth.Client{}, res.ID, PayInput{Method: "stripe"}); err == nil || !strings.Contains(err.Error(), "another way") {
		t.Fatalf("pay by card: %v", err)
	}
	if st, _ := r.status(res.ID); st != AwaitingPayment {
		t.Fatalf("after a failed card page: %s", st)
	}
}

type quiet struct{}

func (quiet) Progress(int)        {}
func (quiet) Logf(string, ...any) {}

func (r *rig) subscription(acc string) (until time.Time, state string) {
	r.t.Helper()
	var u string
	if err := r.db.R.QueryRow(`SELECT paid_until, state FROM subscriptions WHERE account_id = ?`, acc).Scan(&u, &state); err != nil {
		r.t.Fatal(err)
	}
	until, _ = store.ParseTime(u)
	return until, state
}

func TestRenewalsSuspendAndRenewLifts(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx := context.Background()
	if _, err := r.s.SetPrice(ctx, auth.Client{}, r.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: true, Cycle: "monthly"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.SetPrice(ctx, auth.Client{}, r.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: true, Cycle: "weekly"}); err == nil {
		t.Fatal("a cycle of weekly was accepted")
	}
	o := r.order("PBIG", "gina")
	if err := r.hook(completed("evt_g1", o.ID, "cs_1", 500, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(o.ID, Active)
	until, state := r.subscription("ACC1")
	if state != "active" || until.Before(time.Now().AddDate(0, 0, 27)) || until.After(time.Now().AddDate(0, 0, 32)) {
		t.Fatalf("subscription: %v %s", until, state)
	}
	// Inside the grace days nothing happens; after them the account is suspended, once.
	r.s.now = func() time.Time { return until.AddDate(0, 0, 2) }
	if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil || len(r.accts.suspended) != 0 {
		t.Fatalf("early: %v %v", err, r.accts.suspended)
	}
	r.s.now = func() time.Time { return until.AddDate(0, 0, graceDays+1) }
	if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil || len(r.accts.suspended) != 1 {
		t.Fatalf("late: %v %v", err, r.accts.suspended)
	}
	if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil || len(r.accts.suspended) != 1 {
		t.Fatal("suspended twice")
	}
	if _, st := r.subscription("ACC1"); st != "suspended" {
		t.Fatal(st)
	}
	// Renewing needs the username and the email of the order, and works while suspended.
	var c *apperr.Conflict
	for _, bad := range []RenewInput{{Username: "gina", Email: "other@example.com"}, {Username: "nobody", Email: "gina@example.com"}, {}} {
		if _, err := r.s.Renew(ctx, auth.Client{}, bad); !errors.As(err, &c) || c.Code != "no_subscription" {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
	res, err := r.s.Renew(ctx, auth.Client{}, RenewInput{Username: "Gina", Email: "GINA@example.com"})
	if err != nil || res.CheckoutURL == "" {
		t.Fatalf("%+v %v", res, err)
	}
	body := completed("evt_g2", res.ID, "cs_2", 500, "usd")
	for range 3 {
		if err := r.hook(body); err != nil {
			t.Fatal(err)
		}
	}
	r.waitStatus(res.ID, Active)
	time.Sleep(100 * time.Millisecond)
	until2, state := r.subscription("ACC1")
	now := r.s.now()
	if state != "active" || len(r.accts.lifted) != 1 || until2.Before(now.AddDate(0, 0, 27)) || until2.After(now.AddDate(0, 0, 32)) || r.accts.count() != 1 {
		t.Fatalf("after renewal: %v %s lifted %v accounts %d", until2, state, r.accts.lifted, r.accts.count())
	}
	// An account an admin suspended already is left alone: a payment must not lift that.
	r.s.now = func() time.Time { return until2.AddDate(0, 0, graceDays+1) }
	r.accts.suspendErr = apperr.NewConflict("bad_state", "already suspended")
	if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil {
		t.Fatal(err)
	}
	if _, st := r.subscription("ACC1"); st != "active" {
		t.Fatal("an admin's suspension became ours: " + st)
	}
	// B11: one that cannot be suspended now is noted for the alerts, and the run does not stop there.
	r.accts.suspendErr = errors.New("node offline")
	res2, err := r.s.renewalsJob(ctx, nil, quiet{})
	if err != nil || res2.(map[string]int)["suspend_failed"] != 1 {
		t.Fatalf("%v %v", res2, err)
	}
	if _, _, _, n, err := r.s.AlertCounts(ctx); err != nil || n != 1 {
		t.Fatalf("not in the alerts: %d %v", n, err)
	}
	// An account that no longer exists drops its subscription.
	r.accts.suspendErr = store.ErrNotFound
	if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = r.db.R.QueryRow(`SELECT COUNT(*) FROM subscriptions`).Scan(&n)
	if n != 0 {
		t.Fatal("the subscription of a removed account stayed")
	}
}

func TestCustomerEmails(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx := context.Background()
	var mu sync.Mutex
	var subjects []string
	r.s.UseMail(func(_ context.Context, to, subject, body string) error {
		mu.Lock()
		defer mu.Unlock()
		if to != "hal@example.com" || body == "" {
			t.Errorf("mail to %q: %q", to, body)
		}
		subjects = append(subjects, subject)
		return nil // a failing one is retried: TestMailIsRetriedAndLogged
	})
	got := func() []string { r.mailed(); mu.Lock(); defer mu.Unlock(); return append([]string(nil), subjects...) }
	if _, err := r.s.SetPrice(ctx, auth.Client{}, r.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: true, Cycle: "monthly"}); err != nil {
		t.Fatal(err)
	}
	o := r.order("PBIG", "hal")
	if err := r.hook(completed("evt_h1", o.ID, "cs_1", 500, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(o.ID, Active)
	time.Sleep(100 * time.Millisecond)
	if g := got(); len(g) != 1 || g[0] != "Your hosting is ready" {
		t.Fatalf("after the order: %v", g)
	}
	until, _ := r.subscription("ACC1")
	run := func(at time.Time) {
		r.s.now = func() time.Time { return at }
		if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil {
			t.Fatal(err)
		}
	}
	run(until.AddDate(0, 0, -10))
	run(until.AddDate(0, 0, -5))
	run(until.AddDate(0, 0, -4)) // one reminder for the period, not one a day
	if g := got(); len(g) != 2 || g[1] != "Your hosting renews soon" {
		t.Fatalf("reminders: %v", g)
	}
	run(until.AddDate(0, 0, graceDays+1))
	if g := got(); len(g) != 3 || g[2] != "Your hosting was suspended" {
		t.Fatalf("suspension: %v", g)
	}
	res, err := r.s.Renew(ctx, auth.Client{}, RenewInput{Username: "hal", Email: "hal@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.hook(completed("evt_h2", res.ID, "cs_2", 500, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(res.ID, Active)
	time.Sleep(100 * time.Millisecond)
	if g := got(); len(g) != 4 || g[3] != "Renewal received" {
		t.Fatalf("renewal: %v", g)
	}
}

func TestPublicFormsAreRateLimited(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	var rl *auth.RateLimitedError
	for i := range 25 {
		_, err := r.s.Renew(ctx, auth.Client{IP: "203.0.113.9"}, RenewInput{Username: "x", Email: "x@example.com"})
		if limited := errors.As(err, &rl); limited != (i >= 20) {
			t.Fatalf("request %d: limited=%v err=%v", i+1, limited, err)
		}
	}
	if _, err := r.s.Renew(ctx, auth.Client{IP: "203.0.113.10"}, RenewInput{Username: "x", Email: "x@example.com"}); errors.As(err, &rl) {
		t.Fatal("another address was limited")
	}
}

func TestAdminManagesSubscriptions(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: true, Cycle: "yearly"}); err != nil {
		t.Fatal(err)
	}
	o := r.order("PBIG", "ivy")
	if err := r.hook(completed("evt_i1", o.ID, "cs_1", 500, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(o.ID, Active)
	list, err := r.s.Subscriptions(ctx, r.admin)
	if err != nil || len(list) != 1 || list[0].Username != "ivy" || list[0].Cycle != "yearly" {
		t.Fatalf("%+v %v", list, err)
	}
	user := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser}, Session: &store.Session{}}
	if _, err := r.s.Subscriptions(ctx, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatal(err)
	}
	if err := r.s.SetPaidUntil(ctx, c, user, "ACC1", time.Now()); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatal(err)
	}
	if err := r.s.SetPaidUntil(ctx, c, r.admin, "ACC1", time.Now().AddDate(30, 0, 0)); err == nil {
		t.Fatal("a date thirty years ahead was accepted")
	}
	if err := r.s.SetPaidUntil(ctx, c, r.admin, "nope", time.Now().AddDate(0, 1, 0)); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	// suspended, then given more time: let back in
	if _, err := r.db.W.Exec(`UPDATE subscriptions SET state = 'suspended'`); err != nil {
		t.Fatal(err)
	}
	want := time.Now().AddDate(0, 2, 0).UTC().Truncate(time.Second)
	if err := r.s.SetPaidUntil(ctx, c, r.admin, "ACC1", want); err != nil {
		t.Fatal(err)
	}
	if until, st := r.subscription("ACC1"); st != "active" || !until.Truncate(time.Second).Equal(want) || len(r.accts.lifted) != 1 {
		t.Fatalf("%v %s %v", until, st, r.accts.lifted)
	}
	if err := r.s.CancelSubscription(ctx, c, r.admin, "ACC1"); err != nil {
		t.Fatal(err)
	}
	if err := r.s.CancelSubscription(ctx, c, r.admin, "ACC1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := r.s.Renew(ctx, c, RenewInput{Username: "ivy", Email: "ivy@example.com"}); err == nil {
		t.Fatal("a cancelled subscription was renewed")
	}
}

func TestReceiptsAreNumbered(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx := context.Background()
	a, b := r.order("PBIG", "jo"), r.order("PBIG", "kim")
	if _, err := r.s.Receipt(ctx, a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an unpaid order has a receipt: %v", err)
	}
	if err := r.hook(completed("evt_j1", b.ID, "cs_2", 500, "usd")); err != nil {
		t.Fatal(err)
	}
	if err := r.hook(completed("evt_j2", b.ID, "cs_2", 500, "usd")); err != nil { // a replay keeps its number
		t.Fatal(err)
	}
	if err := r.hook(completed("evt_j3", a.ID, "cs_1", 500, "usd")); err != nil {
		t.Fatal(err)
	}
	rb, err := r.s.Receipt(ctx, b.ID)
	if err != nil || rb.Number != 1 || rb.AmountMinor != 500 || rb.Email != "kim@example.com" || rb.Package != "PBIG" || rb.Kind != "new" {
		t.Fatalf("%+v %v", rb, err)
	}
	if ra, err := r.s.Receipt(ctx, a.ID); err != nil || ra.Number != 2 {
		t.Fatalf("%+v %v", ra, err)
	}
	if _, err := r.s.Receipt(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestReceiptKeepsTheSellerAndTaxOfThatDay(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	save := func(sl Seller) {
		if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Seller: &sl}); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []Seller{{TaxBP: 2000}, {TaxBP: 20000, TaxName: "VAT"}, {Name: string(make([]byte, 200))}} {
		if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Seller: &bad}); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	save(Seller{Name: "Acme Hosting", Address: "1 Main St", TaxID: "XX123", TaxName: "VAT", TaxBP: 2000})
	a := r.order("PBIG", "lee")
	if err := r.hook(completed("evt_l1", a.ID, "cs_1", 500, "usd")); err != nil {
		t.Fatal(err)
	}
	save(Seller{Name: "Other Name", TaxName: "GST", TaxBP: 500}) // later changes must not touch the paid order
	x, err := r.s.Receipt(ctx, a.ID)
	if err != nil || x.Seller.Name != "Acme Hosting" || x.TaxMinor != 83 || x.NetMinor != 417 || x.AmountMinor != 500 { // 500 includes 20%: 83.33 tax
		t.Fatalf("%+v %v", x, err)
	}
	b := r.order("PBIG", "mo")
	if err := r.hook(completed("evt_l2", b.ID, "cs_2", 500, "usd")); err != nil {
		t.Fatal(err)
	}
	if y, _ := r.s.Receipt(ctx, b.ID); y.Seller.Name != "Other Name" || y.TaxMinor != 24 {
		t.Fatalf("%+v", y)
	}
	g, _ := r.s.GetSettings(ctx, r.admin)
	if g.Seller.Name != "Other Name" {
		t.Fatal("the saved seller is not shown")
	}
	save(Seller{}) // saving without a seller block keeps the saved one
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com"}); err != nil {
		t.Fatal(err)
	}
}

func TestCatalogueShowsWhatThePackageGives(t *testing.T) {
	l := showLimits(`{"disk_mb": 5120, "mailboxes": null, "databases": 3}`)
	if l["disk_mb"] == nil || *l["disk_mb"] != 5120 || l["mailboxes"] != nil || *l["databases"] != 3 || len(l) != 6 {
		t.Fatalf("%v", l)
	}
	if l := showLimits("not json"); len(l) != 6 || l["disk_mb"] != nil {
		t.Fatal("a broken limits column must show as unlimited, not fail")
	}
	r := newRig(t)
	r.configure()
	pl, err := r.s.Catalogue(context.Background())
	if err != nil || len(pl) == 0 || len(pl[0].Limits) != 6 {
		t.Fatalf("%+v %v", pl, err)
	}
}

func TestRefund(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	o := r.order("PBIG", "ned")
	if err := r.s.Refund(ctx, c, r.admin, o.ID, RefundInput{}); err == nil {
		t.Fatal("an unpaid order was refunded")
	}
	body := fmt.Sprintf(`{"id":"evt_n1","type":"checkout.session.completed","data":{"object":{"id":"cs_1","payment_status":"paid","amount_total":500,"currency":"usd","client_reference_id":%q,"payment_intent":"pi_123"}}}`, o.ID)
	if err := r.hook(body); err != nil {
		t.Fatal(err)
	}
	user := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser}, Session: &store.Session{}}
	if err := r.s.Refund(ctx, c, user, o.ID, RefundInput{}); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatal(err)
	}
	if err := r.s.Refund(ctx, c, r.admin, "nope", RefundInput{}); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if err := r.s.Refund(ctx, c, r.admin, o.ID, RefundInput{}); err != nil {
		t.Fatal(err)
	}
	if len(r.refunds) != 1 || r.refunds[0] != "pi_123|refund-"+o.ID+"-1" {
		t.Fatalf("refund calls: %v", r.refunds)
	}
	var cf *apperr.Conflict
	if err := r.s.Refund(ctx, c, r.admin, o.ID, RefundInput{}); !errors.As(err, &cf) || cf.Code != "already_refunded" || len(r.refunds) != 1 {
		t.Fatalf("%v %v", err, r.refunds)
	}
	os, _ := r.s.Orders(ctx, r.admin)
	if len(os) != 1 || !os[0].Refunded {
		t.Fatalf("%+v", os)
	}
	// a free order has no payment to give back
	free := r.order("PFREE", "oli")
	if err := r.s.Refund(ctx, c, r.admin, free.ID, RefundInput{}); !errors.As(err, &cf) || cf.Code != "not_refundable" {
		t.Fatalf("%v", err)
	}
	// a payment intent in an event for a session that is not the order's is not kept
	p := r.order("PBIG", "pat")
	bad := fmt.Sprintf(`{"id":"evt_n2","type":"checkout.session.completed","data":{"object":{"id":"cs_other","payment_status":"paid","amount_total":500,"currency":"usd","client_reference_id":%q,"payment_intent":"pi_evil"}}}`, p.ID)
	_ = r.hook(bad)
	if err := r.s.Refund(ctx, c, r.admin, p.ID, RefundInput{}); !errors.As(err, &cf) || cf.Code != "not_refundable" {
		t.Fatalf("%v", err)
	}
}

func TestCustomerSeesAndRenewsTheirOwnPlan(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: true, Cycle: "monthly"}); err != nil {
		t.Fatal(err)
	}
	o := r.order("PBIG", "uma")
	if err := r.hook(completed("evt_u1", o.ID, "cs_1", 500, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(o.ID, Active)
	cust := func(acc, role string) *auth.Principal {
		return &auth.Principal{Login: &store.Login{ID: "L" + acc, Role: role, AccountID: acc}, Session: &store.Session{}}
	}
	mine := cust("ACC1", store.RoleUser)
	b, err := r.s.Billing(ctx, mine)
	if err != nil || b.Subscription == nil || b.Subscription.Username != "uma" || len(b.Receipts) != 1 || b.Receipts[0].OrderID != o.ID || b.Receipts[0].Number != 1 {
		t.Fatalf("%+v %v", b, err)
	}
	if other, err := r.s.Billing(ctx, cust("ACC9", store.RoleUser)); err != nil || other.Subscription != nil || len(other.Receipts) != 0 {
		t.Fatalf("another account sees %+v %v", other, err)
	}
	for _, p := range []*auth.Principal{cust("ACC1", store.RoleSubuser), r.admin, nil} {
		if _, err := r.s.Billing(ctx, p); !errors.Is(err, apperr.ErrForbidden) {
			t.Fatalf("%v", err)
		}
		if _, err := r.s.RenewMine(ctx, c, p); !errors.Is(err, apperr.ErrForbidden) {
			t.Fatalf("%v", err)
		}
	}
	res, err := r.s.RenewMine(ctx, c, mine)
	if err != nil || res.CheckoutURL == "" {
		t.Fatalf("%+v %v", res, err)
	}
	if err := r.hook(completed("evt_u2", res.ID, "cs_2", 500, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(res.ID, Active)
	b, _ = r.s.Billing(ctx, mine)
	if len(b.Receipts) != 2 || b.Receipts[0].Kind != "renewal" {
		t.Fatalf("%+v", b.Receipts)
	}
	var cf *apperr.Conflict
	if _, err := r.s.RenewMine(ctx, c, cust("ACC9", store.RoleUser)); !errors.As(err, &cf) || cf.Code != "no_subscription" {
		t.Fatalf("%v", err)
	}
}

func TestCancelAtTheEndOfThePaidTime(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	var mu sync.Mutex
	var subjects []string
	r.s.UseMail(func(_ context.Context, _, subject, _ string) error {
		mu.Lock()
		defer mu.Unlock()
		subjects = append(subjects, subject)
		return nil
	})
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: true, Cycle: "monthly"}); err != nil {
		t.Fatal(err)
	}
	o := r.order("PBIG", "val")
	if err := r.hook(completed("evt_v1", o.ID, "cs_1", 500, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(o.ID, Active)
	until, _ := r.subscription("ACC1")
	mine := &auth.Principal{Login: &store.Login{ID: "L1", Role: store.RoleUser, AccountID: "ACC1"}, Session: &store.Session{}}
	for _, p := range []*auth.Principal{r.admin, nil, {Login: &store.Login{Role: store.RoleSubuser, AccountID: "ACC1"}, Session: &store.Session{}}} {
		if err := r.s.SetCancelled(ctx, c, p, true); !errors.Is(err, apperr.ErrForbidden) {
			t.Fatalf("%v", err)
		}
	}
	var cf *apperr.Conflict
	if err := r.s.SetCancelled(ctx, c, &auth.Principal{Login: &store.Login{Role: store.RoleUser, AccountID: "ACC9"}, Session: &store.Session{}}, true); !errors.As(err, &cf) {
		t.Fatalf("an account that does not renew: %v", err)
	}
	if err := r.s.SetCancelled(ctx, c, mine, true); err != nil {
		t.Fatal(err)
	}
	if b, _ := r.s.Billing(ctx, mine); b.Subscription == nil || !b.Subscription.Cancelled {
		t.Fatal("the cancellation is not shown")
	}
	run := func(at time.Time) {
		r.s.now = func() time.Time { return at }
		if _, err := r.s.renewalsJob(ctx, nil, quiet{}); err != nil {
			t.Fatal(err)
		}
	}
	run(until.AddDate(0, 0, -3)) // inside the reminder window: a cancelled customer gets no reminder
	if len(r.accts.suspended) != 0 {
		t.Fatal("suspended before the end")
	}
	run(until.Add(time.Hour)) // an hour after the end: no grace days for a cancelled one
	r.mailed()
	mu.Lock()
	got := slices.DeleteFunc(append([]string(nil), subjects...), func(s string) bool { return s == "Your hosting is ready" }) // sent by the provisioning job, maybe not yet
	mu.Unlock()
	if len(r.accts.suspended) != 1 || len(got) != 1 || got[0] != "Your hosting has ended" {
		t.Fatalf("suspended %v, mails %v", r.accts.suspended, got)
	}
	// Taking it back in time, and a renewal, clear the flag.
	r2 := newRig(t)
	r2.configure()
	_, _ = r2.s.SetPrice(ctx, c, r2.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: true, Cycle: "monthly"})
	o2 := r2.order("PBIG", "wes")
	_ = r2.hook(completed("evt_w1", o2.ID, "cs_1", 500, "usd"))
	r2.waitStatus(o2.ID, Active)
	m2 := &auth.Principal{Login: &store.Login{ID: "L2", Role: store.RoleUser, AccountID: "ACC1"}, Session: &store.Session{}}
	if err := r2.s.SetCancelled(ctx, c, m2, true); err != nil {
		t.Fatal(err)
	}
	if err := r2.s.SetCancelled(ctx, c, m2, false); err != nil {
		t.Fatal(err)
	}
	if b, _ := r2.s.Billing(ctx, m2); b.Subscription.Cancelled {
		t.Fatal("not taken back")
	}
	_ = r2.s.SetCancelled(ctx, c, m2, true)
	res, err := r2.s.RenewMine(ctx, c, m2)
	if err != nil {
		t.Fatal(err)
	}
	_ = r2.hook(completed("evt_w2", res.ID, "cs_2", 500, "usd"))
	r2.waitStatus(res.ID, Active)
	time.Sleep(100 * time.Millisecond)
	if b, _ := r2.s.Billing(ctx, m2); b.Subscription.Cancelled {
		t.Fatal("a renewal must clear the cancellation")
	}
}

func TestPlanChangeAtRenewal(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	// PBIG is 5.00 monthly; PHIDDEN becomes a 12.00 yearly plan; PFREE stays paid once.
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: true, Cycle: "monthly"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PHIDDEN", PriceInput{PriceMinor: 1200, Currency: "usd", ForSale: true, Cycle: "yearly"}); err != nil {
		t.Fatal(err)
	}
	o := r.order("PBIG", "zed")
	if err := r.hook(completed("evt_z1", o.ID, "cs_1", 500, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(o.ID, Active)
	mine := &auth.Principal{Login: &store.Login{ID: "L1", Role: store.RoleUser, AccountID: "ACC1"}, Session: &store.Session{}}
	for _, p := range []*auth.Principal{r.admin, nil, {Login: &store.Login{Role: store.RoleSubuser, AccountID: "ACC1"}, Session: &store.Session{}}} {
		if err := r.s.SetNextPlan(ctx, c, p, "PHIDDEN", ""); !errors.Is(err, apperr.ErrForbidden) {
			t.Fatalf("%v", err)
		}
	}
	if err := r.s.SetNextPlan(ctx, c, mine, "PFREE", ""); err == nil {
		t.Fatal("a package paid once was accepted")
	}
	if err := r.s.SetNextPlan(ctx, c, mine, "nope", ""); err == nil {
		t.Fatal("a package that is not for sale was accepted")
	}
	if err := r.s.SetNextPlan(ctx, c, mine, "PHIDDEN", ""); err != nil {
		t.Fatal(err)
	}
	if b, _ := r.s.Billing(ctx, mine); b.Subscription.NextPackageID != "PHIDDEN" || b.Subscription.PackageID != "PBIG" {
		t.Fatalf("%+v", b.Subscription)
	}
	until, _ := r.subscription("ACC1")
	res, err := r.s.RenewMine(ctx, c, mine) // charged at the new package's price
	if err != nil || r.forms[len(r.forms)-1]["line_items[0][price_data][unit_amount]"][0] != "1200" {
		t.Fatalf("%v %v", err, r.forms[len(r.forms)-1])
	}
	if len(r.accts.updated) != 0 {
		t.Fatal("the package changed before it was paid")
	}
	if err := r.hook(completed("evt_z2", res.ID, "cs_2", 1200, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(res.ID, Active)
	time.Sleep(100 * time.Millisecond)
	if len(r.accts.updated) != 1 || r.accts.updated[0].PackageID != "PHIDDEN" || r.accts.updated[0].Email != "keep@example.com" || r.accts.updated[0].PHPVersion != "8.3" {
		t.Fatalf("the account was moved with %+v", r.accts.updated)
	}
	until2, _ := r.subscription("ACC1")
	b, _ := r.s.Billing(ctx, mine)
	sub := b.Subscription
	if sub.PackageID != "PHIDDEN" || sub.NextPackageID != "" || sub.Cycle != "yearly" || sub.AmountMinor != 1200 || sub.Package != "PHIDDEN" || until2.Before(until.AddDate(0, 11, 0)) {
		t.Fatalf("%+v until %v -> %v", sub, until, until2)
	}
	// Choosing the package it is on clears the choice; a move that fails is said on the order, and the period stays paid.
	if err := r.s.SetNextPlan(ctx, c, mine, "PBIG", ""); err != nil {
		t.Fatal(err)
	}
	r.accts.updateErr = apperr.NewConflict("php_not_allowed", "PHP 8.3 is not in this package")
	res, err = r.s.RenewMine(ctx, c, mine)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.hook(completed("evt_z3", res.ID, "cs_3", 500, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(res.ID, Active)
	time.Sleep(100 * time.Millisecond)
	os, _ := r.s.Orders(ctx, r.admin)
	found := false
	for _, x := range os {
		if x.ID == res.ID {
			found = strings.Contains(x.Detail, "could not be moved")
		}
	}
	if !found {
		t.Fatalf("no note on the order: %+v", os)
	}
	if err := r.s.SetNextPlan(ctx, c, mine, "PHIDDEN", ""); err != nil { // already on... the failed move left the subscription on PBIG: choosing PHIDDEN is a change
		t.Fatal(err)
	}
	if err := r.s.SetNextPlan(ctx, c, mine, "", ""); err != nil {
		t.Fatal(err)
	}
	if b, _ := r.s.Billing(ctx, mine); b.Subscription.NextPackageID != "" {
		t.Fatal("not cleared")
	}
}

func newRDAP(t *testing.T) *rdap {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.URL.Path == "/dns.json":
			fmt.Fprintf(w, `{"services":[[["com","uk"],["%s/rdap/"]]]}`, srv.URL)
		case req.URL.Path == "/rdap/domain/taken.com":
			fmt.Fprint(w, `{"ldhName":"taken.com","events":[{"eventAction":"registration","eventDate":"2020-05-01T00:00:00Z"},{"eventAction":"expiration","eventDate":"2031-05-01T00:00:00Z"}]}`)
		case req.URL.Path == "/rdap/domain/error.com":
			http.Error(w, "busy", http.StatusServiceUnavailable)
		case strings.HasPrefix(req.URL.Path, "/rdap/domain/"):
			http.NotFound(w, req) // not registered
		default:
			http.NotFound(w, req)
		}
	}))
	t.Cleanup(srv.Close)
	return &rdap{hc: srv.Client(), bootURL: srv.URL + "/dns.json", insecure: true}
}

func TestSellingDomains(t *testing.T) {
	r := newRig(t)
	r.configure()
	r.s.rdap = newRDAP(t)
	ctx, c := context.Background(), auth.Client{}
	var mu sync.Mutex
	var subjects []string
	r.s.UseMail(func(_ context.Context, to, subject, _ string) error {
		mu.Lock()
		defer mu.Unlock()
		subjects = append(subjects, to+"|"+subject)
		return nil
	})
	user := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser}, Session: &store.Session{}}
	if _, err := r.s.SetDomainPrice(ctx, c, user, DomainPrice{TLD: "com", PriceMinor: 1200, Currency: "usd", Enabled: true}); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatal(err)
	}
	for _, bad := range []DomainPrice{{TLD: "notatld", PriceMinor: 1, Currency: "usd"}, {TLD: "com", PriceMinor: -1, Currency: "usd"}, {TLD: "com", PriceMinor: 1, Currency: "dollars"}, {TLD: "blogspot.com", PriceMinor: 1, Currency: "usd"}} {
		if _, err := r.s.SetDomainPrice(ctx, c, r.admin, bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if _, err := r.s.SetDomainPrice(ctx, c, r.admin, DomainPrice{TLD: ".COM", PriceMinor: 1200, Currency: "USD", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.SetDomainPrice(ctx, c, r.admin, DomainPrice{TLD: "co.uk", PriceMinor: 900, Currency: "gbp", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// searching
	free, err := r.s.SearchDomain(ctx, c, "Free.com")
	if err != nil || free.Domain != "free.com" || !free.Orderable || free.PriceMinor != 1200 || free.Available == nil || !*free.Available {
		t.Fatalf("%+v %v", free, err)
	}
	if taken, _ := r.s.SearchDomain(ctx, c, "taken.com"); taken.Orderable || taken.Available == nil || *taken.Available {
		t.Fatalf("%+v", taken)
	}
	if unk, _ := r.s.SearchDomain(ctx, c, "error.com"); unk.Orderable || unk.Available != nil {
		t.Fatalf("a registry that cannot answer must not sell: %+v", unk)
	}
	if other, _ := r.s.SearchDomain(ctx, c, "free.org"); other.Orderable || other.PriceMinor != 0 {
		t.Fatalf("a TLD with no price: %+v", other)
	}
	for _, bad := range []string{"www.free.com", "com", "not a domain", ""} {
		if _, err := r.s.SearchDomain(ctx, c, bad); err == nil {
			t.Fatalf("searched %q", bad)
		}
	}
	// ordering
	in := DomainOrderInput{Domain: "free.com", Email: "dee@example.com", Years: 2}
	var cf *apperr.Conflict
	if _, err := r.s.PlaceDomain(ctx, c, DomainOrderInput{Domain: "taken.com", Email: "dee@example.com"}); !errors.As(err, &cf) || cf.Code != "domain_unavailable" {
		t.Fatalf("%v", err)
	}
	if _, err := r.s.PlaceDomain(ctx, c, DomainOrderInput{Domain: "free.org", Email: "dee@example.com"}); err == nil {
		t.Fatal("a TLD that is not sold was ordered")
	}
	if _, err := r.s.PlaceDomain(ctx, c, DomainOrderInput{Domain: "free.com", Email: "dee@example.com", Years: 11}); err == nil {
		t.Fatal("eleven years")
	}
	o, err := r.s.PlaceDomain(ctx, c, in)
	if err != nil || o.CheckoutURL == "" || r.forms[len(r.forms)-1]["line_items[0][price_data][unit_amount]"][0] != "2400" {
		t.Fatalf("%+v %v %v", o, err, r.forms)
	}
	if _, err := r.s.PlaceDomain(ctx, auth.Client{IP: "other"}, in); !errors.As(err, &cf) || cf.Code != "domain_unavailable" {
		t.Fatalf("a second buyer of the same name: %v", err)
	}
	if err := r.hook(completed("evt_d1", o.ID, "cs_1", 2400, "usd")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if st, _ := r.status(o.ID); st != Paid {
		t.Fatalf("a paid domain order must wait for the registration, not turn active: %s", st)
	}
	if r.accts.count() != 0 {
		t.Fatal("a domain order made an account")
	}
	if err := r.s.MarkRegistered(ctx, c, user, o.ID); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatal(err)
	}
	if err := r.s.MarkRegistered(ctx, c, r.admin, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if err := r.s.MarkRegistered(ctx, c, r.admin, o.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.s.MarkRegistered(ctx, c, r.admin, o.ID); !errors.As(err, &cf) || cf.Code != "not_paid" {
		t.Fatalf("%v", err)
	}
	if st, _ := r.status(o.ID); st != Active {
		t.Fatal(st)
	}
	r.mailed()
	mu.Lock()
	got := append([]string(nil), subjects...)
	mu.Unlock()
	if len(got) != 2 || got[0] != "dee@example.com|Payment received for free.com" || got[1] != "dee@example.com|Your domain free.com is registered" {
		t.Fatalf("mails: %v", got)
	}
	if rc, err := r.s.Receipt(ctx, o.ID); err != nil || rc.Kind != "domain" || rc.Domain != "free.com" || rc.AmountMinor != 2400 {
		t.Fatalf("%+v %v", rc, err)
	}
	// the registered name is not for sale again
	if _, err := r.s.PlaceDomain(ctx, auth.Client{IP: "x"}, in); !errors.As(err, &cf) {
		t.Fatalf("%v", err)
	}
	// delete a price
	if err := r.s.DeleteDomainPrice(ctx, c, r.admin, "co.uk"); err != nil {
		t.Fatal(err)
	}
	if err := r.s.DeleteDomainPrice(ctx, c, r.admin, "co.uk"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestRDAPRefusesLocalServers(t *testing.T) {
	r := &rdap{}
	for _, b := range []string{"http://rdap.example.com/", "https://127.0.0.1/rdap/", "https://localhost/", "https://rdap.internal/", "https://[::1]/", "ftp://x.example.com"} {
		if r.okBase(b) {
			t.Errorf("accepted %s", b)
		}
	}
	if !r.okBase("https://rdap.verisign.com/com/v1/") {
		t.Error("a normal registry was refused")
	}
}

func TestSummary(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	if _, err := r.s.SetPrice(ctx, c, r.admin, "PBIG", PriceInput{PriceMinor: 500, Currency: "usd", ForSale: true, Cycle: "monthly"}); err != nil {
		t.Fatal(err)
	}
	user := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser}, Session: &store.Session{}}
	if _, err := r.s.Summary(ctx, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatal(err)
	}
	empty, err := r.s.Summary(ctx, r.admin)
	if err != nil || len(empty.Revenue) != 0 || empty.ActiveSubscriptions != 0 {
		t.Fatalf("%+v %v", empty, err)
	}
	a, b, d := r.order("PBIG", "ann"), r.order("PBIG", "ben"), r.order("PBIG", "cat")
	body := func(id, ev, sess string, pi string) string {
		return fmt.Sprintf(`{"id":%q,"type":"checkout.session.completed","data":{"object":{"id":%q,"payment_status":"paid","amount_total":500,"currency":"usd","client_reference_id":%q,"payment_intent":%q}}}`, ev, sess, id, pi)
	}
	for i, o := range []OrderResult{a, b} {
		if err := r.hook(body(o.ID, fmt.Sprintf("evt_s%d", i), fmt.Sprintf("cs_%d", i+1), fmt.Sprintf("pi_%d", i))); err != nil {
			t.Fatal(err)
		}
		r.waitStatus(o.ID, Active)
	}
	if err := r.hook(completed("evt_s9", d.ID, "cs_wrong", 500, "usd")); err != nil { // wrong session: needs a person
		t.Fatal(err)
	}
	if err := r.s.Refund(ctx, c, r.admin, b.ID, RefundInput{}); err != nil {
		t.Fatal(err)
	}
	sm, err := r.s.Summary(ctx, r.admin)
	if err != nil {
		t.Fatal(err)
	}
	if len(sm.Revenue) != 1 || sm.Revenue[0] != (Money{AmountMinor: 500, Currency: "usd"}) || len(sm.RevenueThisMonth) != 1 || sm.RevenueThisMonth[0].AmountMinor != 500 {
		t.Fatalf("a refunded order must not count: %+v", sm)
	}
	if sm.ActiveSubscriptions != 2 || sm.NeedsAttention != 1 || sm.DueSoon != 0 || sm.SuspendedSubs != 0 || sm.AwaitingRegistration != 0 {
		t.Fatalf("%+v", sm)
	}
	// A part refund to the card takes off revenue; one to credit keeps the money in the store as credit (B2, ADR-0203).
	if err := r.s.Refund(ctx, c, r.admin, a.ID, RefundInput{AmountMinor: 100, Note: "a week unused"}); err != nil {
		t.Fatal(err)
	}
	if err := r.s.Refund(ctx, c, r.admin, a.ID, RefundInput{AmountMinor: 50, ToCredit: true}); err != nil {
		t.Fatal(err)
	}
	var bad *validate.Error
	if err := r.s.Refund(ctx, c, r.admin, a.ID, RefundInput{AmountMinor: 351}); !errors.As(err, &bad) {
		t.Fatalf("more than is left was refunded: %v", err)
	}
	if sm, _ := r.s.Summary(ctx, r.admin); len(sm.Revenue) != 1 || sm.Revenue[0].AmountMinor != 400 || sm.RevenueThisMonth[0].AmountMinor != 400 {
		t.Fatalf("part refunds: %+v", sm.Revenue)
	}
	ps, err := paymentsOf(ctx, r.db.R, a.ID)
	if err != nil || len(ps) != 3 || ps[0].Kind != payIn || ps[0].Reference != "pi_0" || ps[1].Method != "stripe" || ps[1].AmountMinor != 100 || ps[1].Note != "a week unused" || ps[2].Method != "credit" || ps[2].AmountMinor != 50 {
		t.Fatalf("%+v %v", ps, err)
	}
	if len(r.refunds) != 2 || r.refunds[1] != "pi_0|refund-"+a.ID+"-1" {
		t.Fatalf("refund calls: %v", r.refunds)
	}
	os, _ := r.s.Orders(ctx, r.admin)
	for _, o := range os {
		if o.ID == a.ID && o.Refunded {
			t.Fatal("a part refund marked the order refunded")
		}
	}
}

func TestStorePageWords(t *testing.T) {
	r := newRig(t)
	ctx, c := context.Background(), auth.Client{}
	save := func(pg *Page) error {
		_, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Page: pg})
		return err
	}
	if p, err := r.s.StorePage(ctx); err != nil || p != (Page{}) {
		t.Fatalf("%+v %v", p, err)
	}
	for _, bad := range []Page{{Title: strings.Repeat("x", 81)}, {Intro: strings.Repeat("x", 601)}, {TermsURL: "javascript:alert(1)"}, {TermsURL: "ftp://x.example/t"}, {TermsURL: "https://"}} {
		if err := save(&bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	want := Page{Title: "Acme Hosting", Intro: "Fast and friendly.", TermsURL: "https://acme.example/terms"}
	if err := save(&want); err != nil {
		t.Fatal(err)
	}
	if p, _ := r.s.StorePage(ctx); p != want {
		t.Fatalf("%+v", p)
	}
	if err := save(nil); err != nil { // leaving it out keeps it
		t.Fatal(err)
	}
	if p, _ := r.s.StorePage(ctx); p != want {
		t.Fatalf("%+v", p)
	}
	if g, _ := r.s.GetSettings(ctx, r.admin); g.Page != want {
		t.Fatalf("%+v", g.Page)
	}
}

func TestStripeRefundAndDisputeEvents(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx := context.Background()
	pay := func(user, ev, pi string) OrderResult {
		o := r.order("PBIG", user)
		sess := fmt.Sprintf("cs_%d", len(r.forms))
		body := fmt.Sprintf(`{"id":%q,"type":"checkout.session.completed","data":{"object":{"id":%q,"payment_status":"paid","amount_total":500,"currency":"usd","client_reference_id":%q,"payment_intent":%q}}}`, ev, sess, o.ID, pi)
		if err := r.hook(body); err != nil {
			t.Fatal(err)
		}
		r.waitStatus(o.ID, Active)
		return o
	}
	charge := func(ev, typ, pi string, extra string) string {
		return fmt.Sprintf(`{"id":%q,"type":%q,"data":{"object":{"id":"ch_1","payment_intent":%q,"amount":500%s}}}`, ev, typ, pi, extra)
	}
	view := func(id string) Order {
		os, _ := r.s.Orders(ctx, r.admin)
		for _, o := range os {
			if o.ID == id {
				return o
			}
		}
		t.Fatalf("no order %s", id)
		return Order{}
	}
	a := pay("gus", "evt_r1", "pi_a")
	b := pay("hal2", "evt_r2", "pi_b")
	d := pay("ivo", "evt_r3", "pi_d")
	// a refund made in the Stripe dashboard shows up here, once
	full := charge("evt_c1", "charge.refunded", "pi_a", `,"amount_refunded":500,"refunded":true`)
	for range 2 {
		if err := r.hook(full); err != nil {
			t.Fatal(err)
		}
	}
	if !view(a.ID).Refunded {
		t.Fatal("a full refund in Stripe was not seen")
	}
	if r.s.Refund(ctx, auth.Client{}, r.admin, a.ID, RefundInput{}) == nil {
		t.Fatal("refunded again")
	}
	// a partial refund is noted and recorded, once
	if err := r.hook(charge("evt_c2", "charge.refunded", "pi_b", `,"amount_refunded":200,"refunded":false`)); err != nil {
		t.Fatal(err)
	}
	if o := view(b.ID); o.Refunded || !strings.Contains(o.Detail, "200 of 500") {
		t.Fatalf("%+v", o)
	}
	// a dispute is flagged and counted
	if err := r.hook(charge("evt_c3", "charge.dispute.created", "pi_d", `,"reason":"fraudulent"`)); err != nil {
		t.Fatal(err)
	}
	if o := view(d.ID); !o.Disputed || !strings.Contains(o.Detail, "fraudulent") || o.Status != Active {
		t.Fatalf("%+v", o)
	}
	if sm, _ := r.s.Summary(ctx, r.admin); sm.Disputes != 1 || len(sm.Revenue) != 1 || sm.Revenue[0].AmountMinor != 800 { // 3 × 500, less the full and the part refund
		t.Fatalf("%+v", sm)
	}
	// a payment that is not ours, one with no intent, and a bad signature change nothing
	if err := r.hook(charge("evt_c4", "charge.dispute.created", "pi_unknown", "")); err != nil {
		t.Fatal(err)
	}
	if err := r.hook(charge("evt_c5", "charge.refunded", "", "")); err != nil {
		t.Fatal(err)
	}
	if err := r.s.Webhook(ctx, auth.Client{}, []byte(full), "t=1,v1=00"); err == nil {
		t.Fatal("an unsigned refund event was accepted")
	}
}

func TestClearDispute(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	o := r.order("PBIG", "jan")
	body := fmt.Sprintf(`{"id":"evt_x1","type":"checkout.session.completed","data":{"object":{"id":"cs_1","payment_status":"paid","amount_total":500,"currency":"usd","client_reference_id":%q,"payment_intent":"pi_j"}}}`, o.ID)
	if err := r.hook(body); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(o.ID, Active)
	var cf *apperr.Conflict
	if err := r.s.ClearDispute(ctx, c, r.admin, o.ID); !errors.As(err, &cf) || cf.Code != "not_disputed" {
		t.Fatalf("%v", err)
	}
	if err := r.hook(`{"id":"evt_x2","type":"charge.dispute.created","data":{"object":{"id":"du_1","payment_intent":"pi_j","reason":"fraudulent"}}}`); err != nil {
		t.Fatal(err)
	}
	user := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser}, Session: &store.Session{}}
	if err := r.s.ClearDispute(ctx, c, user, o.ID); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatal(err)
	}
	if err := r.s.ClearDispute(ctx, c, r.admin, o.ID); err != nil {
		t.Fatal(err)
	}
	os, _ := r.s.Orders(ctx, r.admin)
	if os[0].Disputed || os[0].Detail != "" || os[0].Status != Active {
		t.Fatalf("%+v", os[0])
	}
}

// B6: marking an invoice paid by hand records how the money came, and only for the whole amount.
func TestMarkPaidRecordsPayment(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	o := r.order("PBIG", "mia")
	var bad *validate.Error
	for _, in := range []MarkPaidInput{{Method: "barter"}, {AmountMinor: 499}, {Reference: strings.Repeat("r", 101)}} {
		if err := r.s.MarkPaid(ctx, c, r.admin, o.ID, in); !errors.As(err, &bad) {
			t.Fatalf("%+v: %v", in, err)
		}
	}
	if err := r.s.MarkPaid(ctx, c, r.admin, o.ID, MarkPaidInput{Method: "cash", Reference: " R-42 ", Note: "at the shop", AmountMinor: 500}); err != nil {
		t.Fatal(err)
	}
	inv, err := r.s.Invoice(ctx, o.ID)
	if err != nil || len(inv.Payments) != 1 {
		t.Fatalf("%+v %v", inv.Payments, err)
	}
	if p := inv.Payments[0]; p.Kind != payIn || p.Method != "cash" || p.Reference != "R-42" || p.Note != "at the shop" || p.AmountMinor != 500 || inv.Method != "cash" {
		t.Fatalf("%+v %s", p, inv.Method)
	}
	var by string
	if err := r.db.R.QueryRowContext(ctx, `SELECT created_by FROM payments WHERE order_id = ?`, o.ID).Scan(&by); err != nil || by != "ADM" {
		t.Fatal(by, err)
	}
}

// B8: a store email that cannot be sent stays queued for the next try, the last try marks it failed, and a sent one is logged.
func TestMailIsRetriedAndLogged(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	down := true
	r.s.UseMail(func(context.Context, string, string, string) error {
		if down {
			return errors.New("smtp down")
		}
		return nil
	})
	for _, id := range []string{"M1", "M2"} {
		if _, err := r.db.W.Exec(`INSERT INTO billing_emails (id, to_addr, subject, body, created_at) VALUES (?, 'a@example.com', 'Invoice', 'x', 'now')`, id); err != nil {
			t.Fatal(err)
		}
	}
	state := func(id string) (st string, n int, e string) {
		_ = r.db.R.QueryRow(`SELECT status, attempts, error FROM billing_emails WHERE id = ?`, id).Scan(&st, &n, &e)
		return
	}
	job := func(id string, attempt int) error {
		_, err := r.s.mailJob(ctx, &jobs.Job{Payload: []byte(`{"id":"` + id + `"}`), Attempts: attempt, MaxAttempts: 8}, quiet{})
		return err
	}
	if err := job("M1", 1); err == nil {
		t.Fatal("a failed send must fail the job, so the queue retries it")
	}
	if st, n, e := state("M1"); st != "queued" || n != 1 || e != "smtp down" {
		t.Fatal(st, n, e)
	}
	if err := job("M2", 8); err == nil {
		t.Fatal("the last try failed quietly")
	}
	if st, _, _ := state("M2"); st != "failed" {
		t.Fatal(st)
	}
	down = false
	if err := job("M1", 2); err != nil {
		t.Fatal(err)
	}
	if st, n, e := state("M1"); st != "sent" || n != 2 || e != "" {
		t.Fatal(st, n, e)
	}
}

// ADR-0207: an order placed while signed in as a customer becomes one more account of that customer's login.
func TestOrderWhileSignedInLinksTheAccount(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx := context.Background()
	now := store.FormatTime(time.Now())
	for _, q := range []string{
		`INSERT INTO accounts (id, username, uid, package_id, primary_domain, email, php_version, status, status_detail, created_at, updated_at) VALUES ('ACC0', 'first', 30000, 'PBIG', 'first.example', '', '', 'active', '', '` + now + `', '` + now + `')`,
		`INSERT INTO accounts (id, username, uid, package_id, primary_domain, email, php_version, status, status_detail, created_at, updated_at) VALUES ('ACC1', 'made', 30001, 'PBIG', 'made.example', '', '', 'active', '', '` + now + `', '` + now + `')`,
		`INSERT INTO logins (id, username, role, password_hash, status, email, account_id, created_at, updated_at) VALUES ('CUST', 'first', 'user', 'x', 'active', '', 'ACC0', '` + now + `', '` + now + `')`,
	} {
		if _, err := r.db.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	res, err := r.s.Place(ctx, auth.Client{}, OrderInput{PackageID: "PFREE", Email: "first@example.com", Username: "second", Domain: "second.example", Password: "a long enough password 1", LinkLogin: "CUST"})
	if err != nil {
		t.Fatal(err)
	}
	r.waitStatus(res.ID, Active)
	var n int
	if err := r.db.R.QueryRow(`SELECT COUNT(*) FROM login_accounts WHERE login_id = 'CUST' AND account_id = 'ACC1'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("not linked: %d %v", n, err)
	}
}
