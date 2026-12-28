package auth

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// One customer, several hosting accounts (D1, ADR-0207). A customer's login reaches its own account and those it linked; the session
// says which one it works on, and every service sees that one as the login's account.

// LinkedAccount is one hosting account a customer's login can work on.
type LinkedAccount struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Domain   string `json:"domain"`
	Own      bool   `json:"own"`     // the login's own account
	Current  bool   `json:"current"` // the one this session works on
}

func (s *Service) linked(ctx context.Context, loginID, accountID string) bool {
	var n int
	err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM login_accounts WHERE login_id = ? AND account_id = ?`, loginID, accountID).Scan(&n)
	return err == nil && n == 1
}

// ownAccount is the login's own account, whatever the session works on now.
func (s *Service) ownAccount(ctx context.Context, loginID string) (string, error) {
	var id sql.NullString
	err := s.db.R.QueryRowContext(ctx, `SELECT account_id FROM logins WHERE id = ?`, loginID).Scan(&id)
	return id.String, err
}

func customer(p *Principal) error {
	if p == nil || p.Login.Role != store.RoleUser {
		return apperr.ErrForbidden // sub-users, resellers and admins have no accounts of their own to link
	}
	return nil
}

// MyAccounts lists the login's own account and the linked ones.
func (s *Service) MyAccounts(ctx context.Context, p *Principal) ([]LinkedAccount, error) {
	if err := customer(p); err != nil {
		return nil, err
	}
	own, err := s.ownAccount(ctx, p.Login.ID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT id, username, primary_domain FROM accounts WHERE id = ?
		UNION ALL SELECT a.id, a.username, a.primary_domain FROM login_accounts l JOIN accounts a ON a.id = l.account_id WHERE l.login_id = ?
		ORDER BY 2`, own, p.Login.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LinkedAccount{}
	for rows.Next() {
		var a LinkedAccount
		if err := rows.Scan(&a.ID, &a.Username, &a.Domain); err != nil {
			return nil, err
		}
		a.Own, a.Current = a.ID == own, a.ID == p.Login.AccountID
		out = append(out, a)
	}
	return out, rows.Err()
}

// SwitchAccount makes the session work on another of the customer's accounts.
func (s *Service) SwitchAccount(ctx context.Context, c Client, p *Principal, accountID string) error {
	if err := customer(p); err != nil {
		return err
	}
	own, err := s.ownAccount(ctx, p.Login.ID)
	if err != nil {
		return err
	}
	switch {
	case accountID == own:
		accountID = ""
	case !s.linked(ctx, p.Login.ID, accountID):
		return store.ErrNotFound
	}
	if err := s.db.SetSessionAccount(ctx, p.Session.IDHash, accountID); err != nil {
		return err
	}
	return s.audit.Record(ctx, s.event(c, p, "auth.account.switch", map[string]any{"account_id": accountID}))
}

// LinkAccount adds another hosting account to the customer's login. The account's own login and password prove it is theirs; one with
// two-factor sign-in cannot be linked, or linking would get past its second factor.
func (s *Service) LinkAccount(ctx context.Context, c Client, p *Principal, username, password string) (LinkedAccount, error) {
	if err := customer(p); err != nil {
		return LinkedAccount{}, err
	}
	username = strings.ToLower(strings.TrimSpace(username))
	other, err := s.db.LoginByUsername(ctx, username)
	if errors.Is(err, store.ErrNotFound) || (err == nil && (other.Role != store.RoleUser || other.AccountID == "" || other.Status != store.LoginActive)) {
		return LinkedAccount{}, ErrInvalidCredentials // the same answer as a wrong password: no guessing which usernames exist
	}
	if err != nil {
		return LinkedAccount{}, err
	}
	if err := s.checkPassword(ctx, c, other, password, "auth.account.link"); err != nil {
		return LinkedAccount{}, err
	}
	own, err := s.ownAccount(ctx, p.Login.ID)
	if err != nil {
		return LinkedAccount{}, err
	}
	if other.AccountID == own {
		return LinkedAccount{}, &validate.Error{Field: "username", Code: validate.CodeFormat, Message: "that is the account you signed in with"}
	}
	if other.TOTPEnabled() || s.HasPasskeys(ctx, other.ID) {
		return LinkedAccount{}, apperr.NewConflict("second_factor", "that login uses two-factor sign-in: link it from there instead, by signing in to it and linking this one")
	}
	var n int
	if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM login_accounts WHERE login_id = ?`, p.Login.ID).Scan(&n); err != nil {
		return LinkedAccount{}, err
	}
	if n >= 50 {
		return LinkedAccount{}, apperr.NewConflict("too_many", "a login can reach at most 50 other accounts")
	}
	if _, err := s.db.W.ExecContext(ctx, `INSERT OR IGNORE INTO login_accounts (login_id, account_id, created_at) VALUES (?, ?, ?)`,
		p.Login.ID, other.AccountID, store.FormatTime(s.now())); err != nil {
		return LinkedAccount{}, err
	}
	a, err := s.db.AccountByID(ctx, other.AccountID)
	if err != nil {
		return LinkedAccount{}, err
	}
	if err := s.audit.Record(ctx, s.event(c, p, "auth.account.link", map[string]any{"account_id": a.ID, "username": a.Username})); err != nil {
		return LinkedAccount{}, err
	}
	return LinkedAccount{ID: a.ID, Username: a.Username, Domain: a.PrimaryDomain}, nil
}

// UnlinkAccount removes a linked account from the customer's login; the account and its own login stay.
func (s *Service) UnlinkAccount(ctx context.Context, c Client, p *Principal, accountID string) error {
	if err := customer(p); err != nil {
		return err
	}
	r, err := s.db.W.ExecContext(ctx, `DELETE FROM login_accounts WHERE login_id = ? AND account_id = ?`, p.Login.ID, accountID)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return store.ErrNotFound
	}
	if accountID == p.Login.AccountID {
		_ = s.db.SetSessionAccount(ctx, p.Session.IDHash, "")
	}
	return s.audit.Record(ctx, s.event(c, p, "auth.account.unlink", map[string]any{"account_id": accountID}))
}
