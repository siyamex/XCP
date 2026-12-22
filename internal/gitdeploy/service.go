// Package gitdeploy is Git deployment (USR-APP-06): repositories under
// ~/repositories, cloned from a remote with a deploy key or made empty,
// deployed by a button or a GitHub/GitLab webhook (fetch, reset to the
// branch, then the deploy commands of .xcp.yml), always as the account.
package gitdeploy

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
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
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// FeatureGit is the feature-list entry for Git deployment.
const FeatureGit = "git"

// Jobs and bounds.
const (
	JobClone    = "git.clone"
	JobDeploy   = "git.deploy"
	MaxRepos    = 20
	MaxHookBody = 1 << 20
)

// Statuses of a repository's last run.
const (
	StatusCloning = "cloning"
	StatusRunning = "running"
	StatusOK      = "ok"
	StatusFailed  = "failed"
)

// Service is Git deployment.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	plans *plans.Service
	jobs  *jobs.Queue
	agent agentrpc.Client
	box   *secretbox.Box
}

// NewService returns the service.
func NewService(db *store.DB, rec *audit.Recorder, pl *plans.Service, q *jobs.Queue, ag agentrpc.Client, box *secretbox.Box) *Service {
	return &Service{db: db, audit: rec, plans: pl, jobs: q, agent: ag, box: box}
}

// RegisterJobs adds the job handlers.
func (s *Service) RegisterJobs(w *jobs.Worker) {
	w.Register(JobClone, 2, s.cloneJob)
	w.Register(JobDeploy, 2, s.deployJob)
}

