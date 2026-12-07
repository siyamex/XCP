// Package ips manages the server's extra IP addresses (ADM-IP-01..03,
// ADR-0043): admins register addresses that are on the server's
// interfaces (with the public address behind NAT) and dedicate them to
// accounts, whose websites then answer there and whose website names point
// there in DNS.
package ips

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/domains"
	"github.com/siyamex/XCP/internal/hostinfo"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
	"github.com/siyamex/XCP/internal/zones"
)

// MaxIPs bounds the pool.
const MaxIPs = 256

// Service manages the pool.
type Service struct {
	db      *store.DB
	audit   *audit.Recorder
	zones   *zones.Service
	domains *domains.Service
	// Interfaces returns the addresses of the server's interfaces; Primary
	// the ones it sends from by default (the main addresses, also behind
	// NAT). Tests replace them.
	Interfaces func() []string
	Primary    func() []string
}

// NewService returns the IP service.
func NewService(db *store.DB, rec *audit.Recorder, zs *zones.Service, ds *domains.Service) *Service {
	return &Service{db: db, audit: rec, zones: zs, domains: ds, Interfaces: hostinfo.ServerIPs, Primary: primaryIPs}
}

// primaryIPs are the source addresses of the default routes (no packet is
// sent: a UDP "connection" only picks the route).
func primaryIPs() []string {
	var out []string
	for _, dst := range []string{"192.0.2.1:53", "[2001:db8::1]:53"} {
		c, err := net.Dial("udp", dst)
		if err != nil {
			continue
		}
		if a, ok := c.LocalAddr().(*net.UDPAddr); ok {
			out = append(out, a.IP.String())
		}
		_ = c.Close()
	}
	return out
}

// AccountRef names the account an address is dedicated to.
type AccountRef struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

// IP is an address of the pool.
type IP struct {
	ID       string      `json:"id"`
	Address  string      `json:"address"`
	Public   string      `json:"public"` // "" = the address itself
	Family   int         `json:"family"`
	Note     string      `json:"note"`
	OnServer bool        `json:"on_server"` // on one of the interfaces now
	Account  *AccountRef `json:"account"`   // nil = free
	Reseller *AccountRef `json:"reseller"`  // delegated to (ADM-RSL-04); nil = the admins'
	Main     bool        `json:"main"`      // the shared address of that reseller (RSL-IP-02)
	Created  time.Time   `json:"created_at"`
}

// Main is the shared addresses: the DNS settings'.
type Main struct {
	IPv4     string `json:"ipv4"`
	IPv6     string `json:"ipv6"`
	Accounts int    `json:"accounts"` // accounts with no dedicated address
}

// Overview is the pool and what the server has.
type Overview struct {
	Main  Main `json:"main"`
	Items []IP `json:"items"`
	// Unused are interface addresses that are neither main nor in the pool.
	Unused []string `json:"unused"`
}

func admin(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return apperr.ErrForbidden
	}
	return nil
}

