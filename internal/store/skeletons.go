package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Skeleton is an owner's skeleton for new accounts (ADM-ACC-15).
type Skeleton struct {
	OwnerID   string
	Data      []byte
	Files     int
	Bytes     int64
	UpdatedAt time.Time
}

// SkeletonOf returns an owner's skeleton; ErrNotFound if it has none.
func SkeletonOf(ctx context.Context, q querier, ownerID string) (*Skeleton, error) {
	s := Skeleton{OwnerID: ownerID}
	var at string
	err := q.QueryRowContext(ctx, `SELECT data, files, bytes, updated_at FROM skeletons WHERE owner_id = ?`, ownerID).
		Scan(&s.Data, &s.Files, &s.Bytes, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	s.UpdatedAt, err = ParseTime(at)
	return &s, err
}

// PutSkeleton stores an owner's skeleton.
func PutSkeleton(ctx context.Context, q querier, s *Skeleton) error {
	_, err := q.ExecContext(ctx, `INSERT INTO skeletons (owner_id, data, files, bytes, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (owner_id) DO UPDATE SET data = excluded.data, files = excluded.files, bytes = excluded.bytes, updated_at = excluded.updated_at`,
		s.OwnerID, s.Data, s.Files, s.Bytes, FormatTime(s.UpdatedAt))
	return err
}

// DeleteSkeleton removes an owner's skeleton.
func DeleteSkeleton(ctx context.Context, q querier, ownerID string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM skeletons WHERE owner_id = ?`, ownerID)
	return err
}
