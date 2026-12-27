// Package importer imports accounts from other panels' backups (ADM-MIG-01,
// 02, 05; ADR-0062): the admin inspects a cPanel or DirectAdmin backup, then one job makes the
// account with its domains, databases, mail and cron jobs through the usual
// services, and the agent unpacks the home and loads the dumps. Every step
// and every thing that did not come over is recorded.
package importer

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/accounts"
	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/cronjobs"
	"github.com/siyamex/XCP/internal/databases"
	"github.com/siyamex/XCP/internal/domains"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/mail"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Jobs.
const (
	JobInspect = "import.inspect"
	JobImport  = "import.cpanel"  // either panel; the name stays for queued jobs
	JobRestore = "import.restore" // unpack the home and load the dumps, under the account's lock
)

// The services an import uses.
type (
	// Accounts makes the account.
	Accounts interface {
		Create(ctx context.Context, c auth.Client, p *auth.Principal, in accounts.CreateInput) (accounts.Account, error)
	}
	// Domains makes its domains.
	Domains interface {
		Add(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in domains.AddInput) (domains.Domain, error)
		Update(ctx context.Context, c auth.Client, p *auth.Principal, id string, in domains.UpdateInput) (domains.Domain, error)
	}
	// Databases makes its databases and users.
	Databases interface {
		CreateDatabase(ctx context.Context, c auth.Client, p *auth.Principal, accountID, engine, name string) (databases.Database, error)
		CreateUser(ctx context.Context, c auth.Client, p *auth.Principal, accountID, engine, name, password string) (databases.User, error)
		ImportUser(ctx context.Context, c auth.Client, p *auth.Principal, accountID, name, nativeHash string) (databases.User, error)
		SetGrant(ctx context.Context, c auth.Client, p *auth.Principal, userID, databaseID string, in databases.GrantInput) (string, error)
	}
	// Mail makes its mailboxes and forwarders.
	Mail interface {
		CreateMailbox(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in mail.MailboxInput) (mail.Mailbox, error)
		CreateForwarder(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in mail.ForwarderInput) (mail.Forwarder, error)
	}
	// Cron makes its cron jobs.
	Cron interface {
		Create(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in cronjobs.Input) (cronjobs.Job, error)
	}
)

// Services are what an import makes things with.
type Services struct {
	Accounts  Accounts
	Domains   Domains
	Databases Databases
	Mail      Mail
	Cron      Cron
}

// Service imports accounts.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	jobs  *jobs.Queue
	agent agentrpc.Client
	box   *secretbox.Box
	svc   Services
	// Wait is how long an import waits for the account's jobs; tests shorten Poll.
	Wait, Poll time.Duration
}

// NewService returns the importer.
func NewService(db *store.DB, rec *audit.Recorder, q *jobs.Queue, ag agentrpc.Client, box *secretbox.Box, svc Services) *Service {
	return &Service{db: db, audit: rec, jobs: q, agent: ag, box: box, svc: svc, Wait: 30 * time.Minute, Poll: time.Second}
}

// RegisterJobs adds the job handlers.
func (s *Service) RegisterJobs(w *jobs.Worker) {
	w.Register(JobInspect, 2, s.inspectJob)
	w.Register(JobImport, 1, s.importJob)
	w.Register(JobRestore, 1, s.restoreJob)
	w.Register(JobFetch, 2, s.fetchJob)
}

func admin(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return apperr.ErrForbidden
	}
	return nil
}

