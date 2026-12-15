package calendar

import (
	"context"
	"slices"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// Mailbox is a mailbox that may use calendars and contacts.
type Mailbox struct {
	Address string `json:"address"`
	Path    string `json:"path"` // the address of its calendars and contacts on the panel's host
}

// Overview is what the page shows.
type Overview struct {
	Mailboxes []Mailbox `json:"mailboxes"`
}

// Overview lists the mailboxes of an account that can sign in, with where their calendars are. A customer needs the feature.
func (s *Service) Overview(ctx context.Context, p *auth.Principal, accountID string) (Overview, error) {
	if p == nil {
		return Overview{}, apperr.ErrForbidden
	}
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil {
		return Overview{}, err
	}
	if gerr := apperr.NotOnNode(a.NodeID, "calendars and contacts"); gerr != nil {
		return Overview{}, gerr
	}
	switch p.Login.Role {
	case store.RoleAdmin:
		if a.OwnerID != "" {
			return Overview{}, store.ErrNotFound
		}
	case store.RoleUser:
		if p.Login.AccountID != a.ID {
			return Overview{}, store.ErrNotFound
		}
		if _, feats, err := s.plans.Entitlements(ctx, a.PackageID); err != nil {
			return Overview{}, err
		} else if !slices.Contains(feats, Feature) {
			return Overview{}, apperr.ErrForbidden
		}
	default:
		return Overview{}, apperr.ErrForbidden
	}
	ds, err := s.db.ListDomains(ctx, a.ID)
	if err != nil {
		return Overview{}, err
	}
	names := map[string]string{}
	for _, d := range ds {
		names[d.ID] = d.Name
	}
	mbs, err := store.AccountMailboxes(ctx, s.db.R, a.ID)
	if err != nil {
		return Overview{}, err
	}
	o := Overview{Mailboxes: []Mailbox{}}
	for _, m := range mbs {
		if !m.CanLogin || names[m.DomainID] == "" {
			continue
		}
		addr := m.LocalPart + "@" + names[m.DomainID]
		o.Mailboxes = append(o.Mailboxes, Mailbox{Address: addr, Path: Prefix + addr + "/"})
	}
	slices.SortFunc(o.Mailboxes, func(x, y Mailbox) int { return compare(x.Address, y.Address) })
	return o, nil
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
