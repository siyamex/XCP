// Package appinstall is the app installer (USR-APP-01, ADR-0060): apps from
// XCP's reviewed recipes, installed into an empty folder of a domain with a
// database of their own, updated and removed again.
package appinstall

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/databases"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// FeatureApps is the feature-list entry of the installer.
const FeatureApps = "apps"

// Jobs.
const (
	JobInstall = "appinstall.install"
	JobUpdate  = "appinstall.update"
	JobRemove  = "appinstall.remove"
	JobClone   = "appinstall.clone"
	JobPush    = "appinstall.push"
)

// Databases is what the installer needs of the databases service.
type Databases interface {
	Wizard(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in databases.WizardInput) (databases.WizardResult, error)
	DeleteDatabase(ctx context.Context, c auth.Client, p *auth.Principal, id string) (string, error)
	DeleteUser(ctx context.Context, c auth.Client, p *auth.Principal, id string) (string, error)
}

// Service is the app installer.
type Service struct {
	db      *store.DB
	audit   *audit.Recorder
	plans   *plans.Service
	jobs    *jobs.Queue
	agent   agentrpc.Client
	box     *secretbox.Box
	dbs     Databases
	recipes []*Recipe
	backup  func(ctx context.Context, c auth.Client, p *auth.Principal, accountID string) (string, error)
	cron    CronJobs
	sites   Sites
	// defaultPHP is the PHP of accounts that chose none; "" is the newest installed.
	defaultPHP func(ctx context.Context) (version string, uploadMB int)
}

// CronJobs makes and removes the cron job an app needs (ADR-0187); actorID is the login that asked for the install or removal.
type CronJobs interface {
	ForApp(ctx context.Context, actorID, accountID, schedule, command string) (string, error)
	RemoveForApp(ctx context.Context, actorID, id string) error
}

// Sites writes an account's sites to the web server again.
type Sites interface {
	EnqueueSite(ctx context.Context, tx *sql.Tx, createdBy, accountID string) (string, error)
}

// UseSites lets an install at the root of a domain switch the domain to https (ADR-0256).
func (s *Service) UseSites(d Sites) { s.sites = d }

// UseCron sets the account cron jobs the installer adds to; without it no app gets a cron job.
func (s *Service) UseCron(c CronJobs) { s.cron = c }

// UseDefaultPHP sets where the server's default PHP version comes from.
func (s *Service) UseDefaultPHP(f func(ctx context.Context) (version string, uploadMB int)) {
	s.defaultPHP = f
}

// UseBackup sets how a backup of an account's files and databases is started before an update; it returns the backup's id.
func (s *Service) UseBackup(f func(ctx context.Context, c auth.Client, p *auth.Principal, accountID string) (string, error)) {
	s.backup = f
}

// NewService returns the installer; the recipes are checked here.
func NewService(db *store.DB, rec *audit.Recorder, pl *plans.Service, q *jobs.Queue, ag agentrpc.Client, box *secretbox.Box, dbs Databases) (*Service, error) {
	rs, err := LoadRecipes()
	if err != nil {
		return nil, err
	}
	rs, bad := AddDropIns(rs, DropInDir)
	for _, e := range bad {
		slog.Warn("recipe skipped", "error", e)
	}
	return &Service{db: db, audit: rec, plans: pl, jobs: q, agent: ag, box: box, dbs: dbs, recipes: rs}, nil
}

// RegisterJobs adds the job handlers.
func (s *Service) RegisterJobs(w *jobs.Worker) {
	w.Register(JobInstall, 2, s.installJob)
	w.Register(JobUpdate, 2, s.updateJob)
	w.Register(JobRemove, 2, s.removeJob)
	w.Register(JobClone, 2, s.cloneJob)
	w.Register(JobPush, 2, s.pushJob)
}

