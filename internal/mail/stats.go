package mail

import (
	"context"
	"slices"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Mail statistics (ADM-MAIL-08, ADR-0084): what the mail server did, counted
// from the deliveries it keeps for two weeks.

// StatDays is the longest period, as long as the deliveries are kept.
const StatDays = 14

// Counts are what happened to mail over the period.
type Counts struct {
	Sent     int64 `json:"sent"`     // handed on or delivered, mail written by the domain's users
	Received int64 `json:"received"` // delivered into a mailbox of the domain
	Rejected int64 `json:"rejected"` // refused when it came in, to or from the domain
	Bounced  int64 `json:"bounced"`  // sent by the domain and returned or expired
	Deferred int64 `json:"deferred"` // sent by the domain and waiting to be tried again
}

func (c Counts) zero() bool { return c == Counts{} }

func (c *Counts) add(o Counts) {
	c.Sent += o.Sent
	c.Received += o.Received
	c.Rejected += o.Rejected
	c.Bounced += o.Bounced
	c.Deferred += o.Deferred
}

// DomainStats are the counts of one domain.
type DomainStats struct {
	Domain    string `json:"domain"`
	AccountID string `json:"account_id"`
	Account   string `json:"account"`
	Counts
}

// AccountStats are the counts of all the domains of an account.
type AccountStats struct {
	AccountID string `json:"account_id"`
	Account   string `json:"account"`
	Counts
}

// SenderStats are the counts of one sending address.
type SenderStats struct {
	Address   string `json:"address"`
	AccountID string `json:"account_id"`
	Account   string `json:"account"`
	Sent      int64  `json:"sent"`
	Bounced   int64  `json:"bounced"`
	Deferred  int64  `json:"deferred"`
	Rejected  int64  `json:"rejected"`
}

// Statistics is the report.
type Statistics struct {
	Days     int            `json:"days"`
	Totals   Counts         `json:"totals"`
	Other    Counts         `json:"other"` // domains that are not an account's here: forwarded or relayed mail, strangers' refused mail
	Domains  []DomainStats  `json:"domains"`
	Accounts []AccountStats `json:"accounts"`
	Senders  []SenderStats  `json:"top_senders"`
}

const topSenders = 20

// Statistics counts the mail of the last days days (1 to 14) per domain, per
// account and for the busiest senders. Admins only.
func (s *Service) Statistics(ctx context.Context, p *auth.Principal, days int) (Statistics, error) {
	if err := admin(p); err != nil {
		return Statistics{}, err
	}
	if days == 0 {
		days = 7
	}
	if days < 1 || days > StatDays {
		return Statistics{}, badField("days", validate.CodeOutOfRange, "1 to 14 days")
	}
	since := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	owners, err := s.db.DomainOwners(ctx)
	if err != nil {
		return Statistics{}, err
	}
	bySender, err := s.db.MailStatsBySender(ctx, since)
	if err != nil {
		return Statistics{}, err
	}
	byRcpt, err := s.db.MailStatsByRecipient(ctx, since)
	if err != nil {
		return Statistics{}, err
	}
	per := map[string]*Counts{}
	of := func(d string) *Counts {
		c := per[d]
		if c == nil {
			c = &Counts{}
			per[d] = c
		}
		return c
	}
	for _, r := range bySender {
		c := of(r.Domain)
		switch r.Status {
		case store.DeliverySent:
			c.Sent += r.Count
		case store.DeliveryBounced, store.DeliveryExpired:
			c.Bounced += r.Count
		case store.DeliveryDeferred:
			c.Deferred += r.Count
		case store.DeliveryRejected:
			c.Rejected += r.Count
		}
	}
	for _, r := range byRcpt {
		c := of(r.Domain)
		switch {
		case r.Status == store.DeliverySent && r.Local:
			c.Received += r.Count
		case r.Status == store.DeliveryRejected:
			c.Rejected += r.Count
		}
	}
	names, err := s.accountNames(ctx)
	if err != nil {
		return Statistics{}, err
	}
	out := Statistics{Days: days, Domains: []DomainStats{}, Accounts: []AccountStats{}, Senders: []SenderStats{}}
	acc := map[string]*AccountStats{}
	for d, c := range per {
		id, mine := owners[d]
		if !mine || c.zero() {
			continue // mail of other domains is not this server's to count
		}
		out.Totals.add(*c)
		out.Domains = append(out.Domains, DomainStats{Domain: d, AccountID: id, Account: names[id], Counts: *c})
		a := acc[id]
		if a == nil {
			a = &AccountStats{AccountID: id, Account: names[id]}
			acc[id] = a
		}
		a.add(*c)
	}
	for _, a := range acc {
		out.Accounts = append(out.Accounts, *a)
	}
	busiest := func(x, y Counts) int {
		return int((y.Sent + y.Received + y.Rejected + y.Bounced) - (x.Sent + x.Received + x.Rejected + x.Bounced))
	}
	slices.SortFunc(out.Domains, func(x, y DomainStats) int {
		if d := busiest(x.Counts, y.Counts); d != 0 {
			return d
		}
		return compare(x.Domain, y.Domain)
	})
	slices.SortFunc(out.Accounts, func(x, y AccountStats) int {
		if d := busiest(x.Counts, y.Counts); d != 0 {
			return d
		}
		return compare(x.Account, y.Account)
	})
	local := make([]string, 0, len(owners))
	for d := range owners {
		local = append(local, d)
	}
	senders, err := s.db.TopMailSenders(ctx, local, since, topSenders)
	if err != nil {
		return Statistics{}, err
	}
	for _, t := range senders {
		out.Senders = append(out.Senders, SenderStats{
			Address: t.Address, AccountID: owners[t.Domain], Account: names[owners[t.Domain]],
			Sent: t.Sent, Bounced: t.Bounced, Deferred: t.Deferred, Rejected: t.Rej,
		})
	}
	return out, nil
}

func compare(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// accountNames maps account IDs to user names.
func (s *Service) accountNames(ctx context.Context) (map[string]string, error) {
	list, err := s.db.ListAccounts(ctx, store.AccountFilter{OwnerID: "*"})
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(list))
	for _, a := range list {
		out[a.ID] = a.Username
	}
	return out, nil
}