func event(c auth.Client, p *auth.Principal, action, accountID, targetID string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "server_ip", TargetID: targetID, AccountID: accountID, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

func badField(field, code, msg string) error {
	return &validate.Error{Field: field, Code: code, Message: msg}
}

// List returns the pool; a reseller sees the addresses delegated to them
// (RSL-IP-01).
func (s *Service) List(ctx context.Context, p *auth.Principal) (Overview, error) {
	reseller := p != nil && p.Login.Role == store.RoleReseller
	if err := admin(p); err != nil && !reseller {
		return Overview{}, err
	}
	set, err := s.zones.Settings(ctx)
	if err != nil {
		return Overview{}, err
	}
	var pool []store.ServerIP
	if reseller {
		pool, err = store.ResellerServerIPs(ctx, s.db.R, p.Login.ID)
	} else {
		pool, err = store.ListServerIPs(ctx, s.db.R)
	}
	if err != nil {
		return Overview{}, err
	}
	o := Overview{Main: Main{IPv4: set.IPv4, IPv6: set.IPv6}, Items: make([]IP, 0, len(pool)), Unused: []string{}}
	countQ, args := `SELECT COUNT(*) FROM accounts WHERE id NOT IN (SELECT account_id FROM server_ips WHERE account_id IS NOT NULL)`, []any{}
	if reseller {
		countQ, args = countQ+` AND owner_id = ?`, []any{p.Login.ID}
	}
	if err := s.db.R.QueryRowContext(ctx, countQ, args...).Scan(&o.Main.Accounts); err != nil {
		return Overview{}, err
	}
	have := s.Interfaces()
	for _, ip := range pool {
		v := IP{ID: ip.ID, Address: ip.Address, Public: ip.Public, Family: ip.Family, Note: ip.Note, Created: ip.CreatedAt, OnServer: slices.Contains(have, ip.Address), Main: ip.MainFor != ""}
		if ip.AccountID != "" {
			a, err := s.db.AccountByID(ctx, ip.AccountID)
			if err != nil {
				return Overview{}, err
			}
			v.Account = &AccountRef{ID: a.ID, Username: a.Username}
		}
		if ip.Reseller != "" {
			l, err := s.db.LoginByID(ctx, ip.Reseller)
			if err != nil {
				return Overview{}, err
			}
			v.Reseller = &AccountRef{ID: l.ID, Username: l.Username}
		}
		o.Items = append(o.Items, v)
	}
	if reseller {
		return o, nil
	}
	main := s.mainAddresses(set)
	for _, a := range have {
		if !slices.Contains(main, a) && !slices.ContainsFunc(pool, func(ip store.ServerIP) bool { return ip.Address == a }) {
			o.Unused = append(o.Unused, a)
		}
	}
	return o, nil
}

// mainAddresses are the addresses shared sites are served on: those of the
// DNS settings and the default routes' source addresses.
func (s *Service) mainAddresses(set zones.Settings) []string {
	out := s.Primary()
	for _, a := range []string{set.IPv4, set.IPv6} {
		if a != "" {
			out = append(out, a)
		}
	}
	return out
}

// usable parses an address for the pool.
func usable(field, raw string, private bool) (netip.Addr, error) {
	a, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil || a.Zone() != "" {
		return netip.Addr{}, badField(field, validate.CodeFormat, "not an IP address")
	}
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsLinkLocalUnicast() || (a.IsPrivate() && !private) {
		return netip.Addr{}, badField(field, validate.CodeFormat, "not an address websites can be reached on")
	}
	return a, nil
}

// AddInput is a new address.
type AddInput struct {
	Address string `json:"address"`
	Public  string `json:"public"`
	Note    string `json:"note"`
}

// Add registers an address that is on one of the server's interfaces. It
// may not be a main address: a site bound to it would take the shared
// sites' place there.
func (s *Service) Add(ctx context.Context, c auth.Client, p *auth.Principal, in AddInput) (IP, error) {
	if err := admin(p); err != nil {
		return IP{}, err
	}
	a, err := usable("address", in.Address, true)
	if err != nil {
		return IP{}, err
	}
	ip := store.ServerIP{ID: ids.New(), Address: a.String(), Family: 4, Note: strings.TrimSpace(in.Note), CreatedAt: time.Now().UTC()}
	if a.Is6() {
		ip.Family = 6
	}
	if utf8.RuneCountInString(ip.Note) > 200 {
		return IP{}, badField("note", validate.CodeTooLong, "at most 200 characters")
	}
	if strings.TrimSpace(in.Public) != "" {
		pub, err := usable("public", in.Public, false)
		if err != nil {
			return IP{}, err
		}
		if pub.Is4() != a.Is4() {
			return IP{}, badField("public", validate.CodeFormat, "the public address must be of the same kind (IPv4 or IPv6)")
		}
		if pub != a {
			ip.Public = pub.String()
		}
	}
	if !slices.Contains(s.Interfaces(), ip.Address) {
		return IP{}, badField("address", "not_on_server", "the address is not on any of the server's network interfaces; add it to the network configuration first")
	}
	set, err := s.zones.Settings(ctx)
	if err != nil {
		return IP{}, err
	}
	main := s.mainAddresses(set)
	if slices.Contains(main, ip.Address) || slices.Contains(main, ip.Seen()) {
		return IP{}, badField("address", "main_address", "this is a main address of the server, which all shared sites use")
	}
	pool, err := store.ListServerIPs(ctx, s.db.R)
	if err != nil {
		return IP{}, err
	}
	if len(pool) >= MaxIPs {
		return IP{}, apperr.NewConflict("too_many", "the pool is full")
	}
	if slices.ContainsFunc(pool, func(o store.ServerIP) bool { return o.Seen() == ip.Seen() || o.Address == ip.Address }) {
		return IP{}, badField("address", "exists", "the address is in the list already")
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.InsertServerIP(ctx, tx, &ip); errors.Is(err, store.ErrConflict) {
			return badField("address", "exists", "the address is in the list already")
		} else if err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "server.ip_add", "", ip.ID, map[string]any{"address": ip.Address, "public": ip.Public}))
	})
	if err != nil {
		return IP{}, err
	}
	return IP{ID: ip.ID, Address: ip.Address, Public: ip.Public, Family: ip.Family, Note: ip.Note, Created: ip.CreatedAt, OnServer: true}, nil
}