// Install is an install as the panel shows it.
type Install struct {
	ID        string    `json:"id"`
	Recipe    string    `json:"recipe"`
	Name      string    `json:"name"`
	Version   string    `json:"version"`
	Latest    string    `json:"latest"` // the recipe's version
	Folder    string    `json:"folder"`
	URL       string    `json:"url"`
	AdminURL  string    `json:"admin_url,omitempty"`
	Database  string    `json:"database"`
	Status    string    `json:"status"`
	Detail    string    `json:"detail"`
	CanUpdate bool      `json:"can_update"`
	CanClone  bool      `json:"can_clone"`
	PushTo    string    `json:"push_to,omitempty"` // a copy that can be pushed back: the address of the original
	CreatedAt time.Time `json:"created_at"`
	JobID     string    `json:"job_id,omitempty"`
}

// InstallInput installs an app.
type InstallInput struct {
	Recipe   string            `json:"recipe"`
	DomainID string            `json:"domain_id"`
	Path     string            `json:"path"` // below the domain's folder; "" = the folder itself
	Inputs   map[string]string `json:"inputs"`
}

func event(c auth.Client, p *auth.Principal, action, accountID, id string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "app_install", TargetID: id, AccountID: accountID, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

func badField(field, msg string) error {
	return &validate.Error{Field: field, Code: validate.CodeFormat, Message: msg}
}

// Catalog returns the recipes.
func (s *Service) Catalog() []*Recipe { return s.recipes }

func (s *Service) recipe(id string) *Recipe {
	for _, r := range s.recipes {
		if r.ID == id {
			return r
		}
	}
	return nil
}

func (s *Service) access(ctx context.Context, p *auth.Principal, accountID string) (*store.Account, error) {
	if p == nil {
		return nil, apperr.ErrForbidden
	}
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	_, features, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
	if err != nil {
		return nil, err
	}
	switch p.Login.Role {
	case store.RoleAdmin:
		if a.OwnerID != "" {
			return nil, store.ErrNotFound
		}
	case store.RoleReseller: // their own customers, as the admin has the rest (ADR-0174)
		if a.OwnerID != p.Login.ID {
			return nil, store.ErrNotFound
		}
	case store.RoleUser:
		if p.Login.AccountID != a.ID {
			return nil, store.ErrNotFound
		}
		has := false
		for _, f := range features {
			has = has || f == FeatureApps
		}
		if !has {
			return nil, apperr.ErrForbidden
		}
	default:
		return nil, apperr.ErrForbidden
	}
	return a, nil
}

func (s *Service) view(i store.AppInstall, dbName string) Install {
	v := Install{
		ID: i.ID, Recipe: i.Recipe, Version: i.Version, Folder: i.Folder, URL: i.URL, Database: dbName,
		Status: i.Status, Detail: i.Detail, CreatedAt: i.CreatedAt,
	}
	if r := s.recipe(i.Recipe); r != nil {
		v.Name, v.Latest, v.CanUpdate, v.CanClone = r.Name, r.Version, r.CanUpdate, r.Cloneable
		if r.AdminPath != "" {
			v.AdminURL = strings.TrimSuffix(i.URL, "/") + r.AdminPath
		}
	}
	return v
}

// secured shows an app installed before its domain had a certificate at its https address, and its admin link with it (ADR-0188). The
// stored address stays the one the app was set up with: a copy replaces that one in the app's own data.
func (s *Service) secured(ctx context.Context, i store.AppInstall) store.AppInstall {
	if rest, ok := strings.CutPrefix(i.URL, "http://"); ok && i.DomainID != "" {
		if _, err := s.db.DomainCertificate(ctx, i.DomainID); err == nil {
			i.URL = "https://" + rest
		}
	}
	return i
}

// List returns an account's installs.
func (s *Service) List(ctx context.Context, p *auth.Principal, accountID string) ([]Install, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	is, err := store.ListAppInstalls(ctx, s.db.R, a.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Install, 0, len(is))
	for _, i := range is {
		name := ""
		if i.DatabaseID != "" {
			if d, err := s.db.DatabaseByID(ctx, i.DatabaseID); err == nil {
				name = d.Name
			}
		}
		v := s.view(s.secured(ctx, i), name)
		if o := slices.IndexFunc(is, func(o store.AppInstall) bool { return o.ID == i.CloneOf }); o >= 0 && s.pushable(i.Recipe) {
			v.PushTo = s.secured(ctx, is[o]).URL
		}
		out = append(out, v)
	}
	return out, nil
}

// Outdated counts the working installs on the server whose recipe has a newer version and can update them (ADR-0188).
func (s *Service) Outdated(ctx context.Context) (int, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT recipe, version FROM app_installs WHERE status = ?`, store.InstallOK)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var id, version string
		if err := rows.Scan(&id, &version); err != nil {
			return 0, err
		}
		if r := s.recipe(id); r != nil && r.CanUpdate && older(version, r.Version) {
			n++
		}
	}
	return n, rows.Err()
}

// AccountInstall is an install with the account it is in.
type AccountInstall struct {
	Install
	AccountID string `json:"account_id"`
	Username  string `json:"username"`
}

// All lists the installs in every account the admin or reseller manages: the admin's own accounts, or the reseller's customers.
func (s *Service) All(ctx context.Context, p *auth.Principal) ([]AccountInstall, error) {
	if p == nil || (p.Login.Role != store.RoleAdmin && p.Login.Role != store.RoleReseller) {
		return nil, apperr.ErrForbidden
	}
	owner := ""
	if p.Login.Role == store.RoleReseller {
		owner = p.Login.ID
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT id, username FROM accounts WHERE COALESCE(owner_id, '') = ? ORDER BY username`, owner)
	if err != nil {
		return nil, err
	}
	type acct struct{ id, user string }
	var accts []acct
	for rows.Next() {
		var a acct
		if err := rows.Scan(&a.id, &a.user); err != nil {
			rows.Close()
			return nil, err
		}
		accts = append(accts, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []AccountInstall{}
	for _, a := range accts {
		is, err := store.ListAppInstalls(ctx, s.db.R, a.id)
		if err != nil {
			return nil, err
		}
		for _, i := range is {
			out = append(out, AccountInstall{Install: s.view(s.secured(ctx, i), ""), AccountID: a.id, Username: a.user})
		}
	}
	return out, nil
}

// cleanSubPath checks the folder below the domain's.
func cleanSubPath(p string) (string, error) {
	p = strings.Trim(strings.TrimSpace(p), "/")
	if p == "" {
		return "", nil
	}
	if path.Clean(p) != p || strings.HasPrefix(p, "..") || strings.Contains(p, "/../") || strings.HasPrefix(p, ".") {
		return "", errors.New("a folder like blog or shop/wp")
	}
	return p, nil
}

const nameAlphabet = "abcdefghijkmnpqrstuvwxyz23456789"

func randomString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = nameAlphabet[int(b[i])%len(nameAlphabet)]
	}
	return string(b)
}

