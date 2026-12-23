// Package advisor is the security advisor (ADM-SEC-06, ADR-0068): checks
// of weak settings, read from the server itself where it can be, with a
// fix button for the changes that are safe and reversible.
//
// A check that cannot be made says "unknown", never "ok". A fix is chosen
// by the id of a check from a fixed table; the client sends nothing else.
package advisor

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/serversettings"
	"github.com/siyamex/XCP/internal/store"
)

// Statuses of a check.
const (
	OK      = "ok"
	Info    = "info"    // a suggestion
	Warn    = "warn"    // weak
	Crit    = "crit"    // dangerous
	Unknown = "unknown" // the check could not be made
)

// Result is one check as the panel shows it. The texts are in the web
// app's language files, by id; Params fill them in.
type Result struct {
	ID     string            `json:"id"`
	Status string            `json:"status"`
	Params map[string]string `json:"params,omitempty"`
	CanFix bool              `json:"can_fix"` // a fix button works now
	Link   string            `json:"link,omitempty"`
}

// Settings is the server settings the advisor reads and changes.
type Settings interface {
	Int(ctx context.Context, key string) int
	Bool(ctx context.Context, key string) bool
	String(ctx context.Context, key string) string
	Update(ctx context.Context, c auth.Client, p *auth.Principal, in map[string]any) ([]serversettings.Item, error)
}

// Deps are what the advisor reads.
type Deps struct {
	DB              *store.DB
	Audit           *audit.Recorder
	Agent           agentrpc.Client
	Settings        Settings
	FirewallOn      func(ctx context.Context) (bool, error)
	BackupScheduled func(ctx context.Context) (bool, error)
	// OutdatedApps counts the installed apps that have an update in the installer (ADR-0188); nil: not checked.
	OutdatedApps func(ctx context.Context) (int, error)
}

// Service is the security advisor.
type Service struct {
	d   Deps
	Now func() time.Time
}

// NewService returns the advisor.
func NewService(d Deps) *Service { return &Service{d: d, Now: time.Now} }

// env is what one run of the checks fetched once.
type env struct {
	ctx    context.Context
	s      *Service
	state  *agentv1.SecurityStateResponse
	stateE error
	no2FA  []string
	no2FAE error
}

type check struct {
	id  string
	run func(e *env) Result
	fix map[string]any // the settings a fix sets; nil: no fix button
}

func (s *Service) checks() []check {
	return []check{
		{"ssh_root_login", checkSSHRoot, map[string]any{"ssh.root_login": "prohibit-password"}},
		{"ssh_password", checkSSHPassword, nil}, // no button: customers who sign in over SSH with a password would be cut off
		{"ssh_drift", checkSSHDrift, nil},
		{"open_relay", checkOpenRelay, nil},
		{"compilers", checkCompilers, map[string]any{"security.restrict_compilers": true}},
		{"php_eol", checkPHP, nil},
		{"two_factor_policy", checkPolicy2FA, map[string]any{"auth.require_2fa": "admins"}},
		{"admins_2fa", checkAdmins2FA, nil},
		{"password_length", checkPasswordLength, map[string]any{"security.password_min_length": float64(12)}},
		{"os_updates", checkOSUpdates, map[string]any{"updates.os_auto": true}},
		{"process_limit", checkProcessLimit, map[string]any{"security.max_processes": float64(1000)}},
		{"firewall", checkFirewall, nil},
		{"backups", checkBackups, nil},
		{"waf", checkWAF, map[string]any{"web.waf_default": "detect"}},
		{"malware", checkMalware, nil},
		{"apps_outdated", checkApps, nil},
	}
}

func admin(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return apperr.ErrForbidden
	}
	return nil
}

func (s *Service) newEnv(ctx context.Context) *env {
	e := &env{ctx: ctx, s: s}
	actx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	e.state, e.stateE = s.d.Agent.SecurityState(actx, &agentv1.SecurityStateRequest{})
	e.no2FA, e.no2FAE = s.d.DB.AdminsWithout2FA(ctx)
	return e
}

func unknown(id string, err error) Result {
	r := Result{ID: id, Status: Unknown}
	if err != nil {
		r.Params = map[string]string{"error": status.Convert(err).Message()}
	}
	return r
}

var order = map[string]int{Crit: 0, Warn: 1, Unknown: 2, Info: 3, OK: 4}

// Check runs every check (admins). Worst first; ties keep the table's order.
func (s *Service) Check(ctx context.Context, p *auth.Principal) ([]Result, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	e := s.newEnv(ctx)
	out := make([]Result, 0, 16)
	for _, c := range s.checks() {
		r := c.run(e)
		r.CanFix = r.CanFix && c.fix != nil && r.Status != OK
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool { return order[out[i].Status] < order[out[j].Status] })
	return out, nil
}

