package mail

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// The mail troubleshooter (ADM-MAIL-09, ADR-0085): how mail to an address is
// routed, step by step, the way the mail server decides it, plus what the
// domain's DNS says and what happened to recent mail for it.

// Trace outcomes.
const (
	OutcomeDelivered = "delivered" // into a mailbox of this server
	OutcomeForwarded = "forwarded" // on to other addresses; each is traced below
	OutcomeExternal  = "external"  // another server's: this one only passes it on
	OutcomeRejected  = "rejected"  // refused, with the reason in the steps
)

// TraceStep is one decision.
type TraceStep struct {
	Depth  int    `json:"depth"`  // 0: the address asked about; 1: where it forwards to ...
	Kind   string `json:"kind"`   // dns, domain, routing, account, mailbox, forwarder, catch_all, domain_forward, alias, result
	Status string `json:"status"` // ok, warning, error or info
	Detail string `json:"detail"`
}

// TraceResult is the whole report.
type TraceResult struct {
	Address string      `json:"address"`
	Outcome string      `json:"outcome"` // of the address itself
	Steps   []TraceStep `json:"steps"`
	Recent  []Delivery  `json:"recent"` // what Postfix did with mail to or from it lately
}

const maxTraceDepth = 5

type tracer struct {
	s     *Service
	ctx   context.Context
	steps []TraceStep
	seen  map[string]bool
}

func (t *tracer) add(depth int, kind, status, format string, args ...any) {
	t.steps = append(t.steps, TraceStep{Depth: depth, Kind: kind, Status: status, Detail: fmt.Sprintf(format, args...)})
}

// Trace follows an address through the server's rules. Admins only.
func (s *Service) Trace(ctx context.Context, p *auth.Principal, address string) (TraceResult, error) {
	if err := admin(p); err != nil {
		return TraceResult{}, err
	}
	address = strings.ToLower(strings.TrimSpace(address))
	local, domain, ok := strings.Cut(address, "@")
	if !ok || local == "" || domain == "" || len(address) > 254 || strings.ContainsAny(address, " <>,;\"") {
		return TraceResult{}, badField("address", validate.CodeFormat, "an address like name@example.com")
	}
	d, err := validate.Domain(domain)
	if err != nil {
		return TraceResult{}, badField("address", validate.CodeFormat, "the domain is not valid")
	}
	address = local + "@" + d
	t := &tracer{s: s, ctx: ctx, seen: map[string]bool{}}
	if err := t.dnsStep(d); err != nil {
		return TraceResult{}, err
	}
	out, err := t.route(address, 0)
	if err != nil {
		return TraceResult{}, err
	}
	res := TraceResult{Address: address, Outcome: out, Steps: t.steps, Recent: []Delivery{}}
	if recent, err := s.deliveries(ctx, nil, address, ""); err == nil {
		if len(recent) > 10 {
			recent = recent[:10]
		}
		res.Recent = recent
	}
	return res, nil
}

