package httpapi

import (
	"errors"
	"slices"
	"testing"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/team"
)

// closedToSubUsers are the routes a customer reaches that no sub-user may
// use, whatever it is given: the team itself, and the search over the
// whole account.
var closedToSubUsers = []string{
	"GET /api/v1/search",
	"GET /api/v1/tickets",
	"POST /api/v1/tickets",
	"GET /api/v1/tickets/{id}",
	"POST /api/v1/tickets/{id}/messages",
	"POST /api/v1/tickets/{id}/close",
	"POST /api/v1/tickets/{id}/rating",
	"POST /api/v1/tickets/{id}/escalate",
	"PATCH /api/v1/tickets/{id}",
	"GET /api/v1/tickets/{id}/attachments/{file}",
	"GET /api/v1/tickets/options",
	"GET /api/v1/kb",
	"GET /api/v1/kb/{id}",
	"GET /api/v1/accounts/{id}/team",
	"POST /api/v1/accounts/{id}/team",
	"PUT /api/v1/team/{id}",
	"DELETE /api/v1/team/{id}",
	"GET /api/v1/backup-destinations",
	"POST /api/v1/backup-destinations",
	"PUT /api/v1/backup-destinations/{id}",
	"DELETE /api/v1/backup-destinations/{id}",
	"POST /api/v1/backup-destinations/{id}/test",
	"GET /api/v1/backup-schedule",
	"PUT /api/v1/backup-schedule",
}

func customerReaches(rt route) bool {
	return rt.access == authed && (len(rt.roles) == 0 || slices.Contains(rt.roles, store.RoleUser))
}

// Every route a customer can reach is in an area, is one every sub-user has,
// or is closed to sub-users on purpose. A new route that is none of these
// fails here, so it is never silently granted or denied.
func TestEverySubUserRouteIsAssigned(t *testing.T) {
	seen := map[string]bool{}
	for _, rt := range New(Deps{}).routes {
		key := rt.method + " " + rt.path
		seen[key] = true
		if !customerReaches(rt) {
			continue
		}
		closed := slices.Contains(closedToSubUsers, key)
		switch {
		case closed && (subUserBase(rt.path) || AreaOf(rt.path) != ""):
			t.Errorf("%s is closed to sub-users but also in an area", key)
		case !closed && !subUserBase(rt.path) && AreaOf(rt.path) == "":
			t.Errorf("%s is reachable by customers but belongs to no area: map it in areaPrefixes or close it in closedToSubUsers", key)
		}
	}
	for _, k := range closedToSubUsers {
		if !seen[k] {
			t.Errorf("closedToSubUsers lists %s, which is not a route", k)
		}
	}
}

func TestAreasAreConsistent(t *testing.T) {
	names := team.AreaNames()
	if len(slices.Compact(slices.Sorted(slices.Values(names)))) != len(names) {
		t.Errorf("an area twice: %v", names)
	}
	used := map[string]bool{}
	for prefix, a := range areaPrefixes {
		if !slices.Contains(names, a) {
			t.Errorf("prefix %s is in the unknown area %q", prefix, a)
		}
		used[a] = true
	}
	for _, a := range names {
		if !used[a] {
			t.Errorf("area %s has no route", a)
		}
	}
	// The longest prefix wins, so the pages of a domain's mail are email, the rest of the domain websites.
	for pattern, want := range map[string]string{
		"/api/v1/domains/{id}/mail/forward":     "email",
		"/api/v1/domains/{id}/php":              "websites",
		"/api/v1/domains/{id}":                  "websites",
		"/api/v1/dns/zones/{id}/dnssec":         "dns",
		"/api/v1/accounts/{id}/database-remote": "databases",
		"/api/v1/accounts/{id}/terminal":        "ssh",
		"/api/v1/accounts/{id}/team":            "",
		"/api/v1/team/{id}":                     "",
		"/api/v1/server/status":                 "",
		"/api/v1/accounts/{id}":                 "",
	} {
		if got := AreaOf(pattern); got != want {
			t.Errorf("%s: %q, want %q", pattern, got, want)
		}
	}
}

func subUser(areas ...string) *auth.Principal {
	if areas == nil {
		areas = []string{}
	}
	return &auth.Principal{
		Login:   &store.Login{ID: "S", Role: store.RoleSubuser, AccountID: "acct", Permissions: areas},
		Session: &store.Session{},
	}
}

// A sub-user with every area still cannot use what is not a customer's
// to use: admin and reseller routes, whatever their path says.
func TestSubUserNeverReachesAdminRoutes(t *testing.T) {
	all := subUser(team.AreaNames()...)
	for _, rt := range New(Deps{}).routes {
		if rt.access != authed || customerReaches(rt) {
			continue
		}
		if _, err := authorizeRole(all, rt); !errors.Is(err, apperr.ErrForbidden) {
			t.Errorf("%s %s: a sub-user got through: %v", rt.method, rt.path, err)
		}
	}
}

func TestAuthorizeRole(t *testing.T) {
	routes := map[string]route{}
	for _, rt := range New(Deps{}).routes {
		routes[rt.method+" "+rt.path] = rt
	}
	mail, files := routes["GET /api/v1/accounts/{id}/mail"], routes["GET /api/v1/accounts/{id}/files"]
	me, job := routes["GET /api/v1/me"], routes["GET /api/v1/jobs/{id}"]
	search := routes["GET /api/v1/search"]

	p := subUser("email")
	got, err := authorizeRole(p, mail)
	if err != nil {
		t.Fatal(err)
	}
	if got.Login.Role != store.RoleUser || !got.Login.IsSubUser() || got.Login.AccountID != "acct" || got.Login.ID != "S" {
		t.Errorf("the services should see a customer of the account that is still marked a sub-user: %+v", got.Login)
	}
	if p.Login.Role != store.RoleSubuser {
		t.Fatal("the stored login was changed: a sub-user would be the owner")
	}
	if got.Login == p.Login {
		t.Error("the principal shares the login it came from")
	}
	got.Login.Permissions[0] = "files"
	if p.Login.Permissions[0] != "email" {
		t.Error("the copy shares the permissions with the login it came from")
	}
	for name, rt := range map[string]route{"files": files, "search": search} {
		if _, err := authorizeRole(p, rt); !errors.Is(err, apperr.ErrForbidden) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, rt := range map[string]route{"me": me, "job": job} {
		if _, err := authorizeRole(subUser(), rt); err != nil {
			t.Errorf("%s with no area: %v", name, err)
		}
	}
	if _, err := authorizeRole(subUser(), mail); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a sub-user with nothing granted: %v", err)
	}
	// Others are not touched.
	owner := &auth.Principal{Login: &store.Login{ID: "O", Role: store.RoleUser}, Session: &store.Session{}}
	if got, err := authorizeRole(owner, files); err != nil || got != owner {
		t.Errorf("an owner: %v", err)
	}
	if _, err := authorizeRole(owner, routes["GET /api/v1/server/status"]); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("an owner on an admin route: %v", err)
	}
}

// The open-terminal check uses a route of its own: it must be the one in the table.
func TestTerminalRouteMatchesTheTable(t *testing.T) {
	for _, rt := range New(Deps{}).routes {
		if rt.method == accountTerminalRoute.method && rt.path == accountTerminalRoute.path {
			if !slices.Equal(rt.roles, accountTerminalRoute.roles) || rt.access != accountTerminalRoute.access {
				t.Errorf("roles or access differ: %+v", rt)
			}
			return
		}
	}
	t.Error("accountTerminalRoute is not a route")
}
