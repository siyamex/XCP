package terminal

import (
	"context"
	"encoding/hex"
	"sync"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// RootGrant is how long a confirmation allows one root terminal (ADM-SRV-10,
// ADR-0055): an admin confirms their password and a second factor, which
// allows one root terminal for this session within it.
const RootGrant = 5 * time.Minute

type grants struct {
	mu sync.Mutex
	at map[string]time.Time // by session
}

func sessionKey(p *auth.Principal) string { return hex.EncodeToString(p.Session.IDHash) }

// GrantRoot allows the session one root terminal; the caller has confirmed
// the password and a second factor.
func (s *Service) GrantRoot(p *auth.Principal) time.Time {
	s.roots.mu.Lock()
	defer s.roots.mu.Unlock()
	if s.roots.at == nil {
		s.roots.at = map[string]time.Time{}
	}
	now := time.Now()
	for k, t := range s.roots.at {
		if now.Sub(t) > RootGrant {
			delete(s.roots.at, k)
		}
	}
	s.roots.at[sessionKey(p)] = now
	return now.Add(RootGrant)
}

// takeGrant uses the session's grant, if it is still good.
func (s *Service) takeGrant(p *auth.Principal) bool {
	s.roots.mu.Lock()
	defer s.roots.mu.Unlock()
	t, ok := s.roots.at[sessionKey(p)]
	delete(s.roots.at, sessionKey(p))
	return ok && time.Since(t) <= RootGrant
}

// RootAccess is who may keep a root terminal open: an admin, not someone
// impersonating.
func RootAccess(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin || p.Session.ImpersonatorID != "" {
		return apperr.ErrForbidden
	}
	return nil
}

// OpenRoot opens the root terminal with the session's grant.
func (s *Service) OpenRoot(ctx context.Context, c auth.Client, p *auth.Principal, cols, rows int) (*Session, error) {
	if err := RootAccess(p); err != nil {
		return nil, err
	}
	if !s.takeGrant(p) {
		return nil, apperr.NewConflict("unlock_required", "confirm your password and a second factor first (the permission lasts 5 minutes and opens one terminal)")
	}
	conn, err := s.dialSocket(ctx, s.RootSocket, cols, rows)
	if noHelper(err) {
		if _, serr := s.agent.UserHelperStart(ctx, &agentv1.UserHelperStartRequest{Root: true}); serr != nil {
			return nil, serr
		}
		conn, err = s.dialSocket(ctx, s.RootSocket, cols, rows)
	}
	if err != nil {
		return nil, err
	}
	root := &store.Account{Username: "root"}
	sess := &Session{Helper: conn, Account: root, opened: time.Now(), s: s, event: audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: "terminal.root_open", Result: audit.ResultOK,
		TargetType: "server", TargetID: "root", Details: map[string]any{"username": "root"},
		ActorID: p.Login.ID, Role: p.Login.Role,
	}}
	if err := s.audit.Record(ctx, sess.event); err != nil {
		_ = conn.CloseNow()
		return nil, err
	}
	return sess, nil
}
