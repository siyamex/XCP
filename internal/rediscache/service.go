// Package rediscache is the Redis of an account (USR-DB-09, ADR-0065): on
// or off, its memory, its state, and flushing it. The agent runs it as the
// account on a private Unix socket.
package rediscache

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// FeatureRedis lets a customer have a Redis.
const FeatureRedis = "redis"

// JobApply applies an account's Redis.
const JobApply = "redis.apply"

// Service is the Redis of accounts.
type Service struct {
	db        *store.DB
	audit     *audit.Recorder
	plans     *plans.Service
	jobs      *jobs.Queue
	agent     agentrpc.Client
	homesRoot string
	maxMB     func(ctx context.Context) int // the admin's largest
}

// NewService returns the service.
func NewService(db *store.DB, rec *audit.Recorder, pl *plans.Service, q *jobs.Queue, ag agentrpc.Client, homesRoot string, maxMB func(ctx context.Context) int) *Service {
	return &Service{db: db, audit: rec, plans: pl, jobs: q, agent: ag, homesRoot: homesRoot, maxMB: maxMB}
}

// RegisterJobs adds the job handler.
func (s *Service) RegisterJobs(w *jobs.Worker) { w.Register(JobApply, 4, s.applyJob) }

// State is an account's Redis as the panel shows it.
type State struct {
	Enabled   bool   `json:"enabled"`
	MemoryMB  int    `json:"memory_mb"`
	MaxMB     int    `json:"max_mb"`
	Engine    string `json:"engine"` // redis or memcached (ADR-0240)
	Socket    string `json:"socket"`
	Active    string `json:"active"` // the unit's state; "" unknown
	UsedBytes int64  `json:"used_bytes"`
	Keys      int64  `json:"keys"`
	JobID     string `json:"job_id,omitempty"`
}

func (s *Service) access(ctx context.Context, p *auth.Principal, accountID string) (*store.Account, error) {
	if p == nil {
		return nil, apperr.ErrForbidden
	}
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	switch p.Login.Role {
	case store.RoleAdmin:
		if a.OwnerID != "" {
			return nil, store.ErrNotFound
		}
		return a, nil
	case store.RoleUser:
		if p.Login.AccountID != a.ID {
			return nil, store.ErrNotFound
		}
		_, features, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(features, FeatureRedis) {
			return nil, apperr.ErrForbidden
		}
		return a, nil
	}
	return nil, apperr.ErrForbidden
}

// Get returns an account's Redis.
func (s *Service) Get(ctx context.Context, p *auth.Principal, accountID string) (State, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return State{}, err
	}
	r, err := store.AccountRedis(ctx, s.db.R, a.ID)
	if err != nil {
		return State{}, err
	}
	st := State{Enabled: r.Enabled, MemoryMB: r.MemoryMB, MaxMB: s.maxMB(ctx), Engine: r.Engine, Socket: s.socket(r.Engine, a.Username)}
	if r.Enabled {
		sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if res, err := s.agent.RedisStatus(sctx, &agentv1.RedisRef{Username: a.Username, Engine: r.Engine}); err == nil {
			st.Active, st.UsedBytes, st.Keys = res.GetActive(), res.GetUsedBytes(), res.GetKeys()
		}
	}
	return st, nil
}

func (s *Service) socket(engine, username string) string {
	if engine == EngineMemcached {
		return agent.MemcachedSocket(s.homesRoot, username)
	}
	return agent.RedisSocket(s.homesRoot, username)
}

// The engines of an account's cache (ADR-0240).
const (
	EngineRedis     = "redis"
	EngineMemcached = "memcached"
)

// SetInput turns an account's Redis on or off.
type SetInput struct {
	Enabled  bool   `json:"enabled"`
	MemoryMB int    `json:"memory_mb"`
	Engine   string `json:"engine"` // "": as it is
}