// Repo is a repository as the panel shows it.
type Repo struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Path       string     `json:"path"`
	Remote     string     `json:"remote"`
	Branch     string     `json:"branch"`
	DeployKey  string     `json:"deploy_key"`
	Webhook    string     `json:"webhook"` // the path; the panel's address goes before it
	Secret     string     `json:"secret,omitempty"`
	Status     string     `json:"status"`
	Detail     string     `json:"detail"`
	Commit     string     `json:"commit"`
	DeployedAt *time.Time `json:"deployed_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	JobID      string     `json:"job_id,omitempty"`
}

func view(r store.GitRepo) Repo {
	return Repo{
		ID: r.ID, Name: r.Name, Path: "~/" + agent.GitRepoDir + "/" + r.Name, Remote: r.Remote, Branch: r.Branch,
		DeployKey: r.DeployKey, Webhook: "/api/v1/hooks/git/" + r.ID, Status: r.Status, Detail: r.Detail, Commit: r.CommitID,
		DeployedAt: r.DeployedAt, CreatedAt: r.CreatedAt,
	}
}

func keyAD(id string) []byte    { return []byte("xcp git deploy key " + id) }
func secretAD(id string) []byte { return []byte("xcp git webhook " + id) }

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
	case store.RoleUser:
		if p.Login.AccountID != a.ID {
			return nil, store.ErrNotFound
		}
		if !slices.Contains(features, FeatureGit) {
			return nil, apperr.ErrForbidden
		}
	default:
		return nil, apperr.ErrForbidden
	}
	return a, nil
}

func (s *Service) repoFor(ctx context.Context, p *auth.Principal, id string) (*store.GitRepo, *store.Account, error) {
	r, err := store.GitRepoByID(ctx, s.db.R, id)
	if err != nil {
		return nil, nil, err
	}
	a, err := s.access(ctx, p, r.AccountID)
	if err != nil {
		return nil, nil, err
	}
	return r, a, nil
}

func event(c auth.Client, p *auth.Principal, action string, r *store.GitRepo, details map[string]any) audit.Event {
	e := audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "git_repo", TargetID: r.ID, AccountID: r.AccountID, Details: details,
	}
	if p != nil {
		e.ActorID, e.ImpersonatorID, e.Role = p.Login.ID, p.Session.ImpersonatorID, p.Login.Role
	}
	return e
}

// List returns an account's repositories.
func (s *Service) List(ctx context.Context, p *auth.Principal, accountID string) ([]Repo, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	rs, err := store.AccountGitRepos(ctx, s.db.R, a.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Repo, 0, len(rs))
	for _, r := range rs {
		out = append(out, view(r))
	}
	return out, nil
}

// CreateInput is a new repository.
type CreateInput struct {
	Name   string `json:"name"`
	Remote string `json:"remote"` // "" = make it empty here
	Branch string `json:"branch"`
}

func newDeployKey(comment string) (pub, privPEM string, err error) {
	pk, sk, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	sp, err := ssh.NewPublicKey(pk)
	if err != nil {
		return "", "", err
	}
	blk, err := ssh.MarshalPrivateKey(sk, comment)
	if err != nil {
		return "", "", err
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp))) + " " + comment, string(pem.EncodeToMemory(blk)), nil
}

func newSecret() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Create adds a repository and queues its clone; the webhook's secret is
// shown only now.
func (s *Service) Create(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in CreateInput) (Repo, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return Repo{}, err
	}
	if a.Status != store.AccountActive {
		return Repo{}, apperr.NewConflict("bad_status", "only for an active account")
	}
	in.Name, in.Remote, in.Branch = strings.ToLower(strings.TrimSpace(in.Name)), strings.TrimSpace(in.Remote), strings.TrimSpace(in.Branch)
	if in.Branch == "" {
		in.Branch = "main"
	}
	id := ids.New()
	if err := agent.CheckGit(agent.GitRequest{Username: a.Username, Name: in.Name, Action: agent.GitClone, Remote: in.Remote, Branch: in.Branch, ID: id}); err != nil {
		return Repo{}, &validate.Error{Field: "repository", Code: validate.CodeFormat, Message: strings.TrimPrefix(err.Error(), agent.ErrInvalidRequest.Error()+": ")}
	}
	have, err := store.AccountGitRepos(ctx, s.db.R, a.ID)
	if err != nil {
		return Repo{}, err
	}
	if len(have) >= MaxRepos {
		return Repo{}, apperr.NewConflict("limit", fmt.Sprintf("at most %d repositories", MaxRepos))
	}
	pub, priv, err := newDeployKey("xcp-" + a.Username + "-" + in.Name)
	if err != nil {
		return Repo{}, err
	}
	secret, err := newSecret()
	if err != nil {
		return Repo{}, err
	}
	r := &store.GitRepo{
		ID: id, AccountID: a.ID, Name: in.Name, Remote: in.Remote, Branch: in.Branch, DeployKey: pub,
		KeyEnc: s.box.Seal([]byte(priv), keyAD(id)), SecretEnc: s.box.Seal([]byte(secret), secretAD(id)),
		Status: StatusCloning, CreatedAt: time.Now().UTC(),
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.InsertGitRepo(ctx, tx, r); errors.Is(err, store.ErrConflict) {
			return &validate.Error{Field: "name", Code: "taken", Message: "you have a repository of that name"}
		} else if err != nil {
			return err
		}
		if err := store.SetGitRepoStatus(ctx, tx, r.ID, StatusCloning, "", "", nil); err != nil {
			return err
		}
		if jobID, err = s.jobs.EnqueueTx(ctx, tx, JobClone, map[string]string{"id": r.ID}, jobs.EnqueueOptions{
			AccountID: a.ID, LockKey: "git:" + r.ID, MaxAttempts: 1, CreatedBy: p.Login.ID,
		}); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "git.create", r, map[string]any{"name": r.Name, "remote": r.Remote, "branch": r.Branch}))
	})
	if err != nil {
		return Repo{}, err
	}
	v := view(*r)
	v.Secret, v.JobID = secret, jobID
	return v, nil
}

// Deploy queues a deploy of the repository.
func (s *Service) Deploy(ctx context.Context, c auth.Client, p *auth.Principal, id string) (string, error) {
	r, _, err := s.repoFor(ctx, p, id)
	if err != nil {
		return "", err
	}
	jobID, err := s.enqueueDeploy(ctx, r, p.Login.ID)
	if err != nil {
		return "", err
	}
	return jobID, s.audit.Record(ctx, event(c, p, "git.deploy", r, map[string]any{"name": r.Name, "by": "panel"}))
}

func (s *Service) enqueueDeploy(ctx context.Context, r *store.GitRepo, by string) (string, error) {
	id, err := s.jobs.Enqueue(ctx, JobDeploy, map[string]string{"id": r.ID}, jobs.EnqueueOptions{
		AccountID: r.AccountID, LockKey: "git:" + r.ID, Unique: true, MaxAttempts: 1, CreatedBy: by,
	})
	if errors.Is(err, jobs.ErrDuplicate) {
		return "", nil // one is queued already
	}
	return id, err
}

// SetBranch changes the branch deployed.
func (s *Service) SetBranch(ctx context.Context, c auth.Client, p *auth.Principal, id, branch string) (Repo, error) {
	r, a, err := s.repoFor(ctx, p, id)
	if err != nil {
		return Repo{}, err
	}
	branch = strings.TrimSpace(branch)
	if err := agent.CheckGit(agent.GitRequest{Username: a.Username, Name: r.Name, Action: agent.GitDeploy, Remote: r.Remote, Branch: branch, ID: r.ID}); err != nil {
		return Repo{}, &validate.Error{Field: "branch", Code: validate.CodeFormat, Message: err.Error()}
	}
	if err := store.SetGitRepoBranch(ctx, s.db.W, r.ID, branch); err != nil {
		return Repo{}, err
	}
	r.Branch = branch
	return view(*r), s.audit.Record(ctx, event(c, p, "git.branch", r, map[string]any{"branch": branch}))
}

// NewSecret replaces the webhook's secret and shows it once.
func (s *Service) NewSecret(ctx context.Context, c auth.Client, p *auth.Principal, id string) (Repo, error) {
	r, _, err := s.repoFor(ctx, p, id)
	if err != nil {
		return Repo{}, err
	}
	secret, err := newSecret()
	if err != nil {
		return Repo{}, err
	}
	if err := store.SetGitRepoSecret(ctx, s.db.W, r.ID, s.box.Seal([]byte(secret), secretAD(r.ID))); err != nil {
		return Repo{}, err
	}
	v := view(*r)
	v.Secret = secret
	return v, s.audit.Record(ctx, event(c, p, "git.secret", r, nil))
}

// Delete forgets a repository; its folder stays in the home.
func (s *Service) Delete(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	r, _, err := s.repoFor(ctx, p, id)
	if err != nil {
		return err
	}
	if err := store.DeleteGitRepo(ctx, s.db.W, r.ID); err != nil {
		return err
	}
	return s.audit.Record(ctx, event(c, p, "git.delete", r, map[string]any{"name": r.Name}))
}

// Webhook checks a GitHub (X-Hub-Signature-256) or GitLab (X-Gitlab-Token)
// call and queues a deploy when it is for the repository's branch. It
// returns what it did, for the caller.
func (s *Service) Webhook(ctx context.Context, c auth.Client, id string, header func(string) string, body []byte) (string, error) {
	r, err := store.GitRepoByID(ctx, s.db.R, id)
	if err != nil {
		return "", apperr.ErrForbidden
	}
	secret, err := s.box.Open(r.SecretEnc, secretAD(r.ID))
	if err != nil {
		return "", err
	}
	switch {
	case header("X-Hub-Signature-256") != "":
		mac := hmac.New(sha256.New, secret)
		mac.Write(body)
		want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		if !hmac.Equal([]byte(want), []byte(header("X-Hub-Signature-256"))) {
			return "", apperr.ErrForbidden
		}
		if header("X-GitHub-Event") == "ping" {
			return "pong", nil
		}
	case header("X-Gitlab-Token") != "":
		if subtle.ConstantTimeCompare([]byte(header("X-Gitlab-Token")), secret) != 1 {
			return "", apperr.ErrForbidden
		}
	default:
		return "", apperr.ErrForbidden
	}
	var push struct {
		Ref string `json:"ref"`
	}
	_ = json.Unmarshal(body, &push)
	if push.Ref != "" && push.Ref != "refs/heads/"+r.Branch {
		return "skipped: a push to " + push.Ref + ", not " + r.Branch, nil
	}
	if _, err := s.enqueueDeploy(ctx, r, "webhook"); err != nil {
		return "", err
	}
	_ = s.audit.Record(ctx, event(c, nil, "git.deploy", r, map[string]any{"name": r.Name, "by": "webhook"}))
	return "deploy queued", nil
}

type jobPayload struct {
	ID string `json:"id"`
}

func (s *Service) cloneJob(ctx context.Context, j *jobs.Job, rep jobs.Reporter) (any, error) {
	return s.run(ctx, j, rep, agent.GitClone)
}

func (s *Service) deployJob(ctx context.Context, j *jobs.Job, rep jobs.Reporter) (any, error) {
	return s.run(ctx, j, rep, agent.GitDeploy)
}

// Result is a run's outcome, the job's result.
type Result struct {
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output"`
	Commit   string `json:"commit"`
}

