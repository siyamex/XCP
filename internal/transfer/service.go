// Package transfer brings accounts over from other servers by SSH
// (ADM-MIG-04, ADR-0063): it runs cPanel's pkgacct on the source, reads the
// archive back into the import folder and starts the import.
package transfer

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/importer"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// JobTransfer brings one account over.
const JobTransfer = "transfer.account"

// Limits.
const (
	ArchiveMax   = 200 << 30
	transferTime = 12 * time.Hour
)

// Importer starts imports.
type Importer interface {
	Start(ctx context.Context, c auth.Client, p *auth.Principal, in importer.StartInput) (importer.Import, error)
}

// Service transfers accounts.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	jobs  *jobs.Queue
	agent agentrpc.Client
	box   *secretbox.Box
	imp   Importer
}

// NewService returns the service.
func NewService(db *store.DB, rec *audit.Recorder, q *jobs.Queue, ag agentrpc.Client, box *secretbox.Box, imp Importer) *Service {
	return &Service{db: db, audit: rec, jobs: q, agent: ag, box: box, imp: imp}
}

// RegisterJobs adds the job handler.
func (s *Service) RegisterJobs(w *jobs.Worker) { w.Register(JobTransfer, 2, s.transferJob) }

func admin(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return apperr.ErrForbidden
	}
	return nil
}

func (s *Service) record(ctx context.Context, c auth.Client, p *auth.Principal, action, id string, details map[string]any) {
	_ = s.audit.Record(ctx, audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "transfer_source", TargetID: id, Details: details, ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	})
}

// Source is a source server as the panel shows it.
type Source struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Host        string    `json:"host"`
	Port        int       `json:"port"`
	Username    string    `json:"username"`
	PublicKey   string    `json:"public_key"`
	Password    bool      `json:"password"` // logs in with a password
	Fingerprint string    `json:"fingerprint"`
	CreatedAt   time.Time `json:"created_at"`
}

func view(s store.TransferSource) Source {
	v := Source{ID: s.ID, Name: s.Name, Host: s.Host, Port: s.Port, Username: s.Username, PublicKey: s.PublicKey, Password: len(s.PasswordEnc) > 0, CreatedAt: s.CreatedAt}
	if k, _, _, _, err := ssh.ParseAuthorizedKey([]byte(s.HostKey)); err == nil {
		v.Fingerprint = Fingerprint(k)
	}
	return v
}

func keyAD(id string) []byte  { return []byte("xcp transfer key " + id) }
func passAD(id string) []byte { return []byte("xcp transfer password " + id) }

// SourceInput adds a source.
type SourceInput struct {
	Name     string `json:"name"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"` // "": the key only
}

var (
	hostRe       = regexp.MustCompile(`^[A-Za-z0-9.-]{1,253}$`)
	remoteUserRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
)

// Sources lists the source servers.
func (s *Service) Sources(ctx context.Context, p *auth.Principal) ([]Source, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	ss, err := store.ListTransferSources(ctx, s.db.R)
	if err != nil {
		return nil, err
	}
	out := make([]Source, 0, len(ss))
	for _, x := range ss {
		out = append(out, view(x))
	}
	return out, nil
}

// AddSource adds a source server with a key of its own.
func (s *Service) AddSource(ctx context.Context, c auth.Client, p *auth.Principal, in SourceInput) (Source, error) {
	if err := admin(p); err != nil {
		return Source{}, err
	}
	bad := func(field, msg string) error {
		return &validate.Error{Field: field, Code: validate.CodeFormat, Message: msg}
	}
	in.Name, in.Host = strings.TrimSpace(in.Name), strings.TrimSpace(in.Host)
	if in.Port == 0 {
		in.Port = 22
	}
	if in.Username == "" {
		in.Username = "root"
	}
	switch {
	case in.Name == "" || len(in.Name) > 60:
		return Source{}, bad("name", "1 to 60 characters")
	case !hostRe.MatchString(in.Host) && net.ParseIP(in.Host) == nil:
		return Source{}, bad("host", "a host name or address")
	case in.Port < 1 || in.Port > 65535:
		return Source{}, bad("port", "1 to 65535")
	case !remoteUserRe.MatchString(in.Username):
		return Source{}, bad("username", "a login name")
	case len(in.Password) > 200:
		return Source{}, bad("password", "at most 200 characters")
	}
	src := &store.TransferSource{ID: ids.New(), Name: in.Name, Host: in.Host, Port: in.Port, Username: in.Username, CreatedAt: time.Now().UTC()}
	pk, sk, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return Source{}, err
	}
	sp, err := ssh.NewPublicKey(pk)
	if err != nil {
		return Source{}, err
	}
	blk, err := ssh.MarshalPrivateKey(sk, "xcp-transfer")
	if err != nil {
		return Source{}, err
	}
	src.PublicKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp))) + " xcp-transfer"
	src.KeyEnc = s.box.Seal(pem.EncodeToMemory(blk), keyAD(src.ID))
	if in.Password != "" {
		src.PasswordEnc = s.box.Seal([]byte(in.Password), passAD(src.ID))
	}
	if err := store.InsertTransferSource(ctx, s.db.W, src); errors.Is(err, store.ErrConflict) {
		return Source{}, apperr.NewConflict("name_taken", "a source is named "+in.Name+" already")
	} else if err != nil {
		return Source{}, err
	}
	s.record(ctx, c, p, "transfer.source.add", src.ID, map[string]any{"name": src.Name, "host": src.Host, "port": src.Port, "username": src.Username})
	return view(*src), nil
}

