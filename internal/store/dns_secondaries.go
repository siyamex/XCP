package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// DNSSecondary is a DNS server that pulls the panel's zones.
type DNSSecondary struct {
	ID        string
	Name      string
	Address   string // an IP address: it is told of changes and may transfer the zones
	NSName    string // its name as a name server of the zones; "" for none
	Enabled   bool
	CreatedAt time.Time
}

const secondaryColumns = `id, name, address, ns_name, enabled, created_at`

func scanSecondary(s scanner) (*DNSSecondary, error) {
	var d DNSSecondary
	var en int
	var created string
	err := s.Scan(&d.ID, &d.Name, &d.Address, &d.NSName, &en, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	d.Enabled = en != 0
	d.CreatedAt, err = ParseTime(created)
	return &d, err
}

// DNSSecondaries lists the secondaries, in the order they were added.
func (db *DB) DNSSecondaries(ctx context.Context) ([]DNSSecondary, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT `+secondaryColumns+` FROM dns_secondaries ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DNSSecondary{}
	for rows.Next() {
		d, err := scanSecondary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

// DNSSecondaryByID returns one secondary.
func (db *DB) DNSSecondaryByID(ctx context.Context, id string) (*DNSSecondary, error) {
	return scanSecondary(db.R.QueryRowContext(ctx, `SELECT `+secondaryColumns+` FROM dns_secondaries WHERE id = ?`, id))
}

// InsertDNSSecondary stores a secondary.
func InsertDNSSecondary(ctx context.Context, q querier, d *DNSSecondary) error {
	d.CreatedAt = time.Now().UTC()
	_, err := q.ExecContext(ctx, `INSERT INTO dns_secondaries (`+secondaryColumns+`) VALUES (?, ?, ?, ?, ?, ?)`,
		d.ID, d.Name, d.Address, d.NSName, b2i(d.Enabled), FormatTime(d.CreatedAt))
	return err
}

// UpdateDNSSecondary changes a secondary.
func UpdateDNSSecondary(ctx context.Context, q querier, d *DNSSecondary) error {
	_, err := q.ExecContext(ctx, `UPDATE dns_secondaries SET name = ?, address = ?, ns_name = ?, enabled = ? WHERE id = ?`, d.Name, d.Address, d.NSName, b2i(d.Enabled), d.ID)
	return err
}

// DeleteDNSSecondary removes a secondary.
func DeleteDNSSecondary(ctx context.Context, q querier, id string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM dns_secondaries WHERE id = ?`, id)
	return err
}