func (s *Service) run(ctx context.Context, j *jobs.Job, rep jobs.Reporter, action string) (any, error) {
	var p jobPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil {
		return nil, jobs.Permanent(err)
	}
	r, err := store.GitRepoByID(ctx, s.db.R, p.ID)
	if errors.Is(err, store.ErrNotFound) {
		return map[string]string{"skipped": "the repository was removed"}, nil
	}
	if err != nil {
		return nil, err
	}
	a, err := s.db.AccountByID(ctx, r.AccountID)
	if err != nil {
		return nil, jobs.Permanent(err)
	}
	key, err := s.box.Open(r.KeyEnc, keyAD(r.ID))
	if err != nil {
		return nil, jobs.Permanent(err)
	}
	if action == agent.GitDeploy {
		_ = store.SetGitRepoStatus(ctx, s.db.W, r.ID, StatusRunning, "", "", nil)
	}
	rep.Logf("%s ~/%s/%s (%s)", action, agent.GitRepoDir, r.Name, r.Branch)
	res, err := s.agent.GitRun(ctx, &agentv1.GitRunRequest{
		Username: a.Username, Name: r.Name, Action: action, Remote: r.Remote, Branch: r.Branch, Id: r.ID, PrivateKey: string(key),
	})
	now := time.Now().UTC()
	if err != nil {
		msg := status.Convert(err).Message()
		_ = store.SetGitRepoStatus(ctx, s.db.W, r.ID, StatusFailed, msg, "", &now)
		if c := status.Code(err); c == codes.InvalidArgument || c == codes.FailedPrecondition || c == codes.NotFound {
			return nil, jobs.Permanent(err)
		}
		return nil, err
	}
	out := Result{ExitCode: int(res.GetExitCode()), Output: res.GetOutput(), Commit: res.GetCommit()}
	st, detail := StatusOK, "deployed "+out.Commit
	if action == agent.GitClone {
		detail = "cloned " + out.Commit
	}
	if out.ExitCode != 0 {
		st, detail = StatusFailed, lastLine(out.Output)
	}
	if err := store.SetGitRepoStatus(ctx, s.db.W, r.ID, st, detail, out.Commit, &now); err != nil {
		return out, err
	}
	return out, nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	l := lines[len(lines)-1]
	if len(l) > 300 {
		l = l[:300]
	}
	return l
}