// File is a backup in the import folder.
type File struct {
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

// Files lists the backups waiting in the import folder.
func (s *Service) Files(ctx context.Context, p *auth.Principal) ([]File, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	r, err := s.agent.ImportFiles(ctx, &agentv1.ImportFilesRequest{})
	if err != nil {
		return nil, err
	}
	out := []File{}
	for _, f := range r.GetFiles() {
		out = append(out, File{Name: f.GetName(), Size: f.GetSize(), Modified: time.Unix(f.GetModified(), 0).UTC()})
	}
	slices.SortFunc(out, func(a, b File) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

type inspectPayload struct {
	File string `json:"file"`
}

// Inspect queues reading a backup; the job's result is what it holds.
func (s *Service) Inspect(ctx context.Context, p *auth.Principal, file string) (string, error) {
	if err := admin(p); err != nil {
		return "", err
	}
	if err := agent.CheckImportFile(file); err != nil {
		return "", &validate.Error{Field: "file", Code: validate.CodeFormat, Message: "a .tar.gz file of the import folder"}
	}
	return s.jobs.Enqueue(ctx, JobInspect, inspectPayload{File: file}, jobs.EnqueueOptions{MaxAttempts: 1, CreatedBy: p.Login.ID})
}

// Manifest is a backup's content as the panel shows it.
type Manifest struct {
	Source     string           `json:"source"` // cpanel, directadmin, hestia or cyberpanel
	User       string           `json:"user"`
	MainDomain string           `json:"main_domain"`
	Email      string           `json:"email"`
	Plan       string           `json:"plan"`
	Domains    []ManifestDomain `json:"domains"`
	Databases  []string         `json:"databases"`
	DBUsers    []string         `json:"db_users"`
	Mailboxes  []string         `json:"mailboxes"`
	Forwarders []string         `json:"forwarders"`
	Cron       []string         `json:"cron"`
	HomeBytes  int64            `json:"home_bytes"`
	Warnings   []string         `json:"warnings"`
}

// ManifestDomain is a domain of a backup.
type ManifestDomain struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	DocRoot string `json:"docroot"`
}

func manifestView(m *agentv1.CPManifest) Manifest {
	v := Manifest{
		Source: m.GetSource(), User: m.GetUser(), MainDomain: m.GetMainDomain(), Email: m.GetEmail(), Plan: m.GetPlan(), Domains: []ManifestDomain{},
		Databases: append([]string{}, m.GetDatabases()...), DBUsers: []string{}, Mailboxes: []string{}, Forwarders: []string{},
		Cron: append([]string{}, m.GetCron()...), HomeBytes: m.GetHomeBytes(), Warnings: append([]string{}, m.GetWarnings()...),
	}
	for _, d := range m.GetDomains() {
		v.Domains = append(v.Domains, ManifestDomain{Name: d.GetName(), Kind: d.GetKind(), DocRoot: d.GetDocRoot()})
	}
	for _, u := range m.GetDbUsers() {
		v.DBUsers = append(v.DBUsers, u.GetName())
	}
	for _, b := range m.GetMailboxes() {
		v.Mailboxes = append(v.Mailboxes, b.GetLocal()+"@"+b.GetDomain())
	}
	for _, f := range m.GetForwarders() {
		v.Forwarders = append(v.Forwarders, f.GetLocal()+"@"+f.GetDomain()+" → "+strings.Join(f.GetTo(), ", "))
	}
	return v
}

func (s *Service) inspectJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p inspectPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.File == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	r.Logf("reading %s", p.File)
	m, err := s.agent.ImportInspect(ctx, &agentv1.ImportFileRequest{File: p.File})
	if err != nil {
		return nil, jobs.Permanent(err)
	}
	return manifestView(m), nil
}

// StartInput imports a backup.
type StartInput struct {
	File      string `json:"file"`
	Username  string `json:"username"` // "": the backup's
	PackageID string `json:"package_id"`
	Password  string `json:"password"` // the account's new password
	Email     string `json:"email"`    // "": the backup's contact email
}

type importPayload struct {
	ImportID  string `json:"import_id"`
	PackageID string `json:"package_id"`
	Email     string `json:"email,omitempty"`
	PassEnc   []byte `json:"pass_enc"`
}

func passAD(id string) []byte { return []byte("xcp import password " + id) }

// Import is an import as the panel shows it.
type Import struct {
	ID        string    `json:"id"`
	Source    string    `json:"source"`
	File      string    `json:"file"`
	OldUser   string    `json:"old_user"`
	Username  string    `json:"username"`
	AccountID string    `json:"account_id,omitempty"`
	Status    string    `json:"status"`
	Log       []string  `json:"log"`
	Warnings  []string  `json:"warnings"`
	CreatedAt time.Time `json:"created_at"`
	JobID     string    `json:"job_id,omitempty"`
}

func importView(i store.Import) Import {
	v := Import{
		ID: i.ID, Source: i.Source, File: i.File, OldUser: i.OldUser, Username: i.Username, AccountID: i.AccountID, Status: i.Status,
		Log: i.Log, Warnings: i.Warnings, CreatedAt: i.CreatedAt,
	}
	if v.Log == nil {
		v.Log = []string{}
	}
	if v.Warnings == nil {
		v.Warnings = []string{}
	}
	return v
}

// Start queues importing a backup as a new account.
func (s *Service) Start(ctx context.Context, c auth.Client, p *auth.Principal, in StartInput) (Import, error) {
	if err := admin(p); err != nil {
		return Import{}, err
	}
	if err := agent.CheckImportFile(in.File); err != nil {
		return Import{}, &validate.Error{Field: "file", Code: validate.CodeFormat, Message: "a .tar.gz file of the import folder"}
	}
	if in.Username != "" {
		if err := validate.Username(in.Username); err != nil {
			return Import{}, validate.WithField(err, "username")
		}
	}
	if err := validate.Password(in.Password); err != nil {
		return Import{}, validate.WithField(err, "password")
	}
	if in.PackageID == "" {
		return Import{}, &validate.Error{Field: "package_id", Code: validate.CodeRequired, Message: "choose a package"}
	}
	i := &store.Import{ID: ids.New(), Source: "cpanel", File: in.File, Username: in.Username, Status: "running", CreatedBy: p.Login.ID}
	var jobID string
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.InsertImport(ctx, tx, i); err != nil {
			return err
		}
		var err error
		jobID, err = s.jobs.EnqueueTx(ctx, tx, JobImport, importPayload{ImportID: i.ID, PackageID: in.PackageID, Email: in.Email, PassEnc: s.box.Seal([]byte(in.Password), passAD(i.ID))},
			jobs.EnqueueOptions{LockKey: "import", MaxAttempts: 1, CreatedBy: p.Login.ID})
		if err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, audit.Event{
			IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: "import.start", Result: audit.ResultOK,
			TargetType: "import", TargetID: i.ID, Details: map[string]any{"file": in.File, "username": in.Username},
			ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
		})
	})
	if err != nil {
		return Import{}, err
	}
	v := importView(*i)
	v.JobID = jobID
	return v, nil
}

// List returns the latest imports.
func (s *Service) List(ctx context.Context, p *auth.Principal) ([]Import, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	is, err := store.ListImports(ctx, s.db.R, 100)
	if err != nil {
		return nil, err
	}
	out := make([]Import, 0, len(is))
	for _, i := range is {
		out = append(out, importView(i))
	}
	return out, nil
}

// Get returns one import.
func (s *Service) Get(ctx context.Context, p *auth.Principal, id string) (Import, error) {
	if err := admin(p); err != nil {
		return Import{}, err
	}
	i, err := store.ImportByID(ctx, s.db.R, id)
	if err != nil {
		return Import{}, err
	}
	return importView(*i), nil
}

func randomPassword() string {
	const alphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, 20)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

var errNoAccount = errors.New("the account was not made")