// Remove takes a free address out of the pool.
func (s *Service) Remove(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if err := admin(p); err != nil {
		return err
	}
	ip, err := store.ServerIPByID(ctx, s.db.R, id)
	if err != nil {
		return err
	}
	if ip.AccountID != "" {
		return apperr.NewConflict("in_use", "the address is dedicated to an account; give the account another one or none first")
	}
	if ip.MainFor != "" {
		return apperr.NewConflict("in_use", "the address is a reseller's shared address; the reseller must choose another first")
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteServerIP(ctx, tx, id); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "server.ip_remove", "", id, map[string]any{"address": ip.Address}))
	})
}

// AssignInput is an account's dedicated addresses: pool IDs, "" = shared.
type AssignInput struct {
	IPv4 string `json:"ipv4"`
	IPv6 string `json:"ipv6"`
}

// AssignResult tells what changed.
type AssignResult struct {
	JobID        string `json:"job_id,omitempty"` // the websites' job; "" = nothing changed
	RecordsMoved int    `json:"records_moved"`
}

// Assign gives an account its dedicated addresses (or the shared ones
// back): its websites listen there too, and the address records of its
// website names move from the old address to the new one.
func (s *Service) Assign(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in AssignInput) (AssignResult, error) {
	reseller := p != nil && p.Login.Role == store.RoleReseller
	if err := admin(p); err != nil && !reseller {
		return AssignResult{}, err
	}
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil {
		return AssignResult{}, err
	}
	if reseller && a.OwnerID != p.Login.ID {
		return AssignResult{}, store.ErrNotFound
	}
	if a.Status != store.AccountActive && a.Status != store.AccountSuspended {
		return AssignResult{}, apperr.NewConflict("bad_status", "not possible while the account is "+a.Status)
	}
	set, err := s.zones.Settings(ctx)
	if err != nil {
		return AssignResult{}, err
	}
	var res AssignResult
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		cur, err := store.AccountServerIPs(ctx, tx, a.ID)
		if err != nil {
			return err
		}
		shared, err := store.ResellerMainIPs(ctx, tx, a.OwnerID) // the addresses of its websites when it has no dedicated one
		if err != nil {
			return err
		}
		for _, m := range shared {
			if m.Family == 4 {
				set.IPv4 = m.Seen()
			} else {
				set.IPv6 = m.Seen()
			}
		}
		var moves []zones.AddressMove
		details := map[string]any{"username": a.Username}
		for _, f := range []struct {
			family int
			field  string
			want   string
			main   string
			typ    string
		}{{4, "ipv4", in.IPv4, set.IPv4, "A"}, {6, "ipv6", in.IPv6, set.IPv6, "AAAA"}} {
			var old *store.ServerIP
			for i := range cur {
				if cur[i].Family == f.family {
					old = &cur[i]
				}
			}
			if (old == nil && f.want == "") || (old != nil && old.ID == f.want) {
				continue
			}
			from, to := f.main, f.main
			if old != nil {
				from = old.Seen()
				if err := store.SetServerIPAccount(ctx, tx, old.ID, ""); err != nil {
					return err
				}
			}
			if f.want != "" {
				ip, err := store.ServerIPByID(ctx, tx, f.want)
				if errors.Is(err, store.ErrNotFound) {
					return badField(f.field, validate.CodeFormat, "no such address in the list")
				} else if err != nil {
					return err
				}
				switch {
				case ip.Family != f.family:
					return badField(f.field, validate.CodeFormat, "not an IPv"+map[int]string{4: "4", 6: "6"}[f.family]+" address")
				case ip.AccountID != "" && ip.AccountID != a.ID:
					return badField(f.field, "taken", "the address is dedicated to another account")
				case reseller && ip.Reseller != p.Login.ID:
					return badField(f.field, validate.CodeFormat, "no such address in the list")
				case ip.Reseller != "" && ip.Reseller != a.OwnerID:
					return badField(f.field, "delegated", "the address is delegated to a reseller: only their customers can have it")
				case !slices.Contains(s.Interfaces(), ip.Address):
					return badField(f.field, "not_on_server", "the address is not on the server's network interfaces now")
				}
				if err := store.SetServerIPAccount(ctx, tx, ip.ID, a.ID); err != nil {
					return err
				}
				to = ip.Seen()
				details[f.field] = ip.Address
			} else {
				details[f.field] = "shared"
			}
			moves = append(moves, zones.AddressMove{Type: f.typ, From: from, To: to})
		}
		if len(moves) == 0 {
			return nil
		}
		n, err := s.zones.MoveWebAddresses(ctx, tx, p.Login.ID, a.ID, moves)
		if err != nil {
			return err
		}
		res.RecordsMoved = n
		details["records_moved"] = n
		if res.JobID, err = s.domains.EnqueueSite(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "account.ips", a.ID, a.ID, details))
	})
	return res, err
}

