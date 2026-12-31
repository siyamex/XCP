package httpapi

import (
	"slices"
	"strings"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// Sub-users (USR-DASH-07, ADR-0069). A sub-user is a login of an account
// with a list of areas of the panel it may use. The router decides, for
// every request, whether the route belongs to one of its areas; a route
// that belongs to no area is closed to it. The services then see it as a
// customer of the account, so they need no knowledge of sub-users.

// areaPrefixes map a route's pattern to an area. The longest prefix wins,
// so /domains/{id}/mail is email, not websites. A pattern that no prefix
// matches belongs to no area.
var areaPrefixes = map[string]string{
	"/api/v1/accounts/{id}/mail":           "email",
	"/api/v1/accounts/{id}/calendar":       "email",
	"/api/v1/accounts/{id}/lists":          "email",
	"/api/v1/accounts/{id}/mailboxes":      "email",
	"/api/v1/accounts/{id}/forwarders":     "email",
	"/api/v1/mailboxes/{id}":               "email",
	"/api/v1/forwarders/{id}":              "email",
	"/api/v1/domains/{id}/mail":            "email",
	"/api/v1/dns/":                         "dns",
	"/api/v1/accounts/{id}/ddns":           "dns",
	"/api/v1/ddns/{id}":                    "dns",
	"/api/v1/accounts/{id}/domains":        "websites",
	"/api/v1/accounts/{id}/redirects":      "websites",
	"/api/v1/accounts/{id}/domain-verif":   "websites",
	"/api/v1/accounts/{id}/ssl":            "websites",
	"/api/v1/accounts/{id}/waf":            "websites",
	"/api/v1/accounts/{id}/php-extensions": "websites",
	"/api/v1/offered-domains":              "websites",
	"/api/v1/domains/{id}":                 "websites",
	"/api/v1/redirects/{id}":               "websites",
	"/api/v1/ssl/certificates":             "websites",
	"/api/v1/accounts/{id}/database":       "databases",
	"/api/v1/accounts/{id}/phpmyadmin":     "databases",
	"/api/v1/accounts/{id}/adminer":        "databases",
	"/api/v1/accounts/{id}/redis":          "databases",
	"/api/v1/databases/{id}":               "databases",
	"/api/v1/database-users/{id}":          "databases",
	"/api/v1/accounts/{id}/stats":          "stats",
	"/api/v1/accounts/{id}/logs":           "stats",
	"/api/v1/accounts/{id}/uptime":         "stats",
	"/api/v1/accounts/{id}/resources":      "stats",
	"/api/v1/accounts/{id}/usage-history":  "stats",
	"/api/v1/accounts/{id}/malware":        "security",
	"/api/v1/malware/":                     "security",
	"/api/v1/accounts/{id}/files":          "files",
	"/api/v1/accounts/{id}/ftp":            "ftp",
	"/api/v1/accounts/{id}/webdisk":        "files",
	"/api/v1/ftp/{id}":                     "ftp",
	"/api/v1/accounts/{id}/backups":        "backups",
	"/api/v1/backups/{id}":                 "backups",
	"/api/v1/accounts/{id}/cron":           "cron",
	"/api/v1/cron/{id}":                    "cron",
	"/api/v1/accounts/{id}/apps":           "apps",
	"/api/v1/accounts/{id}/app-installs":   "apps",
	"/api/v1/accounts/{id}/wordpress":      "apps",
	"/api/v1/accounts/{id}/git":            "apps",
	"/api/v1/accounts/{id}/tools":          "apps",
	"/api/v1/apps/{id}":                    "apps",
	"/api/v1/app-installs/{id}":            "apps",
	"/api/v1/git/{id}":                     "apps",
	"/api/v1/app-catalog":                  "apps",
	"/api/v1/tools/":                       "apps",
	"/api/v1/accounts/{id}/ssh-keys":       "ssh",
	"/api/v1/ssh-keys/{id}":                "ssh",
	"/api/v1/accounts/{id}/terminal":       "ssh",
}

// AreaOf returns the area of a route pattern, "" if it has none.
func AreaOf(pattern string) string {
	best, area := 0, ""
	for prefix, a := range areaPrefixes {
		if strings.HasPrefix(pattern, prefix) && len(prefix) > best {
			best, area = len(prefix), a
		}
	}
	return area
}

// subUserBase are the routes every sub-user has: their own sign-in pages
// and tokens, the announcements, and the jobs they started.
func subUserBase(pattern string) bool {
	return pattern == "/api/v1/me" || strings.HasPrefix(pattern, "/api/v1/me/") || pattern == "/api/v1/jobs/{id}"
}

// SubUserMay reports whether a sub-user with these areas may use a route.
func SubUserMay(areas []string, pattern string) bool {
	if subUserBase(pattern) {
		return true
	}
	a := AreaOf(pattern)
	return a != "" && slices.Contains(areas, a)
}

// authorizeRole checks a signed-in login against a route's roles, for a
// session and for an API token alike, and returns the principal the
// handler sees. A sub-user gets a copy of its login in the role of a
// customer: the stored login is never changed.
func authorizeRole(p *auth.Principal, rt route) (*auth.Principal, error) {
	if p.Login.IsStaff() {
		// An admin with only some areas: the route must be one of them, and an admin's.
		if (len(rt.roles) > 0 && !slices.Contains(rt.roles, store.RoleAdmin)) || !StaffMay(p.Login.StaffAreas, rt.method, rt.path) {
			return nil, apperr.ErrForbidden
		}
		return p, nil
	}
	if p.Login.Role != store.RoleSubuser {
		if len(rt.roles) > 0 && !slices.Contains(rt.roles, p.Login.Role) {
			return nil, apperr.ErrForbidden
		}
		return p, nil
	}
	if (len(rt.roles) > 0 && !slices.Contains(rt.roles, store.RoleUser)) || !SubUserMay(p.Login.Permissions, rt.path) {
		return nil, apperr.ErrForbidden
	}
	l := *p.Login
	l.Role = store.RoleUser
	l.Permissions = slices.Clone(p.Login.Permissions)
	if l.Permissions == nil {
		l.Permissions = []string{}
	}
	return &auth.Principal{Login: &l, Session: p.Session}, nil
}