// DeleteSource removes a source; its transfers stay listed.
func (s *Service) DeleteSource(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if err := admin(p); err != nil {
		return err
	}
	if err := store.DeleteTransferSource(ctx, s.db.W, id); err != nil {
		return err
	}
	s.record(ctx, c, p, "transfer.source.delete", id, nil)
	return nil
}

// ForgetHostKey drops a source's pinned host key; the next test pins the new one.
func (s *Service) ForgetHostKey(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if err := admin(p); err != nil {
		return err
	}
	if err := store.SetTransferHostKey(ctx, s.db.W, id, ""); err != nil {
		return err
	}
	s.record(ctx, c, p, "transfer.source.forget_host_key", id, nil)
	return nil
}

func (s *Service) connect(ctx context.Context, src *store.TransferSource) (*conn, error) {
	raw, err := s.box.Open(src.KeyEnc, keyAD(src.ID))
	if err != nil {
		return nil, err
	}
	signer, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return nil, err
	}
	auth := []ssh.AuthMethod{ssh.PublicKeys(signer)}
	if len(src.PasswordEnc) > 0 {
		pw, err := s.box.Open(src.PasswordEnc, passAD(src.ID))
		if err != nil {
			return nil, err
		}
		auth = append(auth, ssh.Password(string(pw)))
	}
	return dial(ctx, src.Host, src.Port, src.Username, auth, src.HostKey)
}

// RemoteAccount is an account on a source server.
type RemoteAccount struct {
	User   string `json:"user"`
	Domain string `json:"domain"`
	Plan   string `json:"plan"`
}

// TestResult is what a test of a source found.
type TestResult struct {
	Fingerprint string          `json:"fingerprint"`
	Pinned      bool            `json:"pinned"` // this test pinned the host key
	Panel       string          `json:"panel"`  // cpanel
	Accounts    []RemoteAccount `json:"accounts"`
}

const listAccounts = `for f in /var/cpanel/users/*; do [ -f "$f" ] || continue; echo "== ${f##*/}"; grep -E '^(DNS|PLAN)=' "$f"; done`

func parseAccounts(out string) []RemoteAccount {
	var accts []RemoteAccount
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		if u, ok := strings.CutPrefix(line, "== "); ok {
			if remoteUserRe.MatchString(u) && u != "system" {
				accts = append(accts, RemoteAccount{User: u})
			}
			continue
		}
		if len(accts) == 0 {
			continue
		}
		a := &accts[len(accts)-1]
		if v, ok := strings.CutPrefix(line, "DNS="); ok {
			a.Domain = v
		} else if v, ok := strings.CutPrefix(line, "PLAN="); ok {
			a.Plan = v
		}
	}
	return accts
}

// Test connects to a source, pins its host key the first time, and lists
// its accounts.
func (s *Service) Test(ctx context.Context, c auth.Client, p *auth.Principal, id string) (TestResult, error) {
	if err := admin(p); err != nil {
		return TestResult{}, err
	}
	src, err := store.TransferSourceByID(ctx, s.db.R, id)
	if err != nil {
		return TestResult{}, err
	}
	tctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cn, err := s.connect(tctx, src)
	if err != nil {
		return TestResult{}, apperr.NewConflict("unreachable", err.Error())
	}
	defer cn.Close()
	out := TestResult{Fingerprint: Fingerprint(cn.hostKey), Accounts: []RemoteAccount{}}
	if src.HostKey == "" {
		if err := store.SetTransferHostKey(ctx, s.db.W, src.ID, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(cn.hostKey)))); err != nil {
			return out, err
		}
		out.Pinned = true
		s.record(ctx, c, p, "transfer.source.pin", src.ID, map[string]any{"fingerprint": out.Fingerprint})
	}
	if _, err := cn.run(tctx, "test -x /scripts/pkgacct"); err != nil {
		return out, apperr.NewConflict("not_cpanel", "no cPanel here: /scripts/pkgacct was not found")
	}
	out.Panel = "cpanel"
	list, err := cn.run(tctx, listAccounts)
	if err != nil {
		return out, apperr.NewConflict("list_failed", "the accounts could not be listed: "+err.Error())
	}
	out.Accounts = append(out.Accounts, parseAccounts(list)...)
	return out, nil
}

