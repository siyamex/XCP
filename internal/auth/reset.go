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

// Self-service password reset (ADR-0205).

// ResetTTL is how long a reset link works.
const ResetTTL = time.Hour

// ErrResetToken is a reset link that is wrong, used or too old.
var ErrResetToken = errors.New("this reset link is not valid any more: ask for a new one")

// ResetMail is how the reset email goes out, and the panel's own address for its link (never the request's Host, which a caller chooses).
type ResetMail struct {
	Send     func(ctx context.Context, to, subject, body string) error
	PanelURL func(ctx context.Context) string // like https://panel.example.com:2443
}

// UseResetMail turns self-service reset on; without it RequestReset does nothing.
func (s *Service) UseResetMail(m ResetMail) {
	s.limMu.Lock()
	defer s.limMu.Unlock()
	s.resetMail = &m
}

// RequestReset mails a reset link to the login named by its username or email. The answer is the same whether or not such a login
// exists, and the mail goes out after the reply, so neither the answer nor its timing tells a caller which names are real.
func (s *Service) RequestReset(ctx context.Context, c Client, who string) error {
	who = strings.TrimSpace(who)
	if who == "" || len(who) > 254 {
		return &validate.Error{Field: "login", Code: validate.CodeRequired, Message: "your username or email address"}
	}
	if ok, wait := s.resetIP.Allowed(c.IP); !ok {
		return &RateLimitedError{RetryAfter: wait}
	}
	s.resetIP.Fail(c.IP) // every request counts: this sends mail
	s.limMu.RLock()
	m := s.resetMail
	s.limMu.RUnlock()
	if m == nil {
		return nil
	}
	go s.sendReset(context.WithoutCancel(ctx), c, who, m)
	return nil
}

func (s *Service) sendReset(ctx context.Context, c Client, who string, m *ResetMail) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	q := `SELECT id, username, email FROM logins WHERE status = ? AND email <> '' AND username = ?`
	if strings.Contains(who, "@") {
		q = `SELECT id, username, email FROM logins WHERE status = ? AND email <> '' AND LOWER(email) = LOWER(?) LIMIT 5`
	}
	rows, err := s.db.R.QueryContext(ctx, q, store.LoginActive, who)
	if err != nil {
		s.opt.Log.Warn("password reset", "err", err)
		return
	}
	type target struct{ id, user, email string }
	var list []target
	for rows.Next() {
		var t target
		if rows.Scan(&t.id, &t.user, &t.email) == nil {
			list = append(list, t)
		}
	}
	rows.Close()
	for _, t := range list {
		if ok, _ := s.resetLogin.Allowed(t.id); !ok {
			continue // three links an hour per login at most: no one can fill an inbox with them
		}
		s.resetLogin.Fail(t.id)
		token, hash := newToken()
		now := s.now()
		err := s.db.Tx(ctx, func(tx *sql.Tx) error {
			// One link at a time: a new one ends the ones before it.
			if _, err := tx.ExecContext(ctx, `DELETE FROM password_resets WHERE login_id = ?`, t.id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO password_resets (token_hash, login_id, created_at, expires_at) VALUES (?, ?, ?, ?)`,
				hex.EncodeToString(hash), t.id, store.FormatTime(now), store.FormatTime(now.Add(ResetTTL))); err != nil {
				return err
			}
			return s.audit.RecordTx(ctx, tx, audit.Event{
				IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: "auth.password.reset_requested",
				Result: audit.ResultOK, ActorID: t.id, TargetType: "login", TargetID: t.id,
			})
		})
		if err != nil {
			s.opt.Log.Warn("password reset", "err", err)
			continue
		}
		body := "Someone asked to reset the password of " + t.user + " on " + m.PanelURL(ctx) + ".\n\n" +
			"To choose a new password, open this link within an hour:\n" + m.PanelURL(ctx) + "/reset-password?token=" + token + "\n\n" +
			"If it was not you, ignore this email: your password stays as it is.\n"
		if err := m.Send(ctx, t.email, "Reset your password", body); err != nil {
			s.opt.Log.Warn("password reset mail", "login", t.id, "err", err)
		}
	}
}

// ResetPassword sets a new password with a reset link's token. It signs the login out everywhere; two-factor sign-in stays as it was.
func (s *Service) ResetPassword(ctx context.Context, c Client, token, next string) error {
	if err := validate.WithField(validate.Password(next), "password"); err != nil {
		return err
	}
	if ok, wait := s.ipLimit.Allowed(c.IP); !ok {
		return &RateLimitedError{RetryAfter: wait}
	}
	hash, err := s.hasher.Hash(ctx, next)
	if err != nil {
		return err
	}
	var loginID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT r.login_id FROM password_resets r JOIN logins l ON l.id = r.login_id
			WHERE r.token_hash = ? AND r.expires_at > ? AND l.status = ?`, hex.EncodeToString(hashToken(token)), store.FormatTime(s.now()), store.LoginActive).Scan(&loginID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrResetToken
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM password_resets WHERE login_id = ?`, loginID); err != nil {
			return err
		}
		if err := store.SetLoginPassword(ctx, tx, loginID, hash, false); err != nil {
			return err
		}
		if err := store.DeleteLoginSessions(ctx, tx, loginID, nil); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, audit.Event{
			IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: "auth.password.reset",
			Result: audit.ResultOK, ActorID: loginID, TargetType: "login", TargetID: loginID,
		})
	})
	if errors.Is(err, ErrResetToken) {
		s.ipLimit.Fail(c.IP) // guessing tokens counts as failed sign-ins
	}
	return err
}
