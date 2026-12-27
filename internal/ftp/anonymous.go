package ftp

import (
	"context"
	"database/sql"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// Anonymous FTP (USR-FTP-04, ADR-0197): an account with a dedicated address
// can serve its public_ftp, read only, to anonymous visitors on that address.
// The admin allows it for the server; it is off until then.

const settingAnonymous = "ftp.anonymous"

// Anonymous is an account's anonymous FTP.
type Anonymous struct {
	Allowed   bool     `json:"allowed"`   // the admin allows it on this server
	Enabled   bool     `json:"enabled"`   // the account wants it
	Addresses []string `json:"addresses"` // its dedicated addresses, where it is served
	Folder    string   `json:"folder"`    // public_ftp
	JobID     string   `json:"job_id,omitempty"`
}

func (s *Service) anonymousAllowed(ctx context.Context) bool {
	var on bool
	if err := s.db.GetSetting(ctx, settingAnonymous, &on); err != nil {
		return false
	}
	return on
}

// anonymousIPs are the addresses an account's anonymous FTP is served on: none unless allowed and on.
func (s *Service) anonymousIPs(ctx context.Context, a *store.Account) ([]string, bool, error) {
	on, err := store.FTPAnonymous(ctx, s.db.R, a.ID)
	if err != nil {
		return nil, false, err
	}
	ips, err := store.AccountServerIPs(ctx, s.db.R, a.ID)
	if err != nil {
		return nil, on, err
	}
	out := []string{}
	for _, ip := range ips {
		out = append(out, ip.Address)
	}
	return out, on, nil
}

func (s *Service) anonymousView(ctx context.Context, a *store.Account) (Anonymous, error) {
	ips, on, err := s.anonymousIPs(ctx, a)
	return Anonymous{Allowed: s.anonymousAllowed(ctx), Enabled: on, Addresses: ips, Folder: "public_ftp"}, err
}

// GetAnonymous returns an account's anonymous FTP.
func (s *Service) GetAnonymous(ctx context.Context, p *auth.Principal, accountID string) (Anonymous, error) {
	a, _, err := s.access(ctx, p, accountID)
	if err != nil {
		return Anonymous{}, err
	}
	return s.anonymousView(ctx, a)
}

// SetAnonymous turns an account's anonymous FTP on or off.
func (s *Service) SetAnonymous(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, enabled bool) (Anonymous, error) {
	a, _, err := s.forChange(ctx, p, accountID)
	if err != nil {
		return Anonymous{}, err
	}
	v, err := s.anonymousView(ctx, a)
	if err != nil {
		return v, err
	}
	if enabled && !v.Allowed {
		return v, apperr.NewConflict("not_allowed", "the server's administrator has not allowed anonymous FTP")
	}
	if enabled && len(v.Addresses) == 0 {
		return v, apperr.NewConflict("no_address", "anonymous FTP needs an address dedicated to the account: FTP cannot tell domains apart")
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetFTPAnonymous(ctx, tx, a.ID, enabled, time.Now().UTC()); err != nil {
			return err
		}
		if v.JobID, err = s.EnqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		e := event(c, p, "ftp.anonymous", a.ID, a.ID, map[string]any{"enabled": enabled, "addresses": v.Addresses})
		e.TargetType = "account"
		return s.audit.RecordTx(ctx, tx, e)
	})
	v.Enabled = enabled
	return v, err
}

// AnonymousSetting is the admin's switch for the server.
type AnonymousSetting struct {
	Allowed  bool `json:"allowed"`
	Accounts int  `json:"accounts"` // with anonymous FTP on
}

// GetAnonymousSetting returns the admin's switch (admins only).
func (s *Service) GetAnonymousSetting(ctx context.Context, p *auth.Principal) (AnonymousSetting, error) {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return AnonymousSetting{}, apperr.ErrForbidden
	}
	ids, err := store.FTPAnonymousAccounts(ctx, s.db.R)
	return AnonymousSetting{Allowed: s.anonymousAllowed(ctx), Accounts: len(ids)}, err
}

// SetAnonymousSetting allows or forbids anonymous FTP on the server; the
// accounts that have it on are applied again.
func (s *Service) SetAnonymousSetting(ctx context.Context, c auth.Client, p *auth.Principal, allowed bool) (AnonymousSetting, error) {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return AnonymousSetting{}, apperr.ErrForbidden
	}
	if err := s.db.SetSetting(ctx, settingAnonymous, allowed); err != nil {
		return AnonymousSetting{}, err
	}
	ids, err := store.FTPAnonymousAccounts(ctx, s.db.R)
	if err != nil {
		return AnonymousSetting{}, err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := s.EnqueueApply(ctx, tx, p.Login.ID, id); err != nil {
				return err
			}
		}
		e := event(c, p, "ftp.anonymous_setting", "", "", map[string]any{"allowed": allowed, "accounts": len(ids)})
		e.TargetType = "server"
		return s.audit.RecordTx(ctx, tx, e)
	})
	return AnonymousSetting{Allowed: allowed, Accounts: len(ids)}, err
}