// stepsPayload is a job's filled-in steps, encrypted: they hold passwords.
type stepsPayload struct {
	InstallID string `json:"install_id"`
	StepsEnc  []byte `json:"steps_enc,omitempty"`
	BackupID  string `json:"backup_id,omitempty"` // an update waits for this backup and runs only if it worked
	CloneOf   string `json:"clone_of,omitempty"`  // a clone: the install copied, and its database and the new one
	FromDB    string `json:"from_db,omitempty"`
	ToDB      string `json:"to_db,omitempty"`
}

func stepsAD(id string) []byte { return []byte("xcp app install steps " + id) }

// Install installs an app from a recipe into an empty folder of a domain,
// with a new database when the recipe needs one.
func (s *Service) Install(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in InstallInput) (Install, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return Install{}, err
	}
	if a.Status != store.AccountActive {
		return Install{}, apperr.NewConflict("bad_status", "not possible while the account is "+a.Status)
	}
	r := s.recipe(in.Recipe)
	if r == nil {
		return Install{}, badField("recipe", "no such app")
	}
	php := a.PHPVersion
	if php == "" && s.defaultPHP != nil {
		php, _ = s.defaultPHP(ctx)
	}
	if !phpAtLeast(php, r.PHPMin) {
		return Install{}, apperr.NewConflict("php_too_old", r.Name+" needs PHP "+r.PHPMin+" or newer: the account uses PHP "+php)
	}
	if err := s.needExtensions(ctx, php, r); err != nil {
		return Install{}, err
	}
	if r.Database == "mysql" && a.DBServerID != "" {
		return Install{}, apperr.NewConflict("needs_local_database", r.Name+" connects to its database as localhost: move the account's databases to this server's own MariaDB first")
	}
	values, field, err := r.checkInputs(in.Inputs)
	if err != nil {
		return Install{}, badField("inputs."+field, err.Error())
	}
	i, err := s.place(ctx, a, in.DomainID, in.Path, values)
	if err != nil {
		return Install{}, err
	}
	i.Recipe = r.ID
	values["rand.a"], values["rand.b"] = randomString(32), randomString(32)
	return s.start(ctx, c, p, a, r, i, r.Install, values, JobInstall, stepsPayload{},
		map[string]any{"recipe": r.ID, "version": r.Version, "folder": i.Folder})
}

