package backups

import (
	"context"

	"github.com/siyamex/XCP/internal/store"
)

// Incremental backups (ADM-BAK-03, ADR-0098).

// Bounds of the chains.
const (
	DefaultFullEvery = 7  // a complete backup after this many (the first of them included)
	MaxFullEvery     = 30 // at most this many in a chain, also for manual ones
)

// fullEvery is a schedule's chain length, within bounds.
func fullEvery(n int) int {
	if n < 2 {
		return DefaultFullEvery
	}
	return min(n, MaxFullEvery)
}

// depthOf counts the backups a backup builds on, following ParentID; -1 when a
// link is missing or not finished (the chain cannot be put together).
func depthOf(byID map[string]store.Backup, b store.Backup) int {
	depth := 0
	for cur := b; cur.ParentID != ""; depth++ {
		p, ok := byID[cur.ParentID]
		if !ok || p.Status != store.BackupOK || p.File == "" || depth > MaxFullEvery {
			return -1
		}
		cur = p
	}
	return depth
}

// pickParent finds the backup a new incremental one of an account builds on:
// the newest finished backup of everything of the same schedule (ownerRun; for a
// manual backup, any), when its chain is shorter than limit. nil: make a complete one.
func pickParent(ctx context.Context, q store.Querier, accountID, ownerRun string, limit int, manual bool) (*store.Backup, error) {
	bs, err := store.AccountBackups(ctx, q, accountID) // newest first
	if err != nil {
		return nil, err
	}
	byID := make(map[string]store.Backup, len(bs))
	for _, b := range bs {
		byID[b.ID] = b
	}
	for _, b := range bs {
		switch {
		case b.Status != store.BackupOK || b.File == "" || b.Parts != "":
			continue
		case !manual && (b.Kind != store.BackupScheduled || b.OwnerRun != ownerRun):
			continue
		}
		if d := depthOf(byID, b); d >= 0 && d+1 < limit {
			c := b
			return &c, nil
		}
		return nil, nil // the newest candidate's chain is full or broken: a complete backup starts a new one
	}
	return nil, nil
}

// dependents are the backups that build on this one.
func dependents(bs []store.Backup, id string) []store.Backup {
	var out []store.Backup
	for _, b := range bs {
		if b.ParentID == id {
			out = append(out, b)
		}
	}
	return out
}
