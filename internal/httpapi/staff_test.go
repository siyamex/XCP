package httpapi

import (
	"slices"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

func TestStaffMay(t *testing.T) {
	all := StaffAreaList
	only := func(a string) []string { return []string{a} }
	for _, c := range []struct {
		areas           []string
		method, pattern string
		want            bool
	}{
		{only("accounts"), "GET", "/api/v1/accounts", true},
		{only("accounts"), "POST", "/api/v1/accounts/{id}/suspend", true},
		{only("accounts"), "POST", "/api/v1/accounts/{id}/sign-in/reset-2fa", true},
		{only("dns"), "GET", "/api/v1/accounts", false},
		{only("dns"), "PUT", "/api/v1/dns/zones/{id}", true},
		{only("dns"), "GET", "/api/v1/server/dns/sync", true},
		{only("dns"), "DELETE", "/api/v1/server/dns/orphans/{name}", false},
		{only("mail"), "GET", "/api/v1/server/mail/queue", true},
		{only("mail"), "POST", "/api/v1/server/mail/queue", true},
		{only("mail"), "PUT", "/api/v1/accounts/{id}/mail-hold", true},
		{only("mail"), "GET", "/api/v1/server/mysql/processes", false},
		{only("databases"), "POST", "/api/v1/server/mysql/processes/{id}/kill", true},
		{only("databases"), "PUT", "/api/v1/server/mysql/root-password", false}, // the root password and remote access are the admin's
		{all, "PUT", "/api/v1/server/mysql/remote", false},
		{all, "PUT", "/api/v1/server/mysql/settings", false},
		{all, "PUT", "/api/v1/server/mail", false},
		{all, "POST", "/api/v1/server/mail/repair-all", false},
		{all, "PUT", "/api/v1/server/dns", false},
		{all, "POST", "/api/v1/server/dns/bulk-ttl", false},
		{only("monitoring"), "GET", "/api/v1/server/status", true},
		// ADR-0208: billing per action.
		{only("billing"), "POST", "/api/v1/billing/orders/{id}/paid", true},
		{only("billing"), "POST", "/api/v1/billing/orders/{id}/refund", false},
		{only("billing"), "PUT", "/api/v1/billing/settings", false},
		{only("billing_refunds"), "POST", "/api/v1/billing/orders/{id}/refund", true},
		{only("billing_refunds"), "GET", "/api/v1/billing/orders", false},
		{only("billing_settings"), "PUT", "/api/v1/billing/prices/{id}", true},
		{only("billing_settings"), "POST", "/api/v1/billing/accounts/{id}/credit", false},
		{only("monitoring"), "POST", "/api/v1/server/jobs/{id}/cancel", false}, // reading only
		{only("monitoring"), "POST", "/api/v1/server/services/{id}/{action}", false},
		{only("monitoring"), "GET", "/api/v1/audit", true},
		// What is never in an area, for every area at once.
		{all, "POST", "/api/v1/accounts/{id}/terminate", false},
		{all, "POST", "/api/v1/accounts/{id}/impersonate", false},
		{all, "POST", "/api/v1/accounts/move", false},
		{all, "POST", "/api/v1/accounts/bulk", false},
		{all, "GET", "/api/v1/accounts/{id}/files", false},
		{all, "GET", "/api/v1/accounts/{id}/terminal", false},
		{all, "GET", "/api/v1/server/terminal", false},
		{all, "POST", "/api/v1/server/terminal/unlock", false},
		{all, "PUT", "/api/v1/server/root/password", false},
		{all, "POST", "/api/v1/server/root/keys", false},
		{all, "PUT", "/api/v1/server/settings", false},
		{all, "PUT", "/api/v1/server/firewall", false},
		{all, "POST", "/api/v1/server/reboot", false},
		{all, "POST", "/api/v1/server/backups/{id}/restore", false},
		{all, "POST", "/api/v1/resellers", false},
		{all, "GET", "/api/v1/staff", false},
		{all, "POST", "/api/v1/staff", false},
		{all, "PUT", "/api/v1/staff/{id}", false},
		{all, "DELETE", "/api/v1/staff/{id}", false},
		{all, "PUT", "/api/v1/server/ssl", false},
		{all, "GET", "/api/v1/search", false},
		// Its own pages.
		{nil, "GET", "/api/v1/me", true},
		{nil, "POST", "/api/v1/me/password", true},
		{nil, "GET", "/api/v1/jobs/{id}", true},
		{nil, "GET", "/api/v1/accounts", false},
	} {
		got := StaffMay(c.areas, c.method, c.pattern)
		if got != c.want {
			t.Errorf("%v %s %s: %v, want %v", c.areas, c.method, c.pattern, got, c.want)
		}
	}
}

// Every route an area names must exist, and nothing sensitive may be reachable
// by staff through a route the table does not list.
func TestStaffRoutesAreRealAndClosedByDefault(t *testing.T) {
	routes := New(Deps{}).routes
	known := map[string]route{}
	for _, rt := range routes {
		known[rt.method+" "+rt.path] = rt
	}
	for key, area := range staffRoutes {
		rt, ok := known[key]
		if !ok {
			t.Errorf("%q is in an area but is not a route", key)
			continue
		}
		if !slices.Contains(StaffAreaList, area) {
			t.Errorf("%q: unknown area %q", key, area)
		}
		if len(rt.roles) > 0 && !slices.Contains(rt.roles, store.RoleAdmin) {
			t.Errorf("%q is not an admin's route", key)
		}
		if area == StaffMonitoring && rt.method != "GET" {
			t.Errorf("%q: monitoring is for reading", key)
		}
	}
	for _, p := range staffPrefixes {
		if !slices.Contains(StaffAreaList, p.area) {
			t.Errorf("prefix %q: unknown area %q", p.prefix, p.area)
		}
		n := 0
		for _, rt := range routes {
			if strings.HasPrefix(rt.path, p.prefix) {
				n++
			}
		}
		if n == 0 {
			t.Errorf("prefix %q matches no route", p.prefix)
		}
	}
	// What a prefix opens must be an admin's route, never a customer's feature.
	for _, rt := range routes {
		for _, p := range staffPrefixes {
			if strings.HasPrefix(rt.path, p.prefix) && len(rt.roles) > 0 && !slices.Contains(rt.roles, store.RoleAdmin) {
				t.Errorf("%s %s opens to staff and is not an admin's route", rt.method, rt.path)
			}
		}
	}
	// Whatever else staff is let into by an area, the routes that run commands as a customer or as root stay closed.
	for _, rt := range routes {
		danger := strings.Contains(rt.path, "/terminal") || strings.Contains(rt.path, "/impersonate") || strings.Contains(rt.path, "/files") ||
			strings.Contains(rt.path, "/ssh") || strings.Contains(rt.path, "/root/") || strings.Contains(rt.path, "/api/v1/staff") ||
			strings.Contains(rt.path, "/server/settings") || strings.Contains(rt.path, "/server/reboot") || strings.Contains(rt.path, "/server/rebuild")
		if danger && StaffMay(StaffAreaList, rt.method, rt.path) {
			t.Errorf("staff may %s %s", rt.method, rt.path)
		}
	}
}

func TestAuthorizeRoleForStaff(t *testing.T) {
	staff := &auth.Principal{Login: &store.Login{ID: "s", Role: store.RoleAdmin, StaffAreas: []string{"accounts"}}, Session: &store.Session{}}
	full := &auth.Principal{Login: &store.Login{ID: "a", Role: store.RoleAdmin}, Session: &store.Session{}}
	admins := []string{store.RoleAdmin}
	for _, c := range []struct {
		p    *auth.Principal
		rt   route
		want bool
	}{
		{staff, route{method: "GET", path: "/api/v1/accounts", roles: admins}, true},
		{staff, route{method: "POST", path: "/api/v1/accounts/{id}/terminate", roles: admins}, false},
		{staff, route{method: "GET", path: "/api/v1/accounts", roles: []string{store.RoleReseller}}, false}, // not an admin's route
		{staff, route{method: "GET", path: "/api/v1/server/status", roles: admins}, false},                  // another area
		{full, route{method: "POST", path: "/api/v1/accounts/{id}/terminate", roles: admins}, true},
	} {
		got, err := authorizeRole(c.p, c.rt)
		if c.want != (err == nil) {
			t.Errorf("%s %s: %v", c.rt.method, c.rt.path, err)
		}
		if err != nil && err != apperr.ErrForbidden {
			t.Errorf("%v", err)
		}
		if err == nil && got.Login.Role != store.RoleAdmin {
			t.Errorf("role %s", got.Login.Role)
		}
	}
}