// CanAutoInstall tells whether a package may name the app to install on new accounts (ADR-0189).
func (s *Service) CanAutoInstall(id string) bool {
	r := s.recipe(id)
	return r != nil && r.AutoInstall
}

// AutoInstall installs the app the account's package names on its primary domain, once, when the account is first active (ADR-0189). It
// installs as the account's own login, so the account needs the apps feature and room for a database like any install; secrets are
// made at random and the email is the account's. The result is "" when the package names no app.
func (s *Service) AutoInstall(ctx context.Context, a *store.Account) (string, error) {
	lim, _, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
	if err != nil || lim.AutoApp == "" {
		return "", err
	}
	r := s.recipe(lim.AutoApp)
	if r == nil || !r.AutoInstall {
		return "", fmt.Errorf("the package names %q, which the installer cannot set up on its own", lim.AutoApp)
	}
	l, err := s.db.AccountLogin(ctx, a.ID)
	if err != nil {
		return "", err
	}
	ds, err := s.db.ListDomains(ctx, a.ID)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(ds, func(d store.Domain) bool { return d.Kind == store.DomainPrimary })
	if i < 0 {
		return "", errors.New("the account has no primary domain")
	}
	in := map[string]string{}
	for _, x := range r.Inputs {
		switch {
		case x.Secret:
			in[x.Name] = randomString(24)
		case x.Pattern == "email":
			in[x.Name] = cmp.Or(a.Email, "admin@"+a.PrimaryDomain)
		}
	}
	v, err := s.Install(ctx, auth.Client{}, &auth.Principal{Login: l, Session: &store.Session{}}, a.ID, InstallInput{Recipe: r.ID, DomainID: ds[i].ID, Inputs: in})
	return v.ID, err
}

// place checks the domain and folder an app goes into, and fills its address into values (url, origin, urlpath).
func (s *Service) place(ctx context.Context, a *store.Account, domainID, subPath string, values map[string]string) (*store.AppInstall, error) {
	d, err := s.db.DomainByID(ctx, domainID)
	if err != nil || d.AccountID != a.ID {
		return nil, badField("domain_id", "not a domain of this account")
	}
	if d.Kind == store.DomainAlias || strings.HasPrefix(d.Name, "*.") {
		return nil, badField("domain_id", "an alias or wildcard domain shows another's folder; use that domain")
	}
	sub, err := cleanSubPath(subPath)
	if err != nil {
		return nil, badField("path", err.Error())
	}
	folder := strings.Trim(path.Join(d.DocRoot, sub), "/")
	scheme := "http"
	if _, err := s.db.DomainCertificate(ctx, d.ID); err == nil {
		scheme = "https"
	}
	values["url"] = scheme + "://" + strings.TrimSuffix(d.Name+"/"+sub, "/")
	values["origin"] = scheme + "://" + d.Name
	if sub != "" {
		values["urlpath"] = "/" + sub
	}
	if others, err := store.ListAppInstalls(ctx, s.db.R, a.ID); err == nil {
		for _, o := range others {
			if o.Folder == folder || strings.HasPrefix(folder, o.Folder+"/") || strings.HasPrefix(o.Folder, folder+"/") {
				return nil, apperr.NewConflict("folder_taken", "~/"+o.Folder+" has an app already")
			}
		}
	}
	return &store.AppInstall{ID: ids.New(), AccountID: a.ID, DomainID: d.ID, Folder: folder, URL: values["url"], Status: store.InstallInstalling}, nil
}

