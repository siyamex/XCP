package auth

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Email verification and self-service email change (ADR-0206).

// VerifyTTL is how long an email check link works.
const VerifyTTL = 24 * time.Hour

// ErrVerifyToken is a check link that is wrong, used or too old.
var ErrVerifyToken = errors.New("this link is not valid any more: send a new one from your security page")

// EmailState is a login's address, whether a link sent to it was opened, and an address it is changing to.
type EmailState struct {
	Email    string `json:"email"`
	Verified bool   `json:"verified"`
	Pending  string `json:"pending,omitempty"` // waits for its link to be opened
}

// Email returns the login's email state.
func (s *Service) Email(ctx context.Context, p *Principal) (EmailState, error) {
	var out EmailState
	var at sql.NullString
	if err := s.db.R.QueryRowContext(ctx, `SELECT email, email_verified_at FROM logins WHERE id = ?`, p.Login.ID).Scan(&out.Email, &at); err != nil {
		return out, err
	}
	out.Verified = at.Valid && out.Email != ""
	err := s.db.R.QueryRowContext(ctx, `SELECT email FROM email_checks WHERE login_id = ? AND expires_at > ? AND email <> ? ORDER BY created_at DESC LIMIT 1`,
		p.Login.ID, store.FormatTime(s.now()), out.Email).Scan(&out.Pending)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return out, err
}

// ChangeEmail starts a change of the login's address: the password is checked, and a link goes to the new address, which takes
// effect only when the link is opened. Until then the old address stays (and gets password resets).
func (s *Service) ChangeEmail(ctx context.Context, c Client, p *Principal, password, email string) error {
	addr, err := validate.Email(strings.TrimSpace(email))
	if err != nil {
		return validate.WithField(err, "email")
	}
	if err := s.checkPassword(ctx, c, p.Login, password, "auth.email.change"); err != nil {
		return err
	}
	return s.sendCheck(ctx, c, p, addr, "auth.email.change_requested")
}

// SendEmailCheck mails a link that confirms the login's current address.
func (s *Service) SendEmailCheck(ctx context.Context, c Client, p *Principal) error {
	if p.Login.Email == "" {
		return &validate.Error{Field: "email", Code: validate.CodeRequired, Message: "this login has no email address yet"}
	}
	return s.sendCheck(ctx, c, p, p.Login.Email, "auth.email.check_requested")
}

func (s *Service) sendCheck(ctx context.Context, c Client, p *Principal, addr, action string) error {
	s.limMu.RLock()
	m := s.resetMail
	s.limMu.RUnlock()
	if m == nil {
		return errors.New("this server sends no email")
	}
	if ok, wait := s.resetLogin.Allowed("check:" + p.Login.ID); !ok {
		return &RateLimitedError{RetryAfter: wait}
	}
	s.resetLogin.Fail("check:" + p.Login.ID) // three links an hour
	token, hash := newToken()
	now := s.now()
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM email_checks WHERE login_id = ?`, p.Login.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO email_checks (token_hash, login_id, email, created_at, expires_at) VALUES (?, ?, ?, ?, ?)`,
			hex.EncodeToString(hash), p.Login.ID, addr, store.FormatTime(now), store.FormatTime(now.Add(VerifyTTL))); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, s.event(c, p, action, map[string]any{"email": addr}))
	})
	if err != nil {
		return err
	}
	body := "Please confirm that " + addr + " is the email address of " + p.Login.Username + " on " + m.PanelURL(ctx) + ".\n\n" +
		"Open this link within a day:\n" + m.PanelURL(ctx) + "/verify-email?token=" + token + "\n\n" +
		"If you did not ask for this, ignore this email: nothing changes.\n"
	return m.Send(ctx, addr, "Confirm your email address", body)
}

// VerifyEmail opens a check link: the address it was sent to becomes the login's, checked.
func (s *Service) VerifyEmail(ctx context.Context, c Client, token string) error {
	if ok, wait := s.ipLimit.Allowed(c.IP); !ok {
		return &RateLimitedError{RetryAfter: wait}
	}
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		var loginID, addr string
		err := tx.QueryRowContext(ctx, `SELECT login_id, email FROM email_checks WHERE token_hash = ? AND expires_at > ?`,
			hex.EncodeToString(hashToken(token)), store.FormatTime(s.now())).Scan(&loginID, &addr)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrVerifyToken
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM email_checks WHERE login_id = ?`, loginID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE logins SET email = ?, email_verified_at = ?, updated_at = ? WHERE id = ?`,
			addr, store.FormatTime(s.now()), store.FormatTime(s.now()), loginID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, audit.Event{
			IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: "auth.email.verified",
			Result: audit.ResultOK, ActorID: loginID, TargetType: "login", TargetID: loginID, Details: map[string]any{"email": addr},
		})
	})
	if errors.Is(err, ErrVerifyToken) {
		s.ipLimit.Fail(c.IP)
	}
	return err
}
