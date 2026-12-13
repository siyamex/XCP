package httpapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// Demo accounts are read-only for their own logins (ADM-ACC-13, ADR-0102).

var errDemo = newAPIError(http.StatusForbidden, "demo_mode", "this is a demonstration account: it can be looked at, not changed")

// demoMay lists what a demo account may still do besides reading: sign out and choose its theme.
func demoMay(rt route) bool {
	return rt.path == "/api/v1/auth/logout" || rt.path == "/api/v1/me/preferences"
}

// demoGuard refuses a change by a customer (or its sub-user) of a demo account.
// Reading is free, except the terminal, which is a way to change things. Someone helping
// through impersonation is not stopped, and neither is anyone who is not the account's own.
func (s *Server) demoGuard(ctx context.Context, p *auth.Principal, rt route, unsafe bool) error {
	if p == nil || p.Login == nil || p.Login.Role != store.RoleUser || p.Login.AccountID == "" || (p.Session != nil && p.Session.ImpersonatorID != "") {
		return nil
	}
	if (!unsafe && !strings.HasSuffix(rt.path, "/terminal")) || demoMay(rt) {
		return nil
	}
	if s.Accounts != nil && s.Accounts.IsDemo(ctx, p.Login.AccountID) {
		return errDemo
	}
	return nil
}
