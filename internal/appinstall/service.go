// Package appinstall is the app installer (USR-APP-01, ADR-0060): apps from
// XCP's reviewed recipes, installed into an empty folder of a domain with a
// database of their own, updated and removed again.
package appinstall

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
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
		v.Name, v.Latest, v.CanUpdate = r.Name, r.Version, r.CanUpdate
		if r.AdminPath != "" {
			v.AdminURL = strings.TrimSuffix(i.URL, "/") + r.AdminPath
		}
	}
	return v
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
		out = append(out, s.view(i, name))
	}
	return out, nil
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
			out = append(out, AccountInstall{Install: s.view(i, ""), AccountID: a.id, Username: a.user})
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
	if !phpAtLeast(a.PHPVersion, r.PHPMin) {
		return Install{}, apperr.NewConflict("php_too_old", r.Name+" needs PHP "+r.PHPMin+" or newer: the account uses PHP "+a.PHPVersion)
	}
	if err := s.needExtensions(ctx, a.PHPVersion, r); err != nil {
		return Install{}, err
	}
	if r.Database == "mysql" && a.DBServerID != "" {
		return Install{}, apperr.NewConflict("needs_local_database", r.Name+" connects to its database as localhost: move the account's databases to this server's own MariaDB first")
	}
	d, err := s.db.DomainByID(ctx, in.DomainID)
	if err != nil || d.AccountID != a.ID {
		return Install{}, badField("domain_id", "not a domain of this account")
	}
	if d.Kind == store.DomainAlias || strings.HasPrefix(d.Name, "*.") {
		return Install{}, badField("domain_id", "an alias or wildcard domain shows another's folder; use that domain")
	}
	sub, err := cleanSubPath(in.Path)
	if err != nil {
		return Install{}, badField("path", err.Error())
	}
	values, field, err := r.checkInputs(in.Inputs)
	if err != nil {
		return Install{}, badField("inputs."+field, err.Error())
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
	values["rand.a"], values["rand.b"] = randomString(32), randomString(32)
	i := &store.AppInstall{ID: ids.New(), AccountID: a.ID, DomainID: d.ID, Recipe: r.ID, Folder: folder, URL: values["url"], Status: store.InstallInstalling}
	if others, err := store.ListAppInstalls(ctx, s.db.R, a.ID); err == nil {
		for _, o := range others {
			if o.Folder == folder || strings.HasPrefix(folder, o.Folder+"/") || strings.HasPrefix(o.Folder, folder+"/") {
				return Install{}, apperr.NewConflict("folder_taken", "~/"+o.Folder+" has an app already")
			}
		}
	}
	if r.Database == "mysql" {
		name := r.ID[:min(len(r.ID), 2)] + randomString(5)
		pw := randomString(24)
		wz, err := s.dbs.Wizard(ctx, c, p, a.ID, databases.WizardInput{Database: name, User: name, Password: pw})
		if err != nil {
			return Install{}, err
		}
		i.DatabaseID, i.DBUserID = wz.Database.ID, wz.User.ID
		values["db.name"], values["db.user"], values["db.password"] = wz.Database.Name, wz.User.Name, pw
	}
	steps, err := json.Marshal(fill(r.Install, values))
	if err != nil {
		return Install{}, err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.InsertAppInstall(ctx, tx, i); errors.Is(err, store.ErrConflict) {
			return apperr.NewConflict("folder_taken", "~/"+folder+" has an app already")
		} else if err != nil {
			return err
		}
		// The account's lock key: after the database is made.
		jobID, err = s.jobs.EnqueueTx(ctx, tx, JobInstall, stepsPayload{InstallID: i.ID, StepsEnc: s.box.Seal(steps, stepsAD(i.ID))}, jobs.EnqueueOptions{
			AccountID: a.ID, LockKey: "account:" + a.ID, MaxAttempts: 1, CreatedBy: p.Login.ID,
		})
		if err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "app.install", a.ID, i.ID, map[string]any{"recipe": r.ID, "version": r.Version, "folder": folder}))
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
