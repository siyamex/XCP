package billing

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strings"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// A reseller's store (ADR-0182). Every sale belongs to a seller: "" for the admins, or a reseller's login id. The seller travels in the
// context, and decides whose settings, keys, packages and invoice numbers are used.

type sellerKey struct{}

func withSeller(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, sellerKey{}, id)
}

func sellerOf(ctx context.Context) string {
	id, _ := ctx.Value(sellerKey{}).(string)
	return id
}

// SellerID is the seller a context from Seller is for: a reseller's login id, or "" for the admins.
func SellerID(ctx context.Context) string { return sellerOf(ctx) }

// Seller is the store of the reseller with this username; "" is the admins' store.
func (s *Service) Seller(ctx context.Context, username string) (context.Context, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	if username == "" {
		return withSeller(ctx, ""), nil
	}
	l, err := s.db.LoginByUsername(ctx, username)
	if errors.Is(err, store.ErrNotFound) || (err == nil && (l.Role != store.RoleReseller || l.Status != store.LoginActive)) {
		return ctx, store.ErrNotFound
	}
	if err != nil {
		return ctx, err
	}
	return withSeller(ctx, l.ID), nil
}

// scope is the store an admin or a reseller manages: the admins' or their own.
func scope(ctx context.Context, p *auth.Principal) (context.Context, error) {
	switch {
	case p != nil && p.Login.Role == store.RoleAdmin:
		return withSeller(ctx, ""), nil
	case p != nil && p.Login.Role == store.RoleReseller:
		return withSeller(ctx, p.Login.ID), nil
	}
	return ctx, apperr.ErrForbidden
}

// byOrder is the store an order was sold by.
func (s *Service) byOrder(ctx context.Context, id string) context.Context {
	var sid string
	_ = s.db.R.QueryRowContext(ctx, `SELECT seller_id FROM orders WHERE id = ?`, id).Scan(&sid)
	return withSeller(ctx, sid)
}

// byAccount is the store that bills an account: its reseller's, or the admins'.
func (s *Service) byAccount(ctx context.Context, accountID string) context.Context {
	var sid string
	err := s.db.R.QueryRowContext(ctx, `SELECT COALESCE(l.id, '') FROM accounts a LEFT JOIN logins l ON l.id = a.owner_id AND l.role = 'reseller' WHERE a.id = ?`, accountID).Scan(&sid)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.log.Warn("store: whose account", "account", accountID, "error", err)
	}
	return withSeller(ctx, sid)
}

// adminStore refuses what only the admins' store has (coupons, add-ons, affiliates, domains).
func adminStore(ctx context.Context) error {
	if sellerOf(ctx) != "" {
		return apperr.NewConflict("not_in_this_store", "this store does not offer that")
	}
	return nil
}

// sellerName is the username of the reseller whose store ctx is, or "".
func (s *Service) sellerName(ctx context.Context) string {
	var name string
	if id := sellerOf(ctx); id != "" {
		_ = s.db.R.QueryRowContext(ctx, `SELECT username FROM logins WHERE id = ?`, id).Scan(&name)
	}
	return name
}

// storeLink is the store page at site for the store in ctx, with the query q.
func (s *Service) storeLink(ctx context.Context, site, q string) string {
	if name := s.sellerName(ctx); name != "" {
		q = strings.TrimSuffix("seller="+url.QueryEscape(name)+"&"+q, "&")
	}
	if q == "" {
		return site + "/store"
	}
	return site + "/store?" + q
}

func storeKey(ctx context.Context) string {
	if id := sellerOf(ctx); id != "" {
		return settingKey + ":" + id
	}
	return settingKey
}
