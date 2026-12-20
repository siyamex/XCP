package lists

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"github.com/siyamex/XCP/internal/store"
)

// moveMembers bounds how many subscribers of one list a move carries (Mailman's roster is read in one page).
const moveMembers = 100000

// server is the Mailman of a server ("" this one, else a node) and a context for the agent calls there.
func (s *Service) server(ctx context.Context, node, username string) (context.Context, *Mailman) {
	if node == "" {
		return ctx, s.mm
	}
	return s.onNode(ctx, node, username)
}

// MoveAccount makes an account's lists, with their settings, owners and subscribers, in the Mailman of the server it is moving to (ADR-0165). On an
// error what it made there is removed again. finish removes them from the server it left once the move is done (their archives stay there); undo
// removes what it made, for a move that fails later.
func (s *Service) MoveAccount(ctx context.Context, a *store.Account, from, to string) (finish, undo func(), err error) {
	ls, err := s.db.AccountMailingLists(ctx, a.ID)
	if err != nil || len(ls) == 0 {
		return func() {}, func() {}, err
	}
	fctx, fmm := s.server(ctx, from, a.Username)
	tctx, tmm := s.server(ctx, to, a.Username)
	var made []store.MailingList
	undo = func() {
		for i := range made {
			_ = tmm.DeleteList(tctx, fqdn(&made[i]))
		}
	}
	for _, l := range ls {
		name := fqdn(&l)
		c, err := fmm.GetConfig(fctx, name)
		if err != nil {
			undo()
			return nil, nil, fmt.Errorf("list %s: %w", name, s.mailmanErr(err))
		}
		owners, _, err := fmm.Roster(fctx, name, "owner", 100)
		if err == nil && len(owners) == 0 {
			err = errors.New("it has none")
		}
		if err != nil {
			undo()
			return nil, nil, fmt.Errorf("the owners of %s: %w", name, err)
		}
		members, _, err := fmm.Roster(fctx, name, "member", moveMembers)
		if err != nil {
			undo()
			return nil, nil, fmt.Errorf("the members of %s: %w", name, err)
		}
		if err := tmm.EnsureDomain(tctx, l.Domain); err != nil {
			undo()
			return nil, nil, s.mailmanErr(err)
		}
		if err := tmm.CreateList(tctx, name, owners[0].Email); err != nil {
			undo()
			return nil, nil, fmt.Errorf("make %s there: %w", name, s.mailmanErr(err))
		}
		made = append(made, l)
		for _, o := range owners[1:] {
			if err := tmm.AddOwner(tctx, name, o.Email); err != nil {
				undo()
				return nil, nil, err
			}
		}
		form := url.Values{
			"description": {c.Description}, "subscription_policy": {c.SubscriptionPolicy}, "default_nonmember_action": {c.NonmemberAction},
			"default_member_action": {c.MemberAction}, "archive_policy": {l.Archive},
		}
		if err := tmm.PatchConfig(tctx, name, form); err != nil {
			undo()
			return nil, nil, s.mailmanErr(err)
		}
		for _, m := range members {
			if err := tmm.AddMember(tctx, name, m.Email, m.Name); err != nil {
				undo()
				return nil, nil, fmt.Errorf("subscribe %s to %s there: %w", m.Email, name, s.mailmanErr(err))
			}
		}
	}
	s.reloadMTA(tctx) // the new server's Postfix takes the lists' addresses
	return func() {
		for i := range ls {
			_ = fmm.DeleteList(fctx, fqdn(&ls[i]))
			_ = fmm.DeleteDomain(fctx, ls[i].Domain) // the domain is the moved account's: no list of it is left on the old server
		}
		s.reloadMTA(fctx)
	}, undo, nil
}
