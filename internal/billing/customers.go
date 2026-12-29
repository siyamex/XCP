package billing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
)

// Customer records (ADR-0231).
const (
	maxCustomerGroups = 50
	maxCustomerFields = 10
	maxAddresses      = 5
	maxFieldValue     = 500
)

var fieldIDRe = regexp.MustCompile(`^[a-z0-9_]{1,30}$`)

// CustomerGroup is a set of customers with a discount off their renewals and add-ons.
type CustomerGroup struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	DiscountBP int    `json:"discount_bp"` // hundredths of a percent: 1000 is 10%
	Members    int    `json:"members"`
}

// CustomField is a field of the store's own kept about each customer.
type CustomField struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// Address is a saved address of a customer.
type Address struct {
	Label    string `json:"label"`
	Name     string `json:"name"`
	Company  string `json:"company"`
	Address  string `json:"address"`
	City     string `json:"city"`
	Region   string `json:"region"`
	Postcode string `json:"postcode"`
	Country  string `json:"country"`
}

// CustomerMeta is what the store keeps about a customer beyond the billing details.
type CustomerMeta struct {
	GroupID   string            `json:"group_id"`
	Fields    map[string]string `json:"fields"`
	Addresses []Address         `json:"addresses"`
}

// CustomerMetaInput changes it; a nil part is kept.
type CustomerMetaInput struct {
	GroupID   *string            `json:"group_id"`
	Fields    *map[string]string `json:"fields"`
	Addresses *[]Address         `json:"addresses"`
}

func plainText(s string, n int) bool {
	return len(s) <= n && !strings.ContainsAny(s, "<>") && !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' })
}

func cleanCustomFields(in []CustomField) ([]CustomField, error) {
	if len(in) > maxCustomerFields {
		return nil, bad("customer_fields", "at most 10 fields")
	}
	out := []CustomField{}
	for _, f := range in {
		f.ID, f.Label = strings.TrimSpace(f.ID), strings.TrimSpace(f.Label)
		if !fieldIDRe.MatchString(f.ID) || slices.ContainsFunc(out, func(o CustomField) bool { return o.ID == f.ID }) {
			return nil, bad("customer_fields", "each field has its own id of lowercase letters, digits and _")
		}
		if f.Label == "" || !plainText(f.Label, 60) {
			return nil, bad("customer_fields", "a label of up to 60 characters")
		}
		out = append(out, f)
	}
	return out, nil
}

func cleanAddresses(in []Address) ([]Address, error) {
	if len(in) > maxAddresses {
		return nil, bad("addresses", "at most 5 addresses")
	}
	out := []Address{}
	for _, a := range in {
		t := strings.TrimSpace
		a = Address{Label: t(a.Label), Name: t(a.Name), Company: t(a.Company), Address: t(a.Address), City: t(a.City), Region: t(a.Region), Postcode: t(a.Postcode), Country: strings.ToUpper(t(a.Country))}
		if a.Label == "" || a.Address == "" {
			return nil, bad("addresses", "each address has a label and a street address")
		}
		for _, v := range []string{a.Label, a.Name, a.Company, a.City, a.Region, a.Postcode} {
			if !plainText(v, 120) {
				return nil, bad("addresses", "a field is too long or has < or >")
			}
		}
		if !plainText(a.Address, 300) || (a.Country != "" && (len(a.Country) != 2 || strings.Trim(a.Country, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "")) {
			return nil, bad("addresses", "the address is up to 300 characters and the country two letters")
		}
		out = append(out, a)
	}
	return out, nil
}

// CustomerGroups lists the store's groups.
func (s *Service) CustomerGroups(ctx context.Context, p *auth.Principal) ([]CustomerGroup, error) {
	ctx, err := scope(ctx, p)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT g.id, g.name, g.discount_bp, (SELECT COUNT(*) FROM customer_meta m WHERE m.group_id = g.id)
		FROM customer_groups g WHERE g.seller_id = ? ORDER BY g.name`, sellerOf(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CustomerGroup{}
	for rows.Next() {
		var g CustomerGroup
		if err := rows.Scan(&g.ID, &g.Name, &g.DiscountBP, &g.Members); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// SaveCustomerGroup adds a group (no id) or changes one.
func (s *Service) SaveCustomerGroup(ctx context.Context, c auth.Client, p *auth.Principal, in CustomerGroup) (CustomerGroup, error) {
	ctx, err := scope(ctx, p)
	if err != nil {
		return CustomerGroup{}, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || !plainText(in.Name, 60) {
		return CustomerGroup{}, bad("name", "a name of up to 60 characters")
	}
	if in.DiscountBP < 0 || in.DiscountBP > 10000 {
		return CustomerGroup{}, bad("discount_bp", "0 to 100%")
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if in.ID == "" {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM customer_groups WHERE seller_id = ?`, sellerOf(ctx)).Scan(&n); err != nil {
				return err
			}
			if n >= maxCustomerGroups {
				return apperr.NewConflict("limit_reached", "at most 50 groups")
			}
			in.ID = ids.New()
			if _, err := tx.ExecContext(ctx, `INSERT INTO customer_groups (id, seller_id, name, discount_bp, created_at) VALUES (?, ?, ?, ?, ?)`,
				in.ID, sellerOf(ctx), in.Name, in.DiscountBP, store.FormatTime(s.now())); err != nil {
				return err
			}
		} else if err := execOne(ctx, tx, `UPDATE customer_groups SET name = ?, discount_bp = ? WHERE id = ? AND seller_id = ?`, in.Name, in.DiscountBP, in.ID, sellerOf(ctx)); err != nil {
			return err
		}
		e := event(c, p, "store.customer_group", in.ID, map[string]any{"name": in.Name, "discount_bp": in.DiscountBP})
		e.TargetType = "customer_group"
		return s.audit.RecordTx(ctx, tx, e)
	})
	return in, err
}