// StartInput transfers accounts of a source.
type StartInput struct {
	SourceID  string         `json:"source_id"`
	PackageID string         `json:"package_id"`
	Password  string         `json:"password"` // the new accounts' password
	Accounts  []StartAccount `json:"accounts"`
}

// StartAccount is one account to bring over.
type StartAccount struct {
	User     string `json:"user"`     // on the source
	Username string `json:"username"` // here; "": the same
}

// Transfer is a transfer as the panel shows it.
type Transfer struct {
	ID         string    `json:"id"`
	Source     string    `json:"source"`
	RemoteUser string    `json:"remote_user"`
	Username   string    `json:"username"`
	ImportID   string    `json:"import_id"`
	Status     string    `json:"status"`
	Log        []string  `json:"log"`
	CreatedAt  time.Time `json:"created_at"`
	JobID      string    `json:"job_id,omitempty"`
}

func transferView(t store.Transfer) Transfer {
	v := Transfer{ID: t.ID, Source: t.SourceName, RemoteUser: t.RemoteUser, Username: t.Username, ImportID: t.ImportID, Status: t.Status, Log: t.Log, CreatedAt: t.CreatedAt}
	if v.Log == nil {
		v.Log = []string{}
	}
	return v
}

type jobPayload struct {
	TransferID string `json:"transfer_id"`
	PackageID  string `json:"package_id"`
	PassEnc    []byte `json:"pass_enc"`
}

func jobPassAD(id string) []byte { return []byte("xcp transfer account password " + id) }