// start makes the install's database when the recipe needs one, records the install and queues its job with the filled-in steps.
func (s *Service) start(ctx context.Context, c auth.Client, p *auth.Principal, a *store.Account, r *Recipe, i *store.AppInstall,
	steps []Step, values map[string]string, job string, pl stepsPayload, details map[string]any,
) (Install, error) {
	if r.Database == "mysql" {
		name := r.ID[:min(len(r.ID), 2)] + randomString(5)
		pw := randomString(24)
		wz, err := s.dbs.Wizard(ctx, c, p, a.ID, databases.WizardInput{Database: name, User: name, Password: pw})
		if err != nil {
			return Install{}, err
		}
		i.DatabaseID, i.DBUserID = wz.Database.ID, wz.User.ID
		values["db.name"], values["db.user"], values["db.password"] = wz.Database.Name, wz.User.Name, pw
		pl.ToDB = wz.Database.Name
	}
	raw, err := json.Marshal(fill(steps, values))
	if err != nil {
		return Install{}, err
	}
	pl.InstallID, pl.StepsEnc = i.ID, s.box.Seal(raw, stepsAD(i.ID))
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.InsertAppInstall(ctx, tx, i); errors.Is(err, store.ErrConflict) {
			return apperr.NewConflict("folder_taken", "~/"+i.Folder+" has an app already")
		} else if err != nil {
			return err
		}
		// The account's lock key: after the database is made.
		jobID, err = s.jobs.EnqueueTx(ctx, tx, job, pl, jobs.EnqueueOptions{
			AccountID: a.ID, LockKey: "account:" + a.ID, MaxAttempts: 1, CreatedBy: p.Login.ID,
		})
		if err != nil {
			return err
		}
		action := "app.install"
		if job == JobClone {
			action = "app.clone"
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, action, a.ID, i.ID, details))
	})
	if err != nil {
		if i.DatabaseID != "" { // do not leave the database behind
			_, _ = s.dbs.DeleteDatabase(ctx, c, p, i.DatabaseID)
			_, _ = s.dbs.DeleteUser(ctx, c, p, i.DBUserID)
		}
		return Install{}, err
	}
	v := s.view(*i, values["db.name"])
	v.JobID = jobID
	return v, nil
}

// CloneInput copies an install to an empty folder of a domain of the same account.
type CloneInput struct {
	DomainID string `json:"domain_id"`
	Path     string `json:"path"`
}

// Clone copies an install (ADR-0180): its files to the new folder, its database into a new one, then the recipe's clone steps point the copy
// at its own database and address. The original is not changed.
func (s *Service) Clone(ctx context.Context, c auth.Client, p *auth.Principal, id string, in CloneInput) (Install, error) {
	src, a, err := s.own(ctx, p, id)
	if err != nil {
		return Install{}, err
	}
	r := s.recipe(src.Recipe)
	if r == nil || !r.Cloneable {
		return Install{}, apperr.NewConflict("no_clone", "this app cannot be copied")
	}
	if src.Status != store.InstallOK {
		return Install{}, apperr.NewConflict("busy", "only a working install is copied")
	}
	pl := stepsPayload{CloneOf: src.ID}
	if r.Database == "mysql" {
		if a.DBServerID != "" {
			return Install{}, apperr.NewConflict("needs_local_database", r.Name+" connects to its database as localhost: move the account's databases to this server's own MariaDB first")
		}
		d, err := s.db.DatabaseByID(ctx, src.DatabaseID)
		if err != nil {
			return Install{}, apperr.NewConflict("no_database", "the install's database is gone")
		}
		pl.FromDB = d.Name
	}
	values := map[string]string{"from.url": src.URL}
	i, err := s.place(ctx, a, in.DomainID, in.Path, values)
	if err != nil {
		return Install{}, err
	}
	i.Recipe, i.Version, i.CloneOf = r.ID, src.Version, src.ID
	return s.start(ctx, c, p, a, r, i, r.Clone, values, JobClone, pl,
		map[string]any{"recipe": r.ID, "from": src.Folder, "folder": i.Folder})
}

