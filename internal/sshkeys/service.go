// Package sshkeys manages the SSH public keys of accounts (USR-ADV-02):
// the panel keeps them and the agent writes them to the account's
// ~/.ssh/authorized_keys.
package sshkeys

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// FeatureSSH switches SSH keys on in a feature list.
const FeatureSSH = "ssh"

// JobApply writes an account's keys; it shares the account's lock key.
const JobApply = "ssh.apply"

// Port is the port SSH and SFTP clients connect to.
const Port = 22

// Key is the API view of a key.
type Key struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Type        string    `json:"type"`
	Fingerprint string    `json:"fingerprint"`
	CreatedAt   time.Time `json:"created_at"`
	JobID       string    `json:"job_id,omitempty"`
}

// Overview is the SSH page: the keys and how to connect.
type Overview struct {
	Keys     []Key  `json:"keys"`
	Max      int    `json:"max"`
	Shell    string `json:"shell"` // the package's: none, jailed or full
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
}

// Generated is a key pair made by the panel; the private key is shown once.
type Generated struct {
	Key
	PrivateKey string `json:"private_key"` // OpenSSH format, encrypted if a passphrase was given
}

// Service manages SSH keys.
type Service struct {
	db       *store.DB
	audit    *audit.Recorder
	plans    *plans.Service
	jobs     *jobs.Queue
	agent    agentrpc.Client
	hostname func(ctx context.Context) string
}

// NewService returns an SSH key service; hostname names the server for clients.
func NewService(db *store.DB, rec *audit.Recorder, pl *plans.Service, q *jobs.Queue, ag agentrpc.Client, hostname func(ctx context.Context) string) *Service {
	return &Service{db: db, audit: rec, plans: pl, jobs: q, agent: ag, hostname: hostname}
}

func event(c auth.Client, p *auth.Principal, action, accountID, targetID string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "ssh_key", TargetID: targetID, AccountID: accountID, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

func badField(field, code, msg string) error {
	return &validate.Error{Field: field, Code: code, Message: msg}
}

// access loads an account the caller may manage: admins the admin-owned
// accounts, users their own with the SSH feature.
func (s *Service) access(ctx context.Context, p *auth.Principal, accountID string) (*store.Account, plans.Limits, error) {
	if p == nil {
		return nil, plans.Limits{}, apperr.ErrForbidden
	}
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil {
		return nil, plans.Limits{}, err
	}
	lim, features, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
	if err != nil {
		return nil, plans.Limits{}, err
	}
	switch p.Login.Role {
	case store.RoleAdmin:
		if a.OwnerID != "" {
			return nil, plans.Limits{}, store.ErrNotFound
		}
	case store.RoleUser:
		if p.Login.AccountID != a.ID {
			return nil, plans.Limits{}, store.ErrNotFound
		}
		if !slices.Contains(features, FeatureSSH) {
			return nil, plans.Limits{}, apperr.ErrForbidden
		}
	default:
		return nil, plans.Limits{}, apperr.ErrForbidden
	}
	return a, lim, nil
}

func (s *Service) forChange(ctx context.Context, p *auth.Principal, accountID string) (*store.Account, error) {
	a, _, err := s.access(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	if a.Status != store.AccountActive && a.Status != store.AccountSuspended {
		return nil, apperr.NewConflict("bad_status", "not possible while the account is "+a.Status)
	}
	return a, nil
}

func view(k store.SSHKey) Key {
	typ, _, _ := strings.Cut(k.PublicKey, " ")
	return Key{ID: k.ID, Name: k.Name, Type: typ, Fingerprint: k.Fingerprint, CreatedAt: k.CreatedAt}
}

// Overview returns the account's keys and how to connect.
func (s *Service) Overview(ctx context.Context, p *auth.Principal, accountID string) (Overview, error) {
	a, lim, err := s.access(ctx, p, accountID)
	if err != nil {
		return Overview{}, err
	}
	ks, err := store.AccountSSHKeys(ctx, s.db.R, a.ID)
	if err != nil {
		return Overview{}, err
	}
	o := Overview{Keys: make([]Key, 0, len(ks)), Max: agent.MaxSSHKeys, Shell: lim.Shell, Port: Port, Username: a.Username}
	if o.Shell == "" {
		o.Shell = plans.ShellNone
	}
	if s.hostname != nil {
		o.Host = s.hostname(ctx)
	}
	for _, k := range ks {
		o.Keys = append(o.Keys, view(k))
	}
	return o, nil
}

func cleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 64 || strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "", badField("name", validate.CodeFormat, "a name of 1 to 64 characters")
	}
	return name, nil
}

func (s *Service) add(ctx context.Context, c auth.Client, p *auth.Principal, a *store.Account, name, publicKey, how string) (Key, error) {
	k := store.SSHKey{ID: ids.New(), AccountID: a.ID, Name: name}
	var err error
	if k.PublicKey, k.Fingerprint, err = agent.CleanSSHKey(publicKey); err != nil {
		return Key{}, badField("public_key", validate.CodeFormat, strings.TrimPrefix(err.Error(), agent.ErrInvalidRequest.Error()+": "))
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		have, err := store.AccountSSHKeys(ctx, tx, a.ID)
		if err != nil {
			return err
		}
		if len(have) >= agent.MaxSSHKeys {
			return apperr.NewConflict("limit_reached", fmt.Sprintf("an account can have %d SSH keys", agent.MaxSSHKeys))
		}
		if err := store.InsertSSHKey(ctx, tx, &k); errors.Is(err, store.ErrConflict) {
			return apperr.NewConflict("key_exists", "the account has this key already")
		} else if err != nil {
			return err
		}
		if jobID, err = s.EnqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "ssh.key.add", a.ID, k.ID, map[string]any{"name": name, "fingerprint": k.Fingerprint, "how": how}))
	})
	if err != nil {
		return Key{}, err
	}
	v := view(k)
	v.JobID = jobID
	return v, nil
}

