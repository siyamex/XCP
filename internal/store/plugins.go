package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Plugin is an installed plugin.
type Plugin struct {
	ID          string
	Name        string
	Version     string
	Description string
	Author      string
	Manifest    string // JSON
	SHA256      string
	Enabled     bool
	InstalledAt time.Time
	UpdatedAt   time.Time
}

const pluginColumns = `id, name, version, description, author, manifest, sha256, enabled, installed_at, updated_at`

func scanPlugin(s scanner) (*Plugin, error) {
	var p Plugin
	var en int
	var inst, upd string
	err := s.Scan(&p.ID, &p.Name, &p.Version, &p.Description, &p.Author, &p.Manifest, &p.SHA256, &en, &inst, &upd)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.Enabled = en != 0
	var errs [2]error
	p.InstalledAt, errs[0] = ParseTime(inst)
	p.UpdatedAt, errs[1] = ParseTime(upd)
	return &p, errors.Join(errs[:]...)
}

// Plugins lists the installed plugins.
func (db *DB) Plugins(ctx context.Context) ([]Plugin, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT `+pluginColumns+` FROM plugins ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Plugin{}
	for rows.Next() {
		p, err := scanPlugin(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// PluginByID returns a plugin; ErrNotFound if there is none.
func (db *DB) PluginByID(ctx context.Context, id string) (*Plugin, error) {
	return scanPlugin(db.R.QueryRowContext(ctx, `SELECT `+pluginColumns+` FROM plugins WHERE id = ?`, id))
}

// PutPlugin inserts a plugin, or replaces the version, manifest and archive hash of one (keeping when it was installed and whether it is on).
func PutPlugin(ctx context.Context, q querier, p *Plugin) error {
	_, err := q.ExecContext(ctx, `INSERT INTO plugins (`+pluginColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, version = excluded.version, description = excluded.description,
		author = excluded.author, manifest = excluded.manifest, sha256 = excluded.sha256, updated_at = excluded.updated_at`,
		p.ID, p.Name, p.Version, p.Description, p.Author, p.Manifest, p.SHA256, b2i(p.Enabled), FormatTime(p.InstalledAt), FormatTime(p.UpdatedAt))
	return err
}

// SetPluginEnabled switches a plugin.
func SetPluginEnabled(ctx context.Context, q querier, id string, on bool, at time.Time) error {
	res, err := q.ExecContext(ctx, `UPDATE plugins SET enabled = ?, updated_at = ? WHERE id = ?`, b2i(on), FormatTime(at), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeletePlugin removes a plugin.
func DeletePlugin(ctx context.Context, q querier, id string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM plugins WHERE id = ?`, id)
	return err
}