// Fix applies the fix of a check, if it has one that works now, and
// returns the check again (admins). What is set comes from the table, not
// from the caller; the settings service validates, audits and applies it.
func (s *Service) Fix(ctx context.Context, c auth.Client, p *auth.Principal, id string) (Result, error) {
	if err := admin(p); err != nil {
		return Result{}, err
	}
	i := slices.IndexFunc(s.checks(), func(c check) bool { return c.id == id })
	if i < 0 {
		return Result{}, store.ErrNotFound
	}
	chk := s.checks()[i]
	if chk.fix == nil {
		return Result{}, apperr.NewConflict("no_fix", "this check has no fix button: follow its guidance")
	}
	e := s.newEnv(ctx)
	if r := chk.run(e); !r.CanFix || r.Status == OK {
		return Result{}, apperr.NewConflict("no_fix", "there is nothing to fix here, or the fix is not safe now")
	}
	if _, err := s.d.Settings.Update(ctx, c, p, chk.fix); err != nil {
		return Result{}, err
	}
	if err := s.d.Audit.Record(ctx, audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: "advisor.fix", Result: audit.ResultOK,
		TargetType: "advisor_check", TargetID: id, Details: map[string]any{"settings": chk.fix},
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}); err != nil {
		return Result{}, err
	}
	r := chk.run(s.newEnv(ctx))
	r.CanFix = r.CanFix && r.Status != OK
	return r, nil
}

// --- Checks ---

func (e *env) set() Settings { return e.s.d.Settings }

func ok(id string) Result { return Result{ID: id, Status: OK} }

func checkSSHRoot(e *env) Result {
	if e.stateE != nil || !e.state.GetSshKnown() {
		return unknown("ssh_root_login", e.stateE)
	}
	switch e.state.GetSshRootLogin() {
	case "yes":
		// Without a key of root's, "keys only" would lock out an admin who signs in as root with the password.
		return Result{ID: "ssh_root_login", Status: Crit, CanFix: e.state.GetRootHasKeys(), Params: map[string]string{"has_keys": strconv.FormatBool(e.state.GetRootHasKeys())}, Link: "/settings#root"}
	default:
		return ok("ssh_root_login")
	}
}

func checkSSHPassword(e *env) Result {
	if e.stateE != nil || !e.state.GetSshKnown() {
		return unknown("ssh_password", e.stateE)
	}
	if !e.state.GetSshPasswordAuth() {
		return ok("ssh_password")
	}
	return Result{ID: "ssh_password", Status: Warn, Link: "/settings#root"}
}

// checkSSHDrift: what sshd really does differs from what the panel stored
// (a drop-in file or an edit by hand).
func checkSSHDrift(e *env) Result {
	if e.stateE != nil || !e.state.GetSshKnown() {
		return unknown("ssh_drift", e.stateE)
	}
	root := e.set().String(e.ctx, "ssh.root_login")
	pw := e.set().Bool(e.ctx, "ssh.password_auth")
	if root == e.state.GetSshRootLogin() && pw == e.state.GetSshPasswordAuth() {
		return ok("ssh_drift")
	}
	return Result{ID: "ssh_drift", Status: Warn, Params: map[string]string{
		"stored_root": root, "real_root": e.state.GetSshRootLogin(),
		"stored_password": strconv.FormatBool(pw), "real_password": strconv.FormatBool(e.state.GetSshPasswordAuth()),
	}, Link: "/settings#root"}
}

func checkOpenRelay(e *env) Result {
	switch {
	case e.stateE != nil:
		return unknown("open_relay", e.stateE)
	case !e.state.GetPostfixInstalled():
		return Result{ID: "open_relay", Status: Info, Params: map[string]string{"reason": "postfix"}} // no mail server to check
	case !e.state.GetPostfixKnown():
		return unknown("open_relay", nil)
	}
	if open, why := RelayOpen(e.state.GetMyNetworks(), e.state.GetRelayRestrictions(), e.state.GetRecipientRestrictions()); open {
		return Result{ID: "open_relay", Status: Crit, Params: map[string]string{"why": why}, Link: "/email"}
	}
	return ok("open_relay")
}

func checkCompilers(e *env) Result {
	if e.stateE != nil {
		return unknown("compilers", e.stateE)
	}
	if e.state.GetCompilersChecked() == 0 {
		return ok("compilers") // none installed
	}
	open := e.state.GetCompilersOpen()
	if len(open) == 0 {
		return ok("compilers")
	}
	return Result{ID: "compilers", Status: Warn, CanFix: true, Params: map[string]string{
		"count": strconv.Itoa(len(open)), "stored": strconv.FormatBool(e.set().Bool(e.ctx, "security.restrict_compilers")),
	}, Link: "/settings#security"}
}