// Set turns an account's Redis on (with its memory) or off.
func (s *Service) Set(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in SetInput) (State, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return State{}, err
	}
	if a.Status != store.AccountActive {
		return State{}, apperr.NewConflict("bad_status", "not possible while the account is "+a.Status)
	}
	maxMB := s.maxMB(ctx)
	if in.Enabled && (in.MemoryMB < agent.RedisMinMB || in.MemoryMB > maxMB) {
		return State{}, &validate.Error{Field: "memory_mb", Code: validate.CodeOutOfRange, Message: fmt.Sprintf("%d to %d MB", agent.RedisMinMB, maxMB)}
	}
	r, err := store.AccountRedis(ctx, s.db.R, a.ID)
	if err != nil {
		return State{}, err
	}
	switch in.Engine {
	case "":
	case EngineRedis, EngineMemcached:
		r.Engine = in.Engine
	default:
		return State{}, &validate.Error{Field: "engine", Code: validate.CodeFormat, Message: "redis or memcached"}
	}
	r.Enabled = in.Enabled
	if in.Enabled {
		r.MemoryMB = in.MemoryMB
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetAccountRedis(ctx, tx, a.ID, r); err != nil {
			return err
		}
		if jobID, err = s.jobs.EnqueueTx(ctx, tx, JobApply, applyPayload{AccountID: a.ID}, jobs.EnqueueOptions{
			AccountID: a.ID, LockKey: "account:" + a.ID, MaxAttempts: 3, CreatedBy: p.Login.ID,
		}); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, audit.Event{
			IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: "redis.set", Result: audit.ResultOK,
			TargetType: "account", TargetID: a.ID, AccountID: a.ID, Details: map[string]any{"enabled": r.Enabled, "memory_mb": r.MemoryMB, "engine": r.Engine},
			ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
		})
	})
	if err != nil {
		return State{}, err
	}
	return State{Enabled: r.Enabled, MemoryMB: r.MemoryMB, MaxMB: maxMB, Engine: r.Engine, Socket: s.socket(r.Engine, a.Username), JobID: jobID}, nil
}

// Flush empties an account's Redis.
func (s *Service) Flush(ctx context.Context, c auth.Client, p *auth.Principal, accountID string) error {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return err
	}
	r, err := store.AccountRedis(ctx, s.db.R, a.ID)
	if err != nil {
		return err
	}
	if _, err := s.agent.RedisFlush(ctx, &agentv1.RedisRef{Username: a.Username, Engine: r.Engine}); err != nil {
		return apperr.NewConflict("not_running", "the cache does not answer: is it on?")
	}
	return s.audit.Record(ctx, audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: "redis.flush", Result: audit.ResultOK,
		TargetType: "account", TargetID: a.ID, AccountID: a.ID, ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	})
}

type applyPayload struct {
	AccountID string `json:"account_id"`
}

// Apply makes the server hold the account's Redis (accounts.Extra): it
// runs when on and the account is active.
func (s *Service) Apply(ctx context.Context, a *store.Account) (string, error) {
	r, err := store.AccountRedis(ctx, s.db.R, a.ID)
	if err != nil {
		return "", err
	}
	if !r.Enabled {
		if _, err := s.agent.RedisApply(ctx, &agentv1.RedisApplyRequest{Username: a.Username, Engine: r.Engine}); err != nil {
			return "", err
		}
		return "off", nil
	}
	_, err = s.agent.RedisApply(ctx, &agentv1.RedisApplyRequest{
		Username: a.Username, Enabled: true, MemoryMb: uint32(r.MemoryMB), Suspended: a.Status == store.AccountSuspended, Engine: r.Engine, //nolint:gosec // G115: 8..8192
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s %d MB", r.Engine, r.MemoryMB), nil
}

// RemoveAccount removes an account's Redis (accounts.Extra).
func (s *Service) RemoveAccount(ctx context.Context, username string) (string, error) {
	if _, err := s.agent.RedisRemove(ctx, &agentv1.RedisRef{Username: username}); err != nil {
		return "", err
	}
	return "removed", nil
}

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
	res, err := s.Apply(ctx, a)
	if err != nil {
		return nil, err
	}
	r.Logf("redis: %s", res)
	return map[string]string{"redis": res}, nil
}
