package auth

import (
	"context"
	"errors"
	"strings"

	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/store"
)

// ErrNoSSOLogin means the identity provider vouched for an address that no active admin login has, or more than one has.
var ErrNoSSOLogin = errors.New("auth: no admin login for this address")

// SSOLoginFor finds the one active admin login (staff logins too, never a support helper's) whose email is address,
// compared without regard to case. An address that is empty, or shared by two logins, finds none: the identity
// provider's word is only as good as the address being unique.
func (s *Service) SSOLoginFor(ctx context.Context, address string) (*store.Login, error) {
	address = strings.TrimSpace(address)
	if address == "" {
		return nil, ErrNoSSOLogin
	}
	ls, err := s.db.AdminLoginsByEmail(ctx, address)
	if err != nil {
		return nil, err
	}
	var found []*store.Login
	for i := range ls {
		if ls[i].Status == store.LoginActive && !store.IsSupportLogin(ls[i].Username) {
			found = append(found, &ls[i])
		}
	}
	if len(found) != 1 {
		return nil, ErrNoSSOLogin
	}
	return found[0], nil
}

// ErrSSOSecondFactor means the customer's login asks for a second factor, which a sign-in at the provider does not replace.
var ErrSSOSecondFactor = errors.New("auth: this login needs its second factor")

// SSOCustomerFor finds the one active login of a customer or reseller with this email (ADR-0253). An address any admin login has finds
// none: it can only ever mean that admin.
func (s *Service) SSOCustomerFor(ctx context.Context, address string) (*store.Login, error) {
	address = strings.TrimSpace(address)
	if address == "" {
		return nil, ErrNoSSOLogin
	}
	if admins, err := s.db.AdminLoginsByEmail(ctx, address); err != nil {
		return nil, err
	} else if len(admins) > 0 {
		return nil, ErrNoSSOLogin
	}
	ls, err := s.db.CustomerLoginsByEmail(ctx, address)
	if err != nil {
		return nil, err
	}
	if len(ls) != 1 || ls[0].Status != store.LoginActive {
		return nil, ErrNoSSOLogin
	}
	if ls[0].TOTPEnabled() || s.HasPasskeys(ctx, ls[0].ID) {
		return nil, ErrSSOSecondFactor
	}
	return &ls[0], nil
}

// StartSSOCustomerSession is StartSSOSession for a login SSOCustomerFor found.
func (s *Service) StartSSOCustomerSession(ctx context.Context, c Client, l *store.Login, provider string) (string, error) {
	if l.Role == store.RoleAdmin || l.Status != store.LoginActive {
		return "", ErrNoSSOLogin
	}
	return s.startSSO(ctx, c, l, provider)
}

// StartSSOSession signs in an admin login after its identity provider did (ADR-0109): a session like a password sign-in
// that needed no second factor. The provider is trusted for it, which is why the admin chooses it and why only
// an admin login can be reached this way.
func (s *Service) StartSSOSession(ctx context.Context, c Client, l *store.Login, provider string) (string, error) {
	if l.Role != store.RoleAdmin || l.Status != store.LoginActive || store.IsSupportLogin(l.Username) {
		return "", ErrNoSSOLogin
	}
	return s.startSSO(ctx, c, l, provider)
}

func (s *Service) startSSO(ctx context.Context, c Client, l *store.Login, provider string) (string, error) {
	now := s.now()
	token, idHash := newToken()
	sess := &store.Session{
		IDHash: idHash, LoginID: l.ID, MFAPassed: true, IP: c.IP, UserAgent: truncate(c.UserAgent, 512),
		CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(s.sessionMax()), ReauthAt: &now,
	}
	if err := s.db.CreateSession(ctx, sess); err != nil {
		return "", err
	}
	_ = s.db.TouchLastLogin(ctx, l.ID, now)
	s.record(ctx, c, l, "auth.login", audit.ResultOK, map[string]any{"mfa": "sso", "provider": provider})
	return token, nil
}

// RecordSSODenied notes a failed single sign-on, best effort, with the reason and the address the provider gave.
func (s *Service) RecordSSODenied(ctx context.Context, c Client, reason, address string) {
	s.record(ctx, c, nil, "auth.sso", audit.ResultDenied, map[string]any{"reason": reason, "email": truncate(address, 200)})
}