func checkPHP(e *env) Result {
	if e.stateE != nil {
		return unknown("php_eol", e.stateE)
	}
	var ended, soon, unknownV []string
	for _, v := range e.state.GetPhpVersions() {
		switch PHPSupport(v, e.s.Now()) {
		case SupportEnded:
			ended = append(ended, v)
		case SupportEnding:
			soon = append(soon, v)
		case SupportUnknown:
			unknownV = append(unknownV, v)
		}
	}
	switch {
	case len(ended) > 0:
		return Result{ID: "php_eol", Status: Crit, Params: map[string]string{"versions": strings.Join(ended, ", ")}, Link: "/settings#php"}
	case len(soon) > 0:
		return Result{ID: "php_eol", Status: Warn, Params: map[string]string{"versions": strings.Join(soon, ", "), "soon": "true"}, Link: "/settings#php"}
	case len(unknownV) > 0:
		return Result{ID: "php_eol", Status: Unknown, Params: map[string]string{"versions": strings.Join(unknownV, ", ")}}
	}
	return ok("php_eol")
}

func checkPolicy2FA(e *env) Result {
	if e.set().String(e.ctx, "auth.require_2fa") != "none" {
		return ok("two_factor_policy")
	}
	if e.no2FAE != nil {
		return unknown("two_factor_policy", e.no2FAE)
	}
	// Requiring it for admins who have none yet would leave them with the enrolment page only.
	return Result{ID: "two_factor_policy", Status: Warn, CanFix: len(e.no2FA) == 0, Link: "/settings#panel"}
}

func checkAdmins2FA(e *env) Result {
	if e.no2FAE != nil {
		return unknown("admins_2fa", e.no2FAE)
	}
	if len(e.no2FA) == 0 {
		return ok("admins_2fa")
	}
	return Result{ID: "admins_2fa", Status: Warn, Params: map[string]string{"admins": strings.Join(e.no2FA, ", ")}, Link: "/account/security#twofa"}
}

func checkPasswordLength(e *env) Result {
	n := e.set().Int(e.ctx, "security.password_min_length")
	if n >= 12 {
		return ok("password_length")
	}
	return Result{ID: "password_length", Status: Warn, CanFix: true, Params: map[string]string{"length": strconv.Itoa(n)}, Link: "/settings#security"}
}

func checkOSUpdates(e *env) Result {
	if e.set().Bool(e.ctx, "updates.os_auto") {
		return ok("os_updates")
	}
	return Result{ID: "os_updates", Status: Warn, CanFix: true, Link: "/settings#updates"}
}

func checkProcessLimit(e *env) Result {
	if e.set().Int(e.ctx, "security.max_processes") > 0 {
		return ok("process_limit")
	}
	return Result{ID: "process_limit", Status: Warn, CanFix: true, Link: "/settings#security"}
}

func checkFirewall(e *env) Result {
	if e.s.d.FirewallOn == nil {
		return unknown("firewall", nil)
	}
	on, err := e.s.d.FirewallOn(e.ctx)
	switch {
	case err != nil:
		return unknown("firewall", err)
	case on:
		return ok("firewall")
	}
	return Result{ID: "firewall", Status: Warn, Link: "/firewall"}
}

func checkBackups(e *env) Result {
	if e.s.d.BackupScheduled == nil {
		return unknown("backups", nil)
	}
	on, err := e.s.d.BackupScheduled(e.ctx)
	switch {
	case err != nil:
		return unknown("backups", err)
	case on:
		return ok("backups")
	}
	return Result{ID: "backups", Status: Warn, Link: "/backups"}
}

func checkWAF(e *env) Result {
	if e.set().String(e.ctx, "web.waf_default") != "off" {
		return ok("waf")
	}
	return Result{ID: "waf", Status: Info, CanFix: true, Link: "/waf"}
}

func checkMalware(e *env) Result {
	if e.set().String(e.ctx, "security.malware_scan") != "off" {
		return ok("malware")
	}
	return Result{ID: "malware", Status: Info, Link: "/malware"}
}

func checkApps(e *env) Result {
	if e.s.d.OutdatedApps == nil {
		return unknown("apps_outdated", nil)
	}
	n, err := e.s.d.OutdatedApps(e.ctx)
	switch {
	case err != nil:
		return unknown("apps_outdated", err)
	case n == 0:
		return ok("apps_outdated")
	}
	return Result{ID: "apps_outdated", Status: Warn, Params: map[string]string{"count": strconv.Itoa(n)}, Link: "/installer"}
}