func (s *Service) pushable(recipe string) bool {
	r := s.recipe(recipe)
	return r != nil && len(r.Address) > 0
}

// PushInput says what goes from a copy back to the original besides the files.
type PushInput struct {
	Database bool `json:"database"` // replaces the original's database: what was written there since the copy is lost
	Backup   bool `json:"backup"`   // back up the account first, and push only if that worked
}

// Push brings a copy's files, and its database when asked, back to the install it was copied from (ADR-0251).
func (s *Service) Push(ctx context.Context, c auth.Client, p *auth.Principal, id string, in PushInput) (string, error) {
	i, a, err := s.own(ctx, p, id)
	if err != nil {
		return "", err
	}
	if i.CloneOf == "" || !s.pushable(i.Recipe) {
		return "", apperr.NewConflict("no_push", "only a copy made here can be pushed back")
	}
	live, err := store.AppInstallByID(ctx, s.db.R, i.CloneOf)
	if errors.Is(err, store.ErrNotFound) {
		return "", apperr.NewConflict("no_push", "the app this copy was made from is gone")
	} else if err != nil {
		return "", err
	}
	if live.AccountID != a.ID {
		return "", apperr.NewConflict("no_push", "the app this copy was made from is in another account")
	}
	if i.Status != store.InstallOK || live.Status == store.InstallInstalling || live.Status == store.InstallRemoving {
		return "", apperr.NewConflict("busy", "the copy must be working and the original not be busy")
	}
	pl := stepsPayload{InstallID: i.ID}
	if in.Database {
		from, ferr := s.db.DatabaseByID(ctx, i.DatabaseID)
		to, terr := s.db.DatabaseByID(ctx, live.DatabaseID)
		if ferr != nil || terr != nil || a.DBServerID != "" {
			return "", apperr.NewConflict("no_database", "the database of the copy or of the original is not on this server any more")
		}
		pl.FromDB, pl.ToDB = from.Name, to.Name
	}
	if in.Backup {
		if s.backup == nil {
			return "", apperr.NewConflict("no_backup", "backups are not available here")
		}
		if pl.BackupID, err = s.backup(ctx, c, p, a.ID); err != nil {
			return "", err
		}
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		var err error
		jobID, err = s.jobs.EnqueueTx(ctx, tx, JobPush, pl, jobs.EnqueueOptions{
			AccountID: a.ID, LockKey: "account:" + a.ID, MaxAttempts: 1, CreatedBy: p.Login.ID, // the backup job holds the lock key too: the push runs after it
		})
		if err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "app.push", a.ID, live.ID, map[string]any{"recipe": i.Recipe, "from": i.Folder, "folder": live.Folder, "database": in.Database, "backup": pl.BackupID}))
	})
	return jobID, err
}

func (s *Service) own(ctx context.Context, p *auth.Principal, id string) (*store.AppInstall, *store.Account, error) {
	i, err := store.AppInstallByID(ctx, s.db.R, id)
	if err != nil {
		return nil, nil, err
	}
	a, err := s.access(ctx, p, i.AccountID)
	if err != nil {
		return nil, nil, err
	}
	if a.Status != store.AccountActive {
		return nil, nil, apperr.NewConflict("bad_status", "not possible while the account is "+a.Status)
	}
	return i, a, nil
}