// dnsStep says where other servers send mail for the domain.
func (t *tracer) dnsStep(domain string) error {
	dom, err := t.s.db.DomainByName(t.ctx, domain)
	routing := store.MailLocal
	if err == nil {
		routing, err = t.s.zones.MailRouting(t.ctx, *dom)
		if err != nil {
			return err
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	c := t.s.checkMX(t.ctx, domain, routing, t.s.serverIPs(t.ctx))
	status := map[string]string{CheckOK: "ok", CheckWarning: "warning", CheckError: "error"}[c.Status]
	found := "none"
	if len(c.Found) > 0 {
		found = strings.Join(c.Found, ", ")
	}
	t.add(0, "dns", status, "MX of %s: %s. %s", domain, found, c.Detail)
	return nil
}

// route decides what happens to one address and returns the outcome.
func (t *tracer) route(address string, depth int) (string, error) {
	if depth > maxTraceDepth {
		t.add(depth, "result", "error", "forwarded through more than %d addresses: a loop or a chain too long to follow", maxTraceDepth)
		return OutcomeRejected, nil
	}
	if t.seen[address] {
		t.add(depth, "result", "error", "%s was reached before: the forwarders form a loop", address)
		return OutcomeRejected, nil
	}
	t.seen[address] = true
	local, domain, _ := strings.Cut(address, "@")
	dom, err := t.s.db.DomainByName(t.ctx, domain)
	if errors.Is(err, store.ErrNotFound) {
		t.add(depth, "domain", "info", "%s is not a domain of this server: mail for it goes to the server its MX records name", domain)
		return OutcomeExternal, nil
	}
	if err != nil {
		return "", err
	}
	acct, err := t.s.db.AccountByID(t.ctx, dom.AccountID)
	if err != nil {
		return "", err
	}
	t.add(depth, "domain", "ok", "%s is a %s domain of the account %s", domain, dom.Kind, acct.Username)
	if dom.Kind == store.DomainAlias {
		parent, err := t.s.db.DomainByID(t.ctx, dom.ParentID)
		if err != nil {
			return "", err
		}
		t.add(depth, "alias", "info", "%s shows %s: mail to %s@%s is handled as mail to %s@%s", domain, parent.Name, local, domain, local, parent.Name)
		dom = parent
	}
	routing, err := t.s.zones.MailRouting(t.ctx, *dom)
	if err != nil {
		return "", err
	}
	if routing != store.MailLocal {
		t.add(depth, "routing", "info", "the DNS of %s sends its mail to another server (%s), so this server passes it on", dom.Name, routing)
		return OutcomeExternal, nil
	}
	t.add(depth, "routing", "ok", "mail for %s is handled by this server", dom.Name)
	if acct.Status != store.AccountActive {
		t.add(depth, "account", "warning", "the account %s is %s", acct.Username, acct.Status)
	}

	if mb, err := t.s.db.MailboxAt(t.ctx, dom.ID, local); err == nil {
		switch {
		case !mb.CanReceive:
			t.add(depth, "mailbox", "error", "the mailbox %s@%s exists but is set not to receive mail", local, dom.Name)
			return OutcomeRejected, nil
		default:
			quota := "no quota of its own"
			if mb.QuotaMB > 0 {
				quota = fmt.Sprintf("quota %d MB", mb.QuotaMB)
			}
			t.add(depth, "mailbox", "ok", "delivered into the mailbox %s@%s (%s)", local, dom.Name, quota)
			return OutcomeDelivered, nil
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return "", err
	}

	if f, err := t.s.db.ForwarderAt(t.ctx, dom.ID, local); err == nil {
		return t.forwarder(*f, dom.Name, depth)
	} else if !errors.Is(err, store.ErrNotFound) {
		return "", err
	}

	md, err := t.s.db.MailDomainOf(t.ctx, dom.ID)
	if err != nil {
		return "", err
	}
	switch {
	case len(md.CatchAll) > 0:
		t.add(depth, "catch_all", "info", "no mailbox or forwarder %s@%s: the default address of %s takes it, and forwards to %s", local, dom.Name, dom.Name, strings.Join(md.CatchAll, ", "))
		return t.follow(md.CatchAll, depth)
	case md.ForwardTo != "":
		next := local + "@" + md.ForwardTo
		t.add(depth, "domain_forward", "info", "no mailbox or forwarder %s@%s: unknown addresses of %s go to the same name at %s", local, dom.Name, dom.Name, md.ForwardTo)
		return t.follow([]string{next}, depth)
	}
	t.add(depth, "result", "error", "there is no mailbox, forwarder or default address for %s@%s: the mail is refused as an unknown user", local, dom.Name)
	return OutcomeRejected, nil
}

func (t *tracer) forwarder(f store.Forwarder, domain string, depth int) (string, error) {
	switch {
	case f.FailMessage != "":
		t.add(depth, "forwarder", "error", "%s@%s is set to refuse mail with: %q", f.LocalPart, domain, f.FailMessage)
		return OutcomeRejected, nil
	case f.Pipe != "":
		t.add(depth, "forwarder", "ok", "%s@%s hands the mail to the script %s in the account's home", f.LocalPart, domain, f.Pipe)
		return OutcomeDelivered, nil
	}
	t.add(depth, "forwarder", "ok", "%s@%s forwards to %s", f.LocalPart, domain, strings.Join(f.Destinations, ", "))
	return t.follow(f.Destinations, depth)
}

// follow traces where a forwarder or the default address sends mail. The
// outcome is "forwarded" unless nothing it leads to can take the mail.
func (t *tracer) follow(dests []string, depth int) (string, error) {
	delivered := false
	for _, d := range dests {
		d = strings.ToLower(strings.TrimSpace(d))
		if !strings.Contains(d, "@") {
			t.add(depth+1, "result", "warning", "%q is not an address", d)
			continue
		}
		out, err := t.route(d, depth+1)
		if err != nil {
			return "", err
		}
		if out != OutcomeRejected {
			delivered = true
		}
	}
	if delivered {
		return OutcomeForwarded, nil
	}
	return OutcomeRejected, nil
}
