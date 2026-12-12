package auth

import (
	"context"

	"github.com/siyamex/XCP/internal/store"
)

// Two-factor policies (ADM-SEC-08): who must have 2FA to use the panel.
const (
	MFANone      = "none"
	MFAAdmins    = "admins"    // admins
	MFAResellers = "resellers" // admins and resellers
	MFAAll       = "all"       // everyone
)

// SetMFAPolicy sets who must use two-factor sign-in, from now on. Logins
// that must and have not set it up can only reach the pages to do so.
func (s *Service) SetMFAPolicy(policy string) {
	s.limMu.Lock()
	defer s.limMu.Unlock()
	s.mfaPolicy = policy
}

// MFAEnrollmentRequired reports whether the login must set up 2FA before
// it may use the panel.
func (s *Service) MFAEnrollmentRequired(l *store.Login) bool {
	s.limMu.RLock()
	policy := s.mfaPolicy
	s.limMu.RUnlock()
	if l.TOTPEnabled() {
		return false
	}
	if store.IsSupportLogin(l.Username) {
		return false // its way in is the link an admin made with two-factor sign-in (ADR-0101)
	}
	var required bool
	switch policy {
	case MFAAdmins:
		required = l.Role == store.RoleAdmin
	case MFAResellers:
		required = l.Role == store.RoleAdmin || l.Role == store.RoleReseller
	case MFAAll:
		required = true
	}
	// A passkey is a second factor too (ADR-0048).
	return required && !s.HasPasskeys(context.Background(), l.ID)
}
