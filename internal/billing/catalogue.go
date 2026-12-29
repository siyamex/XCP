package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/store"
)

// The catalogue and the checkout (ADR-0215).

// Field is a question the store asks with an order of a package.
type Field struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Required bool   `json:"required"`
}

// Bounds of the catalogue.
const (
	MaxFields       = 5
	MaxAnswer       = 500
	MaxOrderAddons  = 5
	MaxTrialDays    = 90
	MaxCategoryName = 60
)

func cleanFields(in []Field) ([]Field, error) {
	if len(in) > MaxFields {
		return nil, bad("fields", "at most 5 questions")
	}
	out := make([]Field, 0, len(in))
	seen := map[string]bool{}
	for i, f := range in {
		f.Label = strings.Join(strings.Fields(f.Label), " ")
		if f.Label == "" || utf8.RuneCountInString(f.Label) > 120 || strings.ContainsAny(f.Label, "<>") {
			return nil, bad("fields", "a question of 1 to 120 characters, without < or >")
		}
		if f.ID = strings.TrimSpace(f.ID); f.ID == "" {
			f.ID = "q" + strconv.Itoa(i+1)
		}
		if seen[f.ID] || len(f.ID) > 20 || strings.ContainsFunc(f.ID, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' }) {
			return nil, bad("fields", "each question needs its own short id of letters and digits")
		}
		seen[f.ID] = true
		out = append(out, f)
	}
	return out, nil
}

// Answer is a question with the buyer's answer, as the order keeps it.
type Answer struct {
	Label  string `json:"label"`
	Answer string `json:"answer"`
}

func cleanAnswers(fields []Field, in map[string]string) ([]Answer, error) {
	out := []Answer{}
	for _, f := range fields {
		a := strings.TrimSpace(strings.ReplaceAll(in[f.ID], "\r\n", "\n"))
		if a == "" {
			if f.Required {
				return nil, bad("answers", "please answer: "+f.Label)
			}
			continue
		}
		if utf8.RuneCountInString(a) > MaxAnswer || strings.ContainsFunc(a, func(r rune) bool { return unicode.IsControl(r) && r != '\n' }) {
			return nil, bad("answers", f.Label+": at most 500 characters")
		}
		out = append(out, Answer{Label: f.Label, Answer: a})
	}
	return out, nil
}

// FraudConf is the store's checks on new orders: what is refused outright, and what waits for a person to approve.
type FraudConf struct {
	ReviewAll       bool     `json:"review_all"`        // every paid new order waits for approval
	MaxPerIPDay     int      `json:"max_per_ip_day"`    // more new orders than this from one address in a day wait; 0: no limit
	ReviewCountries []string `json:"review_countries"`  // buyers in these countries (ISO codes) wait
	Block           []string `json:"block"`             // emails, @domains or IP addresses whose orders are refused
	ReviewFreeMail  bool     `json:"review_disposable"` // throwaway mail domains wait
}

func cleanFraud(f FraudConf) (*FraudConf, error) {
	if f.MaxPerIPDay < 0 || f.MaxPerIPDay > 1000 {
		return nil, bad("fraud", "max_per_ip_day is 0 to 1000")
	}
	if len(f.Block) > 500 || len(f.ReviewCountries) > 250 {
		return nil, bad("fraud", "too many entries")
	}
	cs := []string{}
	for _, c := range f.ReviewCountries {
		c = strings.ToUpper(strings.TrimSpace(c))
		if len(c) != 2 || strings.ContainsFunc(c, func(r rune) bool { return r < 'A' || r > 'Z' }) {
			return nil, bad("fraud", "a country is a two-letter code such as US")
		}
		cs = append(cs, c)
	}
	bl := []string{}
	for _, b := range f.Block {
		b = strings.ToLower(strings.TrimSpace(b))
		if b == "" {
			continue
		}
		if len(b) > 254 || strings.ContainsAny(b, " ,;<>") {
			return nil, bad("fraud", "blocked: an email, @domain or IP address per line")
		}
		bl = append(bl, b)
	}
	f.ReviewCountries, f.Block = cs, bl
	return &f, nil
}

// disposable are a few throwaway mail domains; a store that cares more lists its own in Block.
var disposable = []string{"mailinator.com", "guerrillamail.com", "10minutemail.com", "temp-mail.org", "yopmail.com", "trashmail.com", "sharklasers.com", "getnada.com", "dispostable.com", "maildrop.cc"}