// Add adds a public key to the account.
func (s *Service) Add(ctx context.Context, c auth.Client, p *auth.Principal, accountID, name, publicKey string) (Key, error) {
	a, err := s.forChange(ctx, p, accountID)
	if err != nil {
		return Key{}, err
	}
	if name, err = cleanName(name); err != nil {
		return Key{}, err
	}
	return s.add(ctx, c, p, a, name, publicKey, "added")
}

// Generate makes an Ed25519 key pair, adds its public key to the account
// and returns the private key once; the panel does not keep it. With a
// passphrase the private key is encrypted with it.
func (s *Service) Generate(ctx context.Context, c auth.Client, p *auth.Principal, accountID, name, passphrase string) (Generated, error) {
	a, err := s.forChange(ctx, p, accountID)
	if err != nil {
		return Generated{}, err
	}
	if name, err = cleanName(name); err != nil {
		return Generated{}, err
	}
	if passphrase != "" && len(passphrase) < 8 {
		return Generated{}, badField("passphrase", validate.CodeTooShort, "a passphrase has at least 8 characters, or none")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return Generated{}, err
	}
	comment := a.Username + "@" + name
	var block *pem.Block
	if passphrase != "" {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(priv, comment, []byte(passphrase))
	} else {
		block, err = ssh.MarshalPrivateKey(priv, comment)
	}
	if err != nil {
		return Generated{}, err
	}
	sp, err := ssh.NewPublicKey(pub)
	if err != nil {
		return Generated{}, err
	}
	k, err := s.add(ctx, c, p, a, name, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp)))+" "+comment, "generated")
	if err != nil {
		return Generated{}, err
	}
	return Generated{Key: k, PrivateKey: string(pem.EncodeToMemory(block))}, nil
}

// Delete removes a key from its account.
func (s *Service) Delete(ctx context.Context, c auth.Client, p *auth.Principal, id string) (string, error) {
	k, err := s.db.SSHKeyByID(ctx, id)
	if err != nil {
		return "", err
	}
	a, err := s.forChange(ctx, p, k.AccountID)
	if err != nil {
		return "", err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteSSHKey(ctx, tx, k.ID); err != nil {
			return err
		}
		if jobID, err = s.EnqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "ssh.key.delete", a.ID, k.ID, map[string]any{"name": k.Name, "fingerprint": k.Fingerprint}))
	})
	return jobID, err
}

type applyPayload struct {
	AccountID string `json:"account_id"`
}

// RegisterJobs adds the job handler to a worker.
func (s *Service) RegisterJobs(w *jobs.Worker) { w.Register(JobApply, 4, s.applyJob) }

// EnqueueApply queues, inside tx, the job that writes an account's keys.
func (s *Service) EnqueueApply(ctx context.Context, tx *sql.Tx, createdBy, accountID string) (string, error) {
	return s.jobs.EnqueueTx(ctx, tx, JobApply, applyPayload{AccountID: accountID}, jobs.EnqueueOptions{
		AccountID: accountID, LockKey: "account:" + accountID, MaxAttempts: 3, CreatedBy: createdBy,
	})
}

// keysFor are the keys the agent writes: none while the account is
// suspended or its package gives no shell, so a key cannot open a tunnel.
func (s *Service) keysFor(ctx context.Context, a *store.Account) ([]string, error) {
	if a.Status == store.AccountSuspended {
		return nil, nil
	}
	lim, features, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
	if err != nil {
		return nil, err
	}
	if lim.Shell == "" || lim.Shell == plans.ShellNone || !slices.Contains(features, FeatureSSH) {
		return nil, nil
	}
	ks, err := store.AccountSSHKeys(ctx, s.db.R, a.ID)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ks))
	for _, k := range ks {
		out = append(out, k.PublicKey)
	}
	return out, nil
}

// Apply writes the account's keys (accounts.Extra).
func (s *Service) Apply(ctx context.Context, a *store.Account) (string, error) {
	keys, err := s.keysFor(ctx, a)
	if err != nil {
		return "", err
	}
	if _, err := s.agent.SSHKeysApply(ctx, &agentv1.SSHKeysApplyRequest{Username: a.Username, Keys: keys}); err != nil {
		switch status.Code(err) {
		case codes.InvalidArgument, codes.FailedPrecondition, codes.PermissionDenied:
			return "", jobs.Permanent(err)
		}
		return "", err
	}
	return fmt.Sprintf("applied: %d SSH key(s)", len(keys)), nil
}

// RemoveAccount has nothing to do: the keys go with the home folder.
func (s *Service) RemoveAccount(context.Context, string) (string, error) { return "with the home", nil }

func (s *Service) applyJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p applyPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.AccountID == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	a, err := s.db.AccountByID(ctx, p.AccountID)
	if errors.Is(err, store.ErrNotFound) {
		return map[string]string{"skipped": "account removed"}, nil
	}
	if err != nil {
		return nil, err
	}
	if a.Status == store.AccountTerminating || a.Status == store.AccountCreating {
		return map[string]string{"skipped": "account is " + a.Status}, nil
	}
	res, err := s.Apply(ctx, a)
	if err != nil {
		return nil, err
	}
	r.Logf("ssh %s", res)
	return map[string]string{"ssh": res}, nil
}