// Delegate gives an address to a reseller for their customers, or takes it
// back (resellerID ""). An address dedicated to an account that is not the
// reseller's must be freed first.
func (s *Service) Delegate(ctx context.Context, c auth.Client, p *auth.Principal, id, resellerID string) (IP, error) {
	if err := admin(p); err != nil {
		return IP{}, err
	}
	ip, err := store.ServerIPByID(ctx, s.db.R, id)
	if err != nil {
		return IP{}, err
	}
	name := ""
	if resellerID != "" {
		l, err := s.db.LoginByID(ctx, resellerID)
		if errors.Is(err, store.ErrNotFound) || err == nil && l.Role != store.RoleReseller {
			return IP{}, badField("reseller_id", validate.CodeFormat, "not a reseller")
		} else if err != nil {
			return IP{}, err
		}
		name = l.Username
	}
	if ip.MainFor != "" && ip.MainFor != resellerID {
		return IP{}, apperr.NewConflict("in_use", "the address is a reseller's shared address; the reseller must choose another first")
	}
	if ip.AccountID != "" {
		a, err := s.db.AccountByID(ctx, ip.AccountID)
		if err != nil {
			return IP{}, err
		}
		if a.OwnerID != resellerID {
			return IP{}, apperr.NewConflict("in_use", "the address is dedicated to "+a.Username+", who is not a customer of that reseller; give the account another address first")
		}
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetServerIPReseller(ctx, tx, id, resellerID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "server.ip_delegate", "", id, map[string]any{"address": ip.Address, "reseller": name}))
	})
	if err != nil {
		return IP{}, err
	}
	o, err := s.List(ctx, p)
	if err != nil {
		return IP{}, err
	}
	for _, v := range o.Items {
		if v.ID == id {
			return v, nil
		}
	}
	return IP{}, store.ErrNotFound
}

// MainInput is a reseller's shared addresses: pool IDs of addresses delegated
// to them, "" = the server's main address.
type MainInput struct {
	ResellerID string `json:"reseller_id"` // admins only; a reseller's own
	IPv4       string `json:"ipv4"`
	IPv6       string `json:"ipv6"`
}

// MainResult tells what changed.
type MainResult struct {
	RecordsMoved int `json:"records_moved"`
}