// DeleteCustomerGroup removes a group; its customers are in none after.
func (s *Service) DeleteCustomerGroup(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	ctx, err := scope(ctx, p)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := execOne(ctx, tx, `DELETE FROM customer_groups WHERE id = ? AND seller_id = ?`, id, sellerOf(ctx)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE customer_meta SET group_id = '' WHERE group_id = ?`, id); err != nil {
			return err
		}
		e := event(c, p, "store.customer_group_delete", id, nil)
		e.TargetType = "customer_group"
		return s.audit.RecordTx(ctx, tx, e)
	})
}

// execOne runs a statement that must change one row; none is ErrNotFound.
func execOne(ctx context.Context, tx *sql.Tx, q string, args ...any) error {
	r, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (s *Service) customerMeta(ctx context.Context, accountID string) (CustomerMeta, error) {
	m := CustomerMeta{Fields: map[string]string{}, Addresses: []Address{}}
	var fields, addrs string
	err := s.db.R.QueryRowContext(ctx, `SELECT group_id, fields, addresses FROM customer_meta WHERE account_id = ?`, accountID).Scan(&m.GroupID, &fields, &addrs)
	if errors.Is(err, sql.ErrNoRows) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	_ = json.Unmarshal([]byte(fields), &m.Fields)
	_ = json.Unmarshal([]byte(addrs), &m.Addresses)
	return m, nil
}

// groupDiscount is what the customer's group takes off price after discount: the group's percent of the rest, rounded half up.
func (s *Service) groupDiscount(ctx context.Context, accountID string, price, discount int64) int64 {
	var bp int64
	_ = s.db.R.QueryRowContext(ctx, `SELECT g.discount_bp FROM customer_meta m JOIN customer_groups g ON g.id = m.group_id WHERE m.account_id = ?`, accountID).Scan(&bp)
	if bp <= 0 || price <= discount {
		return 0
	}
	return ((price-discount)*bp + 5000) / 10000
}

// ownsCustomer checks that an account is a customer of the store in ctx (admins: any account).
func (s *Service) ownsCustomer(ctx context.Context, accountID string) error {
	if sellerOf(ctx) == "" {
		return nil
	}
	var n int
	if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM subscriptions WHERE account_id = ? AND seller_id = ?`, accountID, sellerOf(ctx)).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return store.ErrNotFound
	}
	return nil
}

// CustomerMetaOf is a customer's group, fields and addresses, for staff.
func (s *Service) CustomerMetaOf(ctx context.Context, p *auth.Principal, accountID string) (CustomerMeta, error) {
	ctx, err := scope(ctx, p)
	if err != nil {
		return CustomerMeta{}, err
	}
	if err := s.ownsCustomer(ctx, accountID); err != nil {
		return CustomerMeta{}, err
	}
	return s.customerMeta(ctx, accountID)
}

// SetCustomerMeta changes them, for staff.
func (s *Service) SetCustomerMeta(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in CustomerMetaInput) (CustomerMeta, error) {
	ctx, err := scope(ctx, p)
	if err != nil {
		return CustomerMeta{}, err
	}
	if err := s.ownsCustomer(ctx, accountID); err != nil {
		return CustomerMeta{}, err
	}
	m, err := s.customerMeta(ctx, accountID)
	if err != nil {
		return m, err
	}
	if in.GroupID != nil {
		if g := *in.GroupID; g != "" {
			var n int
			if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM customer_groups WHERE id = ? AND seller_id = ?`, g, sellerOf(ctx)).Scan(&n); err != nil {
				return m, err
			}
			if n == 0 {
				return m, bad("group_id", "no such group")
			}
		}
		m.GroupID = *in.GroupID
	}
	if in.Fields != nil {
		st, err := s.stored(ctx)
		if err != nil {
			return m, err
		}
		m.Fields = map[string]string{}
		for k, v := range *in.Fields {
			v = strings.TrimSpace(v)
			if !slices.ContainsFunc(st.CustomerFields, func(f CustomField) bool { return f.ID == k }) {
				return m, bad("fields", "no field "+k+" in the store's settings")
			}
			if !plainText(v, maxFieldValue) {
				return m, bad("fields", "a value of up to 500 characters without < or >")
			}
			if v != "" {
				m.Fields[k] = v
			}
		}
	}
	if in.Addresses != nil {
		if m.Addresses, err = cleanAddresses(*in.Addresses); err != nil {
			return m, err
		}
	}
	return m, s.putMeta(ctx, c, p, accountID, m)
}

func (s *Service) putMeta(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, m CustomerMeta) error {
	fields, _ := json.Marshal(m.Fields)
	addrs, _ := json.Marshal(m.Addresses)
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO customer_meta (account_id, group_id, fields, addresses, updated_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(account_id) DO UPDATE SET group_id = excluded.group_id, fields = excluded.fields, addresses = excluded.addresses, updated_at = excluded.updated_at`,
			accountID, m.GroupID, string(fields), string(addrs), store.FormatTime(s.now())); err != nil {
			return err
		}
		e := event(c, p, "store.customer", accountID, map[string]any{"group_id": m.GroupID, "fields": len(m.Fields), "addresses": len(m.Addresses)})
		e.TargetType = "account"
		return s.audit.RecordTx(ctx, tx, e)
	})
}