// Start queues a job per account.
func (s *Service) Start(ctx context.Context, c auth.Client, p *auth.Principal, in StartInput) ([]Transfer, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	src, err := store.TransferSourceByID(ctx, s.db.R, in.SourceID)
	if err != nil {
		return nil, err
	}
	if src.HostKey == "" {
		return nil, apperr.NewConflict("not_tested", "test the source first: its host key is not known yet")
	}
	if len(in.Accounts) == 0 || len(in.Accounts) > 100 {
		return nil, &validate.Error{Field: "accounts", Code: validate.CodeRequired, Message: "choose 1 to 100 accounts"}
	}
	if err := validate.Password(in.Password); err != nil {
		return nil, validate.WithField(err, "password")
	}
	if in.PackageID == "" {
		return nil, &validate.Error{Field: "package_id", Code: validate.CodeRequired, Message: "choose a package"}
	}
	for _, a := range in.Accounts {
		if !remoteUserRe.MatchString(a.User) {
			return nil, &validate.Error{Field: "accounts", Code: validate.CodeFormat, Message: a.User + " is not a user name"}
		}
		if a.Username != "" {
			if err := validate.Username(a.Username); err != nil {
				return nil, validate.WithField(err, "accounts")
			}
		}
	}
	var out []Transfer
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		for _, a := range in.Accounts {
			t := &store.Transfer{ID: ids.New(), SourceID: src.ID, SourceName: src.Name, RemoteUser: a.User, Username: a.Username, Status: "running", CreatedBy: p.Login.ID}
			if t.Username == "" {
				t.Username = a.User
			}
			if err := store.InsertTransfer(ctx, tx, t); err != nil {
				return err
			}
			jobID, err := s.jobs.EnqueueTx(ctx, tx, JobTransfer, jobPayload{TransferID: t.ID, PackageID: in.PackageID, PassEnc: s.box.Seal([]byte(in.Password), jobPassAD(t.ID))},
				jobs.EnqueueOptions{LockKey: "transfer:" + src.ID, MaxAttempts: 1, CreatedBy: p.Login.ID})
			if err != nil {
				return err
			}
			v := transferView(*t)
			v.JobID = jobID
			out = append(out, v)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.record(ctx, c, p, "transfer.start", src.ID, map[string]any{"accounts": len(in.Accounts)})
	return out, nil
}

// List returns the latest transfers.
func (s *Service) List(ctx context.Context, p *auth.Principal) ([]Transfer, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	ts, err := store.ListTransfers(ctx, s.db.R, 200)
	if err != nil {
		return nil, err
	}
	out := make([]Transfer, 0, len(ts))
	for _, t := range ts {
		out = append(out, transferView(t))
	}
	return out, nil
}

// uploader writes a stream into the import folder through the agent, in chunks.
type uploader struct {
	ctx    context.Context
	agent  agentrpc.Client
	id     string
	offset int64
	buf    []byte
}

func (u *uploader) Write(p []byte) (int, error) {
	u.buf = append(u.buf, p...)
	for len(u.buf) >= importer.ChunkMax {
		if err := u.flush(importer.ChunkMax); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func (u *uploader) flush(n int) error {
	if n == 0 {
		return nil
	}
	if u.offset+int64(n) > ArchiveMax {
		return errors.New("the archive is bigger than XCP takes")
	}
	r, err := u.agent.ImportUploadWrite(u.ctx, &agentv1.ImportUploadWriteRequest{Id: u.id, Offset: u.offset, Data: u.buf[:n]})
	if err != nil {
		return err
	}
	u.offset = r.GetSize()
	u.buf = append(u.buf[:0], u.buf[n:]...)
	return nil
}

func (s *Service) transferJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p jobPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.TransferID == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload"))
	}
	t, err := store.TransferByID(ctx, s.db.R, p.TransferID)
	if err != nil {
		return nil, jobs.Permanent(err)
	}
	logf := func(format string, args ...any) {
		line := fmt.Sprintf(format, args...)
		t.Log = append(t.Log, line)
		r.Logf("%s", line)
		_ = store.SaveTransfer(ctx, s.db.W, t)
	}
	fail := func(err error) (any, error) {
		t.Status = "failed"
		logf("failed: %v", err)
		return nil, jobs.Permanent(err)
	}
	err = s.bring(ctx, t, p, j.CreatedBy, logf)
	if err != nil {
		return fail(err)
	}
	t.Status = "ok"
	logf("the import is running")
	return map[string]string{"import_id": t.ImportID}, nil
}

func (s *Service) bring(ctx context.Context, t *store.Transfer, p jobPayload, createdBy string, logf func(string, ...any)) error {
	if t.SourceID == "" {
		return errors.New("the source was removed")
	}
	src, err := store.TransferSourceByID(ctx, s.db.R, t.SourceID)
	if err != nil {
		return err
	}
	login, err := s.db.LoginByID(ctx, createdBy)
	if err != nil || login.Role != store.RoleAdmin {
		return errors.New("the admin who started the transfer is gone")
	}
	principal := &auth.Principal{Login: login, Session: &store.Session{}}
	pass, err := s.box.Open(p.PassEnc, jobPassAD(t.ID))
	if err != nil {
		return err
	}
	if !remoteUserRe.MatchString(t.RemoteUser) {
		return fmt.Errorf("%q is not a user name", t.RemoteUser)
	}
	tctx, cancel := context.WithTimeout(ctx, transferTime)
	defer cancel()
	logf("connecting to %s", src.Name)
	cn, err := s.connect(tctx, src)
	if err != nil {
		return err
	}
	defer cn.Close()
	dir := "xcp-transfer-" + strings.ToLower(t.ID) // in the login's home on the source
	archive := dir + "/cpmove-" + t.RemoteUser + ".tar.gz"
	defer func() { _, _ = cn.run(context.WithoutCancel(ctx), "rm -rf -- "+dir) }()
	logf("packing %s on the source (pkgacct)", t.RemoteUser)
	if _, err := cn.run(tctx, "mkdir -p -- "+dir+" && /scripts/pkgacct "+t.RemoteUser+" \"$PWD/"+dir+"\" >/dev/null && test -s "+archive); err != nil {
		return fmt.Errorf("pkgacct: %w", err)
	}
	logf("copying the archive")
	up := &uploader{ctx: tctx, agent: s.agent, id: ids.New()}
	if err := cn.stream(tctx, "cat -- "+archive, up); err != nil {
		_, _ = s.agent.ImportUploadAbort(ctx, &agentv1.ImportUploadAbortRequest{Id: up.id})
		return fmt.Errorf("copy: %w", err)
	}
	if err := up.flush(len(up.buf)); err != nil {
		_, _ = s.agent.ImportUploadAbort(ctx, &agentv1.ImportUploadAbortRequest{Id: up.id})
		return err
	}
	name := "cpmove-" + t.RemoteUser + "-" + strings.ToLower(t.ID[len(t.ID)-6:]) + ".tar.gz"
	size, err := s.agent.ImportUploadFinish(ctx, &agentv1.ImportUploadFinishRequest{Id: up.id, Name: name})
	if err != nil {
		return err
	}
	logf("%s: %d MB", name, size.GetSize()>>20)
	username := t.Username
	if username == t.RemoteUser {
		username = ""
	}
	imp, err := s.imp.Start(ctx, auth.Client{}, principal, importer.StartInput{File: name, Username: username, PackageID: p.PackageID, Password: string(pass)})
	if err != nil {
		return fmt.Errorf("start the import: %w", err)
	}
	t.ImportID = imp.ID
	return nil
}

var _ io.Writer = (*uploader)(nil)
