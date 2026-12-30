package site

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
)

// Incident is a problem or planned work, as the status page tells it.
type Incident struct {
	ID       string           `json:"id"`
	Title    string           `json:"title"`
	Kind     string           `json:"kind"`   // incident or maintenance
	Impact   string           `json:"impact"` // minor, major or critical
	Status   string           `json:"status"` // scheduled, investigating, identified, monitoring or resolved
	Affects  string           `json:"affects"`
	StartsAt time.Time        `json:"starts_at"`
	EndedAt  *time.Time       `json:"ended_at"`
	Updates  []IncidentUpdate `json:"updates"` // newest first
}

// IncidentUpdate is one thing said about it.
type IncidentUpdate struct {
	Status string    `json:"status"`
	Body   string    `json:"body"`
	At     time.Time `json:"at"`
}

// IncidentInput changes an incident; a body adds an update to it.
type IncidentInput struct {
	Title    string     `json:"title"`
	Kind     string     `json:"kind"`
	Impact   string     `json:"impact"`
	Status   string     `json:"status"`
	Affects  string     `json:"affects"`
	StartsAt *time.Time `json:"starts_at"` // null: now
	Body     string     `json:"body"`
}

const pastIncidents = 90 * 24 * time.Hour // how long the status page shows solved ones

func (s *Service) incidents(ctx context.Context, ownerID string, since time.Time) ([]Incident, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT id, title, kind, impact, status, affects, starts_at, ended_at FROM incidents
		WHERE owner_id = ? AND (ended_at IS NULL OR ended_at >= ?) ORDER BY starts_at DESC, id DESC LIMIT 100`, ownerID, store.FormatTime(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Incident{}
	at := map[string]int{}
	for rows.Next() {
		i := Incident{Updates: []IncidentUpdate{}}
		var start string
		var end sql.NullString
		if err := rows.Scan(&i.ID, &i.Title, &i.Kind, &i.Impact, &i.Status, &i.Affects, &start, &end); err != nil {
			return nil, err
		}
		if i.StartsAt, err = store.ParseTime(start); err != nil {
			return nil, err
		}
		if end.Valid {
			t, err := store.ParseTime(end.String)
			if err != nil {
				return nil, err
			}
			i.EndedAt = &t
		}
		at[i.ID] = len(out)
		out = append(out, i)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ups, err := s.db.R.QueryContext(ctx, `SELECT u.incident_id, u.status, u.body, u.created_at FROM incident_updates u JOIN incidents i ON i.id = u.incident_id
		WHERE i.owner_id = ? ORDER BY u.created_at DESC, u.id DESC`, ownerID)
	if err != nil {
		return nil, err
	}
	defer ups.Close()
	for ups.Next() {
		var id, when string
		var u IncidentUpdate
		if err := ups.Scan(&id, &u.Status, &u.Body, &when); err != nil {
			return nil, err
		}
		if u.At, err = store.ParseTime(when); err != nil {
			return nil, err
		}
		if n, ok := at[id]; ok {
			out[n].Updates = append(out[n].Updates, u)
		}
	}
	return out, ups.Err()
}

// Incidents lists the caller's, newest first.
func (s *Service) Incidents(ctx context.Context, p *auth.Principal) ([]Incident, error) {
	o, err := owner(p)
	if err != nil {
		return nil, err
	}
	return s.incidents(ctx, o, time.Time{})
}

// SaveIncident adds an incident (id "") or changes one.
func (s *Service) SaveIncident(ctx context.Context, c auth.Client, p *auth.Principal, id string, in IncidentInput) ([]Incident, error) {
	o, err := owner(p)
	if err != nil {
		return nil, err
	}
	if err := text("title", &in.Title, 160, false); err != nil {
		return nil, err
	}
	if err := text("affects", &in.Affects, 160, false); err != nil {
		return nil, err
	}
	if err := text("body", &in.Body, MaxText, true); err != nil {
		return nil, err
	}
	switch {
	case in.Title == "":
		return nil, bad("title", "say in a few words what it is about")
	case in.Kind != "incident" && in.Kind != "maintenance":
		return nil, bad("kind", "incident or maintenance")
	case !slices.Contains([]string{"minor", "major", "critical"}, in.Impact):
		return nil, bad("impact", "minor, major or critical")
	case !slices.Contains([]string{"scheduled", "investigating", "identified", "monitoring", "resolved"}, in.Status):
		return nil, bad("status", "scheduled, investigating, identified, monitoring or resolved")
	}
	now := s.Now()
	start := now
	if in.StartsAt != nil {
		start = *in.StartsAt
	}
	action := "site.incident.update"
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if id == "" {
			action, id = "site.incident.create", ids.New()
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM incidents WHERE owner_id = ? AND ended_at IS NULL`, o).Scan(&n); err != nil {
				return err
			}
			if n >= 50 {
				return apperr.NewConflict("limit_reached", fmt.Sprintf("%d are open: solve or delete one first", n))
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO incidents (id, owner_id, title, kind, impact, status, affects, starts_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				id, o, in.Title, in.Kind, in.Impact, in.Status, in.Affects, store.FormatTime(start), store.FormatTime(now)); err != nil {
				return err
			}
		} else {
			r, err := tx.ExecContext(ctx, `UPDATE incidents SET title = ?, kind = ?, impact = ?, status = ?, affects = ?, starts_at = COALESCE(?, starts_at) WHERE id = ? AND owner_id = ?`,
				in.Title, in.Kind, in.Impact, in.Status, in.Affects, timeOrNil(in.StartsAt), id, o)
			if err != nil {
				return err
			}
			if n, _ := r.RowsAffected(); n == 0 {
				return store.ErrNotFound
			}
		}
		// Solved: it ends now, once. Opened again: it has no end.
		if _, err := tx.ExecContext(ctx, `UPDATE incidents SET ended_at = CASE WHEN status = 'resolved' THEN COALESCE(ended_at, ?) END WHERE id = ?`, store.FormatTime(now), id); err != nil {
			return err
		}
		if in.Body != "" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO incident_updates (id, incident_id, status, body, created_at) VALUES (?, ?, ?, ?, ?)`, ids.New(), id, in.Status, in.Body, store.FormatTime(now)); err != nil {
				return err
			}
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, action, id, map[string]any{"title": in.Title, "status": in.Status}))
	})
	if err != nil {
		return nil, err
	}
	return s.incidents(ctx, o, time.Time{})
}

func timeOrNil(t *time.Time) any {
	if t == nil {
		return nil
	}
	return store.FormatTime(*t)
}

// DeleteIncident removes an incident and what was said about it.
func (s *Service) DeleteIncident(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	o, err := owner(p)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `DELETE FROM incidents WHERE id = ? AND owner_id = ?`, id, o)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return store.ErrNotFound
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "site.incident.delete", id, nil))
	})
}
