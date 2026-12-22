// Package lists gives accounts mailing lists on their own domains (USR-MAIL-14, ADM-MAIL-13, ADR-0117). Mailman 3 runs the lists; the
// panel makes and removes them, sets who may subscribe and post, and manages the members, through Mailman's REST API. Which account a
// list belongs to is the panel's record: a list lives at <name>@<domain> on a domain of the account.
package lists

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Feature switches mailing lists on in a feature list.
const Feature = "mailing_lists"

// Bounds.
const (
	MaxLists      = 20
	MaxMembers    = 500 // members shown; a list may hold more
	maxDesc       = 200
	maxDisplay    = 80
	postingMember = "members"
)

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,39}$`)

// reserved are the endings Mailman gives a list's own addresses; a list named like another list's address would clash.
var reserved = []string{"-admin", "-bounces", "-confirm", "-join", "-leave", "-owner", "-request", "-subscribe", "-unsubscribe"}

// Subscription policies (who may join) and posting policies (who may write) offered to customers.
var (
	policies = []string{"open", "confirm", "moderate", "confirm_then_moderate"}
)

// Service manages the lists.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	plans *plans.Service
	agent agentrpc.Client
	mm    *Mailman
	pub   *auth.Limiter // public archive reads per client address (ADR-0158)

	// NodeMailman makes the client of a node's Mailman; nil: through the node's agent (tests set it).
	NodeMailman func(nodeID, username string) *Mailman
	Now         func() time.Time
}

// NewService returns the service.
func NewService(db *store.DB, rec *audit.Recorder, pl *plans.Service, ag agentrpc.Client, mm *Mailman) *Service {
	return &Service{db: db, audit: rec, plans: pl, agent: ag, mm: mm, Now: time.Now, pub: auth.NewLimiter(120, 10*time.Minute, 10*time.Minute)}
}

// List is a list as the account sees it.
type List struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Domain       string    `json:"domain"`
	Address      string    `json:"address"`
	Description  string    `json:"description"`
	Subscription string    `json:"subscription"`
	Posting      string    `json:"posting"`
	Archive      string    `json:"archive"` // never, private or public (ADR-0158)
	Members      int       `json:"members"`
	Owners       []string  `json:"owners"`
	CreatedAt    time.Time `json:"created_at"`
}

// Overview is what the card shows.
type Overview struct {
	Available bool     `json:"available"`
	Reason    string   `json:"reason,omitempty"`
	Domains   []string `json:"domains"`
	Lists     []List   `json:"lists"`
	Max       int      `json:"max"`
}

// Input makes a list.
type Input struct {
	Name        string `json:"name"`
	Domain      string `json:"domain"`
	Owner       string `json:"owner"`
	Description string `json:"description"`
}

// Patch changes a list's settings; nil leaves one as it is.
type Patch struct {
	Description  *string `json:"description"`
	Subscription *string `json:"subscription"`
	Posting      *string `json:"posting"`
	Archive      *string `json:"archive"`
}

// MemberIn adds a subscriber.
type MemberIn struct {
	Email string `json:"email"`
	Name  string `json:"name"`
}

// Members is a list's subscribers.
type Members struct {
	Items []Member `json:"items"`
	Total int      `json:"total"`
}

func event(c auth.Client, p *auth.Principal, action, accountID, target string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "mailing_list", TargetID: target, AccountID: accountID, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

func bad(field, msg string) error {
	return &validate.Error{Field: field, Code: validate.CodeFormat, Message: msg}
}

// access loads an account the caller may manage: an admin the admin-owned accounts, a customer its own when its feature list has the feature.
func (s *Service) access(ctx context.Context, p *auth.Principal, accountID string) (*store.Account, error) {
	if p == nil {
		return nil, apperr.ErrForbidden
	}
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	switch p.Login.Role {
	case store.RoleAdmin:
		if a.OwnerID != "" {
			return nil, store.ErrNotFound
		}
	case store.RoleUser:
		if p.Login.AccountID != a.ID {
			return nil, store.ErrNotFound
		}
		_, feats, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(feats, Feature) {
			return nil, apperr.ErrForbidden
		}
	default:
		return nil, apperr.ErrForbidden
	}
	return a, nil
}

func (s *Service) own(ctx context.Context, a *store.Account, id string) (*store.MailingList, error) {
	l, err := s.db.MailingListByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if l.AccountID != a.ID {
		return nil, store.ErrNotFound
	}
	return l, nil
}

// mailDomains are the account's domains a list may be on: real names, not aliases or wildcards.
func (s *Service) mailDomains(ctx context.Context, accountID string) ([]store.Domain, error) {
	all, err := s.db.ListDomains(ctx, accountID)
	if err != nil {
		return nil, err
	}
	out := []store.Domain{}
	for _, d := range all {
		if d.Kind != store.DomainAlias && !strings.HasPrefix(d.Name, "*") {
			out = append(out, d)
		}
	}
	return out, nil
}

func fqdn(l *store.MailingList) string { return l.Name + "@" + l.Domain }

func subscriptionOf(c *Config) string { return c.SubscriptionPolicy }

// postingOf maps Mailman's actions to the three postings: members only, anyone, or every post held for the owners.
func postingOf(c *Config) string {
	switch {
	case c.MemberAction == "hold":
		return "moderated"
	case c.NonmemberAction == "accept":
		return "anyone"
	default:
		return postingMember
	}
}

func (s *Service) view(ctx context.Context, l store.MailingList) (List, error) {
	ctx, mm := s.on(ctx, l.AccountID)
	v := List{ID: l.ID, Name: l.Name, Domain: l.Domain, Address: fqdn(&l), Archive: l.Archive, CreatedAt: l.CreatedAt, Owners: []string{}}
	c, err := mm.GetConfig(ctx, fqdn(&l))
	if err != nil {
		return v, err
	}
	v.Description, v.Subscription, v.Posting, v.Members = c.Description, subscriptionOf(c), postingOf(c), c.MemberCount
	s.syncArchive(ctx, mm, &l, c)
	if owners, _, err := mm.Roster(ctx, fqdn(&l), "owner", 20); err == nil {
		for _, o := range owners {
			v.Owners = append(v.Owners, o.Email)
		}
	}
	return v, nil
}

// Overview returns the account's lists and whether Mailman is there.
func (s *Service) Overview(ctx context.Context, p *auth.Principal, accountID string) (*Overview, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	o := &Overview{Domains: []string{}, Lists: []List{}, Max: MaxLists}
	ds, err := s.mailDomains(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	for _, d := range ds {
		o.Domains = append(o.Domains, d.Name)
	}
	if _, mm := s.on(ctx, a.ID); mm.Ping(ctx) != nil {
		o.Reason = "Mailman is not installed or not running on this server"
		return o, nil //nolint:nilerr // not being there is an answer, shown to the customer
	}
	o.Available = true
	ls, err := s.db.AccountMailingLists(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	for _, l := range ls {
		v, err := s.view(ctx, l)
		if err != nil && !notFound(err) {
			return nil, err
		}
		o.Lists = append(o.Lists, v)
	}
	return o, nil
}

func (s *Service) mailmanErr(err error) error {
	if errors.Is(err, ErrUnavailable) {
		return apperr.NewConflict("lists_unavailable", "mailing lists are not available on this server")
	}
	var a *apiError
	if errors.As(err, &a) && a.Status >= 400 && a.Status < 500 && a.Status != http.StatusNotFound {
		return apperr.NewConflict("mailman_refused", a.Text)
	}
	return err
}

// reloadMTA makes Postfix read Mailman's new address list at once (its processes would take it up within a couple of minutes anyway).
func (s *Service) reloadMTA(ctx context.Context) {
	_, _ = s.agent.ServiceAction(context.WithoutCancel(ctx), &agentv1.ServiceActionRequest{Service: "mta", Action: agentv1.ServiceActionKind_SERVICE_ACTION_KIND_RELOAD})
}

// Create makes a list on one of the account's domains.
func (s *Service) Create(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in Input) (*List, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	if a.Status != store.AccountActive {
		return nil, apperr.NewConflict("bad_status", "a list is made for an active account")
	}
	name := strings.ToLower(strings.TrimSpace(in.Name))
	if !nameRe.MatchString(name) || strings.HasSuffix(name, ".") {
		return nil, bad("name", "letters, digits, dots, dashes and underscores, up to 40 characters")
	}
	for _, r := range reserved {
		if strings.HasSuffix(name, r) {
			return nil, bad("name", "a list's name does not end in "+r+": Mailman uses that for the list's own addresses")
		}
	}
	if name == "postmaster" || name == "abuse" || name == "mailman" {
		return nil, bad("name", "that name is kept for the server")
	}
	owner, err := validate.Email(strings.TrimSpace(in.Owner))
	if err != nil {
		return nil, bad("owner", "the address of the list's owner")
	}
	if utf8Len(in.Description) > maxDesc || strings.ContainsAny(in.Description, "\r\n") {
		return nil, bad("description", "one line of up to 200 characters")
	}
	ds, err := s.mailDomains(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	domain := strings.ToLower(strings.TrimSpace(in.Domain))
	var dom *store.Domain
	for i := range ds {
		if ds[i].Name == domain {
			dom = &ds[i]
		}
	}
	if dom == nil {
		return nil, bad("domain", "one of the account's domains")
	}
	if _, err := s.db.MailboxAt(ctx, dom.ID, name); err == nil {
		return nil, apperr.NewConflict("address_taken", "a mailbox has this address")
	}
	if _, err := s.db.ForwarderAt(ctx, dom.ID, name); err == nil {
		return nil, apperr.NewConflict("address_taken", "a forwarder has this address")
	}
	n, err := store.CountAccountMailingLists(ctx, s.db.R, a.ID)
	if err != nil {
		return nil, err
	}
	if n >= MaxLists {
		return nil, apperr.NewConflict("limit_reached", "an account may have 20 mailing lists")
	}
	l := &store.MailingList{ID: ids.New(), AccountID: a.ID, Domain: domain, Name: name}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.InsertMailingList(ctx, tx, l); err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return apperr.NewConflict("name_taken", "a list with this address exists")
			}
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "list.create", a.ID, l.ID, map[string]any{"address": fqdn(l), "owner": owner}))
	})
	if err != nil {
		return nil, err
	}
	mctx, mm := s.on(ctx, a.ID)              // the Mailman of the account's server (ADR-0164)
	fail := func(err error) (*List, error) { // the record goes when Mailman could not make the list
		_ = s.db.Tx(ctx, func(tx *sql.Tx) error { return store.DeleteMailingList(ctx, tx, l.ID) })
		_ = mm.DeleteList(mctx, fqdn(l))
		return nil, s.mailmanErr(err)
	}
	if err := mm.EnsureDomain(mctx, domain); err != nil {
		return fail(err)
	}
	if err := mm.CreateList(mctx, fqdn(l), owner); err != nil {
		return fail(err)
	}
	form := url.Values{"archive_policy": {ArchiveNever}} // Mailman's default would archive in public (ADR-0158)
	if in.Description != "" {
		form.Set("description", in.Description)
	}
	if err := mm.PatchConfig(mctx, fqdn(l), form); err != nil {
		return fail(err)
	}
	s.reloadMTA(mctx)
	v, err := s.view(ctx, *l)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func utf8Len(s string) int { return len([]rune(s)) }

// Update changes a list's description, who may subscribe and who may post.
func (s *Service) Update(ctx context.Context, c auth.Client, p *auth.Principal, accountID, id string, in Patch) (*List, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	l, err := s.own(ctx, a, id)
	if err != nil {
		return nil, err
	}
	form := url.Values{}
	details := map[string]any{"address": fqdn(l)}
	if in.Description != nil {
		if utf8Len(*in.Description) > maxDesc || strings.ContainsAny(*in.Description, "\r\n") {
			return nil, bad("description", "one line of up to 200 characters")
		}
		form.Set("description", *in.Description)
		details["description"] = true
	}
	if in.Subscription != nil {
		if !slices.Contains(policies, *in.Subscription) {
			return nil, bad("subscription", "open, confirm, moderate or confirm_then_moderate")
		}
		form.Set("subscription_policy", *in.Subscription)
		details["subscription"] = *in.Subscription
	}
	if in.Posting != nil {
		switch *in.Posting {
		case "members":
			form.Set("default_nonmember_action", "reject")
			form.Set("default_member_action", "defer")
		case "anyone":
			form.Set("default_nonmember_action", "accept")
			form.Set("default_member_action", "defer")
		case "moderated":
			form.Set("default_nonmember_action", "hold")
			form.Set("default_member_action", "hold")
		default:
			return nil, bad("posting", "members, anyone or moderated")
		}
		details["posting"] = *in.Posting
	}
	if in.Archive != nil {
		if !slices.Contains(archiveSettings, *in.Archive) {
			return nil, bad("archive", "never, private or public")
		}
		details["archive"] = *in.Archive
	}
	if len(form) > 0 {
		mctx, mm := s.on(ctx, a.ID)
		if err := mm.PatchConfig(mctx, fqdn(l), form); err != nil {
			return nil, s.mailmanErr(err)
		}
	}
	if in.Archive != nil {
		if err := s.setArchive(ctx, l, *in.Archive); err != nil {
			return nil, err
		}
	}
	if len(details) > 1 {
		if err := s.audit.Record(ctx, event(c, p, "list.update", a.ID, l.ID, details)); err != nil {
			return nil, err
		}
	}
	v, err := s.view(ctx, *l)
	if err != nil {
		return nil, s.mailmanErr(err)
	}
	return &v, nil
}

// Delete removes a list and its subscribers. The domain stays known to Mailman only while it has lists.
func (s *Service) Delete(ctx context.Context, c auth.Client, p *auth.Principal, accountID, id string) error {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return err
	}
	l, err := s.own(ctx, a, id)
	if err != nil {
		return err
	}
	mctx, mm := s.on(ctx, a.ID)
	if err := s.remove(mctx, mm, l); err != nil {
		return s.mailmanErr(err)
	}
	return s.audit.Record(ctx, event(c, p, "list.delete", a.ID, l.ID, map[string]any{"address": fqdn(l)}))
}

func (s *Service) remove(ctx context.Context, mm *Mailman, l *store.MailingList) error {
	if err := mm.DeleteList(ctx, fqdn(l)); err != nil {
		return err
	}
	if err := s.db.Tx(ctx, func(tx *sql.Tx) error { return store.DeleteMailingList(ctx, tx, l.ID) }); err != nil {
		return err
	}
	if n, err := s.db.DomainMailingListCount(ctx, s.db.R, l.Domain); err == nil && n == 0 {
		_ = mm.DeleteDomain(ctx, l.Domain)
	}
	s.reloadMTA(ctx)
	return nil
}

// PurgeAccount removes every list of an account that was terminated (on this server, or on its node: the account row is gone by then, so the
// node is given); Mailman not being there is not an error.
func (s *Service) PurgeAccount(ctx context.Context, accountID, nodeID, username string) {
	ls, err := s.db.AccountMailingLists(ctx, accountID)
	if err != nil {
		return
	}
	mctx, mm := ctx, s.mm
	if nodeID != "" {
		mctx, mm = s.onNode(ctx, nodeID, username)
	}
	for i := range ls {
		if err := s.remove(mctx, mm, &ls[i]); err != nil {
			_ = s.db.Tx(ctx, func(tx *sql.Tx) error { return store.DeleteMailingList(ctx, tx, ls[i].ID) }) // the record must not outlive the account
		}
	}
}

// Members lists a list's subscribers.
func (s *Service) Members(ctx context.Context, p *auth.Principal, accountID, id string) (*Members, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	l, err := s.own(ctx, a, id)
	if err != nil {
		return nil, err
	}
	mctx, mm := s.on(ctx, a.ID)
	ms, total, err := mm.Roster(mctx, fqdn(l), "member", MaxMembers)
	if err != nil {
		return nil, s.mailmanErr(err)
	}
	return &Members{Items: ms, Total: total}, nil
}

// AddMember subscribes an address without asking it to confirm (the owner's own action).
func (s *Service) AddMember(ctx context.Context, c auth.Client, p *auth.Principal, accountID, id string, in MemberIn) error {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return err
	}
	l, err := s.own(ctx, a, id)
	if err != nil {
		return err
	}
	email, err := validate.Email(strings.TrimSpace(in.Email))
	if err != nil {
		return bad("email", "an email address")
	}
	if utf8Len(in.Name) > maxDisplay || strings.ContainsAny(in.Name, "\r\n") {
		return bad("name", "up to 80 characters on one line")
	}
	mctx, mm := s.on(ctx, a.ID)
	if err := mm.AddMember(mctx, fqdn(l), email, strings.TrimSpace(in.Name)); err != nil {
		return s.mailmanErr(err)
	}
	return s.audit.Record(ctx, event(c, p, "list.member.add", a.ID, l.ID, map[string]any{"address": fqdn(l), "member": email}))
}

// RemoveMember unsubscribes an address.
func (s *Service) RemoveMember(ctx context.Context, c auth.Client, p *auth.Principal, accountID, id, email string) error {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return err
	}
	l, err := s.own(ctx, a, id)
	if err != nil {
		return err
	}
	email, err = validate.Email(strings.TrimSpace(email))
	if err != nil {
		return bad("email", "an email address")
	}
	mctx, mm := s.on(ctx, a.ID)
	if err := mm.RemoveMember(mctx, fqdn(l), email); err != nil {
		if notFound(err) {
			return store.ErrNotFound
		}
		return s.mailmanErr(err)
	}
	return s.audit.Record(ctx, event(c, p, "list.member.remove", a.ID, l.ID, map[string]any{"address": fqdn(l), "member": email}))
}

// on returns the Mailman of an account's server and a context that sends the agent's calls there: this server's, or its node's through the node's
// agent (ADR-0164).
func (s *Service) on(ctx context.Context, accountID string) (context.Context, *Mailman) {
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil || a.NodeID == "" {
		return ctx, s.mm
	}
	return s.onNode(ctx, a.NodeID, a.Username)
}

func (s *Service) onNode(ctx context.Context, nodeID, username string) (context.Context, *Mailman) {
	if s.NodeMailman != nil {
		return store.WithNode(ctx, nodeID), s.NodeMailman(nodeID, username)
	}
	return store.WithNode(ctx, nodeID), NodeMailman(s.agent, nodeID, username)
}