// Update runs the recipe's update steps.
// With backup, the account's files and databases are backed up first; the update runs after it, and only if it worked.
func (s *Service) Update(ctx context.Context, c auth.Client, p *auth.Principal, id string, backup bool) (string, error) {
	i, a, err := s.own(ctx, p, id)
	if err != nil {
		return "", err
	}
	r := s.recipe(i.Recipe)
	if r == nil || !r.CanUpdate {
		return "", apperr.NewConflict("no_update", "this app updates itself")
	}
	if i.Status == store.InstallInstalling || i.Status == store.InstallRemoving {
		return "", apperr.NewConflict("busy", "the app is being "+i.Status)
	}
	var backupID string
	if backup {
		if s.backup == nil {
			return "", apperr.NewConflict("no_backup", "backups are not available here")
		}
		if backupID, err = s.backup(ctx, c, p, a.ID); err != nil {
			return "", err
		}
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		var err error
		// The account's lock key: the backup job holds it too, so the update runs after it.
		jobID, err = s.jobs.EnqueueTx(ctx, tx, JobUpdate, stepsPayload{InstallID: i.ID, BackupID: backupID}, jobs.EnqueueOptions{
			AccountID: a.ID, LockKey: "account:" + a.ID, MaxAttempts: 1, CreatedBy: p.Login.ID,
		})
		if err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "app.update", a.ID, i.ID, map[string]any{"recipe": i.Recipe, "from": i.Version, "backup": backupID}))
	})
	return jobID, err
}

// Remove deletes an app: its folder is emptied, its database and database
// user are deleted.
func (s *Service) Remove(ctx context.Context, c auth.Client, p *auth.Principal, id string) (string, error) {
	i, a, err := s.own(ctx, p, id)
	if err != nil {
		return "", err
	}
	if i.Status == store.InstallRemoving {
		return "", apperr.NewConflict("busy", "the app is being removed")
	}
	if i.CronID != "" && s.cron != nil {
		if err := s.cron.RemoveForApp(ctx, p.Login.ID, i.CronID); err != nil {
			return "", err
		}
	}
	if i.DatabaseID != "" {
		if _, err := s.dbs.DeleteDatabase(ctx, c, p, i.DatabaseID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return "", err
		}
	}
	if i.DBUserID != "" {
		if _, err := s.dbs.DeleteUser(ctx, c, p, i.DBUserID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return "", err
		}
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetAppInstallStatus(ctx, tx, i.ID, store.InstallRemoving, "", ""); err != nil {
			return err
		}
		var err error
		jobID, err = s.jobs.EnqueueTx(ctx, tx, JobRemove, stepsPayload{InstallID: i.ID}, jobs.EnqueueOptions{
			AccountID: a.ID, LockKey: "account:" + a.ID, MaxAttempts: 2, CreatedBy: p.Login.ID,
		})
		if err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "app.remove", a.ID, i.ID, map[string]any{"recipe": i.Recipe, "folder": i.Folder}))
	})
	return jobID, err
}

// needExtensions refuses an app when the server's PHP, for the account's version, has not loaded an extension the app needs. It asks the controller's PHP
// (shortcut: an account on another node is judged by this server's PHP; nodes get the same packages from the installer, and an app that then lacks one fails
// in its own check, not silently).
func (s *Service) needExtensions(ctx context.Context, version string, r *Recipe) error {
	if len(r.PHPExt) == 0 {
		return nil
	}
	res, err := s.agent.PHPExtensionList(ctx, &agentv1.PHPExtensionListRequest{})
	if err != nil {
		return err
	}
	var set *agentv1.PHPExtensionSet
	for _, v := range res.GetVersions() {
		if v.GetVersion() == version || set == nil {
			set = v
		}
	}
	var missing, installed []string
	for _, e := range r.PHPExt {
		switch {
		case set != nil && slices.Contains(set.GetEnabled(), e):
		case set != nil && slices.Contains(set.GetAvailable(), e):
			installed = append(installed, e)
		default:
			missing = append(missing, e)
		}
	}
	switch {
	case len(missing) > 0:
		return apperr.NewConflict("php_extension_missing", r.Name+" needs the PHP extension "+strings.Join(missing, ", ")+", which is not installed on this server (the administrator can install it, for example the package php-"+missing[0]+")")
	case len(installed) > 0:
		return apperr.NewConflict("php_extension_off", r.Name+" needs the PHP extension "+strings.Join(installed, ", ")+": it is installed but switched off; switch it on under PHP extensions")
	}
	return nil
}