// screen checks a new order: refused (blocked) or the reasons it must wait for a person.
func (s *Service) screen(ctx context.Context, email, ip, country string, plan Plan) ([]string, error) {
	st, err := s.stored(ctx)
	if err != nil {
		return nil, err
	}
	var why []string
	if plan.Approval {
		why = append(why, "the package needs approval")
	}
	f := st.Fraud
	if f == nil {
		return why, nil
	}
	email = strings.ToLower(email)
	domain := email[strings.LastIndex(email, "@")+1:]
	for _, b := range f.Block {
		if b == email || b == "@"+domain || (ip != "" && b == ip) {
			return nil, apperr.NewConflict("order_refused", "this order cannot be taken; please contact us")
		}
		if _, n, err := net.ParseCIDR(b); err == nil && ip != "" && n.Contains(net.ParseIP(ip)) {
			return nil, apperr.NewConflict("order_refused", "this order cannot be taken; please contact us")
		}
	}
	if f.ReviewAll {
		why = append(why, "every order is reviewed")
	}
	if f.ReviewFreeMail && slices.Contains(disposable, domain) {
		why = append(why, "a throwaway email address")
	}
	if country != "" && slices.Contains(f.ReviewCountries, strings.ToUpper(country)) {
		why = append(why, "the buyer is in "+strings.ToUpper(country))
	}
	if f.MaxPerIPDay > 0 && ip != "" {
		var n int
		if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders WHERE ip = ? AND kind = 'new' AND created_at > ?`, ip, store.FormatTime(s.now().Add(-24*time.Hour))).Scan(&n); err != nil {
			return nil, err
		}
		if n >= f.MaxPerIPDay {
			why = append(why, strconv.Itoa(n)+" orders from "+ip+" today")
		}
	}
	return why, nil
}

// checkLimits refuses an order of a sold-out package, or a second one of a package sold once per customer (a trial is once too).
func (s *Service) checkLimits(ctx context.Context, plan Plan, email string) error {
	if plan.Stock == 0 {
		return apperr.NewConflict("sold_out", "this package is sold out")
	}
	if !plan.OncePerCustomer && plan.TrialDays == 0 {
		return nil
	}
	var n int
	if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders WHERE kind = 'new' AND package_id = ? AND lower(email) = lower(?) AND status != ?`,
		plan.PackageID, email, Cancelled).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return apperr.NewConflict("once_per_customer", "you already ordered this package")
	}
	return nil
}

// orderAddons checks the add-ons chosen at order and returns them with the invoice lines they add.
func (s *Service) orderAddons(ctx context.Context, ids []string, currency string) ([]Addon, error) {
	if len(ids) > MaxOrderAddons {
		return nil, bad("addons", "at most 5 add-ons")
	}
	if len(ids) > 0 && sellerOf(ctx) != "" {
		return nil, bad("addons", "add-ons are sold in the admins' store only")
	}
	out := []Addon{}
	for _, id := range ids {
		if slices.ContainsFunc(out, func(a Addon) bool { return a.ID == id }) {
			continue
		}
		as, err := s.addons(ctx, true, id)
		if err != nil {
			return nil, err
		}
		if len(as) == 0 || as[0].Currency != currency {
			return nil, bad("addons", "an add-on is not for sale with this package")
		}
		out = append(out, as[0])
	}
	return out, nil
}

// StoreAddons are the add-ons a visitor can choose with a package: the admins' store only.
func (s *Service) StoreAddons(ctx context.Context) ([]Addon, error) {
	if sellerOf(ctx) != "" {
		return []Addon{}, nil
	}
	return s.addons(ctx, true, "")
}

// orderExtras adds the account's add-ons chosen at order, paid for their first period with it.
func (s *Service) orderExtras(ctx context.Context, tx *sql.Tx, orderID, accountID, raw string) error {
	if raw == "" {
		return nil
	}
	var chosen []string
	if err := json.Unmarshal([]byte(raw), &chosen); err != nil {
		return err
	}
	for _, id := range chosen {
		var name, lim, cur, cycle string
		var price int64
		if err := tx.QueryRowContext(ctx, `SELECT name, limits, currency, cycle, price_minor FROM store_addons WHERE id = ?`, id).Scan(&name, &lim, &cur, &cycle, &price); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO account_addons (id, account_id, addon_id, name, limits, amount_minor, currency, cycle, paid_until, state, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?)`, orderID+"-"+id, accountID, id, name, lim, price, cur, cycle, store.FormatTime(addCycle(s.now(), cycle)), store.FormatTime(s.now())); err != nil {
			return err
		}
		if err := s.startFulfil(ctx, tx, orderID+"-"+id, "create"); err != nil {
			return err
		}
	}
	return nil
}

// pricing is what an order of a package costs: its lines, the trial, the add-ons and the charge.
type pricing struct {
	Lines  []Line
	Trial  int
	Addons []Addon
	Charge Charge
}

// pricing works out a new order's lines and charge: a trial is free and has no add-ons; otherwise the setup fee and the add-ons
// are lines of their own, and a coupon takes off the package's price only.
func (s *Service) pricing(ctx context.Context, plan Plan, price int64, cycle, domain, coupon string, addonIDs []string, buyer Profile) (pricing, error) {
	var out pricing
	if plan.TrialDays > 0 && cycle != "once" {
		out.Trial = plan.TrialDays
	}
	if out.Trial > 0 && len(addonIDs) > 0 {
		return out, bad("addons", "a free trial comes without add-ons")
	}
	var err error
	if out.Addons, err = s.orderAddons(ctx, addonIDs, plan.Currency); err != nil {
		return out, err
	}
	desc := describe("new", plan.Name, domain, cycle)
	list := price
	out.Lines = []Line{{Description: desc, AmountMinor: price}}
	var discount int64
	if out.Trial > 0 {
		out.Lines[0] = Line{Description: desc + ", " + strconv.Itoa(out.Trial) + "-day free trial", AmountMinor: 0}
		list = 0
	} else {
		if plan.SetupMinor > 0 {
			out.Lines = append(out.Lines, Line{Description: "Setup fee", AmountMinor: plan.SetupMinor})
			list += plan.SetupMinor
		}
		for _, a := range out.Addons {
			out.Lines = append(out.Lines, Line{Description: describe("new", a.Name, "", a.Cycle), AmountMinor: a.PriceMinor})
			list += a.PriceMinor
		}
		if discount, err = s.discountFor(ctx, coupon, plan.PackageID, cycle, plan.Currency, price, true); err != nil {
			return out, err
		}
	}
	out.Charge, err = s.chargeFor(ctx, list, discount, buyer)
	return out, err
}