// MyAddresses are the signed-in customer's saved addresses.
func (s *Service) MyAddresses(ctx context.Context, p *auth.Principal) ([]Address, error) {
	if err := customerOnly(p); err != nil {
		return nil, err
	}
	m, err := s.customerMeta(ctx, p.Login.AccountID)
	return m.Addresses, err
}

// SetMyAddresses replaces them.
func (s *Service) SetMyAddresses(ctx context.Context, c auth.Client, p *auth.Principal, in []Address) ([]Address, error) {
	if err := customerOnly(p); err != nil {
		return nil, err
	}
	addrs, err := cleanAddresses(in)
	if err != nil {
		return nil, err
	}
	m, err := s.customerMeta(ctx, p.Login.AccountID)
	if err != nil {
		return nil, err
	}
	m.Addresses = addrs
	return addrs, s.putMeta(ctx, c, p, p.Login.AccountID, m)
}

// SetSubscriptionPrice gives one customer their own renewal price; it holds until the package or the cycle changes.
func (s *Service) SetSubscriptionPrice(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, amount int64) error {
	ctx, err := scope(ctx, p)
	if err != nil {
		return err
	}
	if amount < 0 || amount > 100_000_000 {
		return bad("amount_minor", "a price between 0 and 1000000.00")
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := execOne(ctx, tx, `UPDATE subscriptions SET amount_minor = ? WHERE account_id = ? AND seller_id = ?`, amount, accountID, sellerOf(ctx)); err != nil {
			return err
		}
		e := event(c, p, "store.own_price", accountID, map[string]any{"amount_minor": amount})
		e.TargetType = "subscription"
		return s.audit.RecordTx(ctx, tx, e)
	})
}

// Duplicate is a set of customers that share an email, phone, tax ID, or name and postcode.
type Duplicate struct {
	Reason   string         `json:"reason"` // email, phone, tax_id, name
	Value    string         `json:"value"`
	Accounts []DuplicateRow `json:"accounts"`
}

// DuplicateRow is one of them.
type DuplicateRow struct {
	AccountID string `json:"account_id"`
	Username  string `json:"username"`
	Email     string `json:"email"`
}

// Duplicates finds customers who may be the same person (up to 200 sets).
func (s *Service) Duplicates(ctx context.Context, p *auth.Principal) ([]Duplicate, error) {
	ctx, err := scope(ctx, p)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT su.account_id, su.username, su.email, COALESCE(bp.details, '') FROM subscriptions su
		LEFT JOIN billing_profiles bp ON bp.account_id = su.account_id WHERE su.seller_id = ? ORDER BY su.username`, sellerOf(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sets := map[[2]string][]DuplicateRow{}
	var order [][2]string
	add := func(reason, value string, r DuplicateRow) {
		if value == "" {
			return
		}
		k := [2]string{reason, value}
		if _, ok := sets[k]; !ok {
			order = append(order, k)
		}
		sets[k] = append(sets[k], r)
	}
	for rows.Next() {
		var r DuplicateRow
		var raw string
		if err := rows.Scan(&r.AccountID, &r.Username, &r.Email, &raw); err != nil {
			return nil, err
		}
		var pr Profile
		if raw != "" {
			_ = json.Unmarshal([]byte(raw), &pr)
		}
		add("email", strings.ToLower(strings.TrimSpace(r.Email)), r)
		if d := strings.Map(func(c rune) rune {
			if c >= '0' && c <= '9' {
				return c
			}
			return -1
		}, pr.Phone); len(d) >= 7 {
			add("phone", d, r)
		}
		add("tax_id", pr.TaxID, r)
		if n, pc := strings.ToLower(strings.Join(strings.Fields(pr.Name), " ")), strings.ToUpper(strings.ReplaceAll(pr.Postcode, " ", "")); n != "" && pc != "" {
			add("name", n+", "+pc, r)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []Duplicate{}
	for _, k := range order {
		if len(sets[k]) > 1 && len(out) < 200 {
			out = append(out, Duplicate{Reason: k[0], Value: k[1], Accounts: sets[k]})
		}
	}
	return out, nil
}

func firstPlan(pl []Plan) Plan {
	if len(pl) == 0 {
		return Plan{}
	}
	return pl[0]
}
