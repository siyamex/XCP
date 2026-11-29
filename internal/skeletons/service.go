// Package skeletons keeps the skeleton of new accounts' home folders
// (ADM-ACC-15): folders and files every new account starts with. The
// admin's applies to every new account; a reseller's replaces it for the
// reseller's customers.
package skeletons

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/skel"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Service keeps the skeletons.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
}

// NewService returns the skeleton service.
func NewService(db *store.DB, rec *audit.Recorder) *Service {
	return &Service{db: db, audit: rec}
}

// View is an owner's skeleton as its page shows it.
type View struct {
	Own       bool         `json:"own"`       // the caller has one of its own
	Inherited bool         `json:"inherited"` // a reseller without one: the admin's applies
	Files     int          `json:"files"`
	Bytes     int64        `json:"bytes"`
	UpdatedAt *time.Time   `json:"updated_at"`
	Entries   []skel.Entry `json:"entries"`
}

func owner(p *auth.Principal) (string, error) {
	switch {
	case p != nil && p.Login.Role == store.RoleAdmin:
		return "", nil
	case p != nil && p.Login.Role == store.RoleReseller:
		return p.Login.ID, nil
	}
	return "", apperr.ErrForbidden
}

// Get returns what new accounts of the caller start with.
func (s *Service) Get(ctx context.Context, p *auth.Principal) (View, error) {
	o, err := owner(p)
	if err != nil {
		return View{}, err
	}
	sk, err := store.SkeletonOf(ctx, s.db.R, o)
	v := View{Own: err == nil, Entries: []skel.Entry{}}
	if errors.Is(err, store.ErrNotFound) && o != "" {
		sk, err = store.SkeletonOf(ctx, s.db.R, "")
		v.Inherited = err == nil
	}
	if errors.Is(err, store.ErrNotFound) {
		return v, nil
	}
	if err != nil {
		return View{}, err
	}
	if v.Entries, err = skel.List(sk.Data); err != nil {
		return View{}, err
	}
	v.Files, v.Bytes, v.UpdatedAt = sk.Files, sk.Bytes, &sk.UpdatedAt
	return v, nil
}

// Put replaces the caller's skeleton with an uploaded archive.
func (s *Service) Put(ctx context.Context, c auth.Client, p *auth.Principal, archive []byte) (View, error) {
	o, err := owner(p)
	if err != nil {
		return View{}, err
	}
	packed, es, err := skel.Normalize(archive)
	if err != nil {
		return View{}, &validate.Error{Field: "data", Code: validate.CodeFormat, Message: err.Error()}
	}
	sk := &store.Skeleton{OwnerID: o, Data: packed, UpdatedAt: time.Now().UTC()}
	for _, e := range es {
		if !e.Dir {
			sk.Files++
			sk.Bytes += e.Size
		}
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.PutSkeleton(ctx, tx, sk); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, s.event(c, p, "skeleton.put", map[string]any{"files": sk.Files, "bytes": sk.Bytes}))
	})
	if err != nil {
		return View{}, err
	}
	return s.Get(ctx, p)
}

// Delete removes the caller's skeleton.
func (s *Service) Delete(ctx context.Context, c auth.Client, p *auth.Principal) error {
	o, err := owner(p)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteSkeleton(ctx, tx, o); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, s.event(c, p, "skeleton.delete", nil))
	})
}

// For returns the skeleton new accounts of an owner get: the owner's own,
// else the admin's; nil if there is none.
func (s *Service) For(ctx context.Context, ownerID string) ([]byte, error) {
	sk, err := store.SkeletonOf(ctx, s.db.R, ownerID)
	if errors.Is(err, store.ErrNotFound) && ownerID != "" {
		sk, err = store.SkeletonOf(ctx, s.db.R, "")
	}
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return sk.Data, nil
}

func (s *Service) event(c auth.Client, p *auth.Principal, action string, details map[string]any) audit.Event {
	return audit.Event{
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role, IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID,
		Action: action, Result: audit.ResultOK, TargetType: "skeleton", TargetID: p.Login.ID, Details: details,
	}
}