// SetMain chooses the shared addresses of a reseller (RSL-IP-02, ADR-0080):
// from the addresses delegated to them, or the server's main ones when empty.
// The address records of the websites of all their customers that have no
// dedicated address of that family move to it, as they do for a dedicated one.
func (s *Service) SetMain(ctx context.Context, c auth.Client, p *auth.Principal, in MainInput) (MainResult, error) {
	isAdmin := p != nil && p.Login.Role == store.RoleAdmin
	if !isAdmin && (p == nil || p.Login.Role != store.RoleReseller) {
		return MainResult{}, apperr.ErrForbidden
	}
	rid := in.ResellerID
	if !isAdmin {
		rid = p.Login.ID
	}
	l, err := s.db.LoginByID(ctx, rid)
	if errors.Is(err, store.ErrNotFound) || err == nil && l.Role != store.RoleReseller {
		return MainResult{}, badField("reseller_id", validate.CodeFormat, "not a reseller")
	} else if err != nil {
		return MainResult{}, err
	}
	set, err := s.zones.Settings(ctx)
	if err != nil {
		return MainResult{}, err
	}
	customers, err := s.db.ListAccounts(ctx, store.AccountFilter{OwnerID: rid})
	if err != nil {
		return MainResult{}, err
	}
	var res MainResult
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		cur, err := store.ResellerMainIPs(ctx, tx, rid)
		if err != nil {
			return err
		}
		details := map[string]any{"reseller": l.Username}
		changed := false
		for _, f := range []struct {
			family int
			field  string
			want   string
			main   string
			typ    string
		}{{4, "ipv4", in.IPv4, set.IPv4, "A"}, {6, "ipv6", in.IPv6, set.IPv6, "AAAA"}} {
			var old *store.ServerIP
			for i := range cur {
				if cur[i].Family == f.family {
					old = &cur[i]
				}
			}
			if (old == nil && f.want == "") || (old != nil && old.ID == f.want) {
				continue
			}
			from, to := f.main, f.main
			if old != nil {
				from = old.Seen()
				if err := store.SetServerIPMain(ctx, tx, old.ID, ""); err != nil {
					return err
				}
			}
			if f.want != "" {
				ip, err := store.ServerIPByID(ctx, tx, f.want)
				if errors.Is(err, store.ErrNotFound) {
					return badField(f.field, validate.CodeFormat, "no such address in the list")
				} else if err != nil {
					return err
				}
				switch {
				case ip.Reseller != rid:
					return badField(f.field, validate.CodeFormat, "no such address in the list") // not delegated to them
				case ip.Family != f.family:
					return badField(f.field, validate.CodeFormat, "not an IPv"+map[int]string{4: "4", 6: "6"}[f.family]+" address")
				case ip.AccountID != "":
					return badField(f.field, "taken", "the address is dedicated to an account; a shared address is not")
				case !slices.Contains(s.Interfaces(), ip.Address):
					return badField(f.field, "not_on_server", "the address is not on the server's network interfaces now")
				}
				if err := store.SetServerIPMain(ctx, tx, ip.ID, rid); err != nil {
					return err
				}
				to = ip.Seen()
				details[f.field] = ip.Address
			} else {
				details[f.field] = "server's main"
			}
			changed = true
			if from == to {
				continue
			}
			for _, a := range customers {
				ded, err := store.AccountServerIPs(ctx, tx, a.ID)
				if err != nil {
					return err
				}
				if slices.ContainsFunc(ded, func(ip store.ServerIP) bool { return ip.Family == f.family }) {
					continue // its own address, not the shared one
				}
				n, err := s.zones.MoveWebAddresses(ctx, tx, p.Login.ID, a.ID, []zones.AddressMove{{Type: f.typ, From: from, To: to}})
				if err != nil {
					return err
				}
				res.RecordsMoved += n
			}
		}
		if !changed {
			return nil
		}
		details["records_moved"] = res.RecordsMoved
		return s.audit.RecordTx(ctx, tx, event(c, p, "reseller.main_ip", "", rid, details))
	})
	return res, err
}
