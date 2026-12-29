package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// DDNSHost is a dynamic DNS host (ADR-0070).
type DDNSHost struct {
	ID           string
	AccountID    string
	ZoneID       string
	Name         string // fully qualified
	TokenHash    string
	TTL          uint32
	Enabled      bool
	IP4, IP6     string
	LastUpdateAt *time.Time
	LastSource   string
	CreatedAt    time.Time
}

const ddnsColumns = `id, account_id, zone_id, name, token_hash, ttl, enabled, ip4, ip6, last_update_at, last_source, created_at`

func scanDDNS(s scanner) (*DDNSHost, error) {
	var (
		h       DDNSHost
		last    sql.NullString
		created string
	)
	err := s.Scan(&h.ID, &h.AccountID, &h.ZoneID, &h.Name, &h.TokenHash, &h.TTL, &h.Enabled, &h.IP4, &h.IP6, &last, &h.LastSource, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if h.CreatedAt, err = ParseTime(created); err != nil {
		return nil, err
	}
	h.LastUpdateAt, err = NullTime(last)
	return &h, err
}

// InsertDDNSHost adds a host; ErrConflict: the name has one already, or the token hash is taken.
func InsertDDNSHost(ctx context.Context, q querier, h *DDNSHost) error {
	_, err := q.ExecContext(ctx, `INSERT INTO ddns_hosts (id, account_id, zone_id, name, token_hash, ttl, enabled, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, h.ID, h.AccountID, h.ZoneID, h.Name, h.TokenHash, h.TTL, h.Enabled, FormatTime(h.CreatedAt))
	if uniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// DDNSHostByID returns one host.
func DDNSHostByID(ctx context.Context, q querier, id string) (*DDNSHost, error) {
	return scanDDNS(q.QueryRowContext(ctx, `SELECT `+ddnsColumns+` FROM ddns_hosts WHERE id = ?`, id))
}

// DDNSHostByToken returns the host a token hash belongs to.
func DDNSHostByToken(ctx context.Context, q querier, hash string) (*DDNSHost, error) {
	return scanDDNS(q.QueryRowContext(ctx, `SELECT `+ddnsColumns+` FROM ddns_hosts WHERE token_hash = ?`, hash))
}

// ListDDNSHosts returns an account's hosts by name.
func ListDDNSHosts(ctx context.Context, q querier, accountID string) ([]DDNSHost, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+ddnsColumns+` FROM ddns_hosts WHERE account_id = ? ORDER BY name`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DDNSHost
	for rows.Next() {
		h, err := scanDDNS(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *h)
	}
	return out, rows.Err()
}

// CountDDNSHosts returns how many hosts an account has.
func CountDDNSHosts(ctx context.Context, q querier, accountID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM ddns_hosts WHERE account_id = ?`, accountID).Scan(&n)
	return n, err
}

// SetDDNSToken replaces a host's token hash.
func SetDDNSToken(ctx context.Context, q querier, id, hash string) error {
	return execOne(ctx, q, `UPDATE ddns_hosts SET token_hash = ? WHERE id = ?`, hash, id)
}

// SetDDNSEnabled switches a host on or off.
func SetDDNSEnabled(ctx context.Context, q querier, id string, on bool) error {
	return execOne(ctx, q, `UPDATE ddns_hosts SET enabled = ? WHERE id = ?`, on, id)
}

// SetDDNSTTL sets the TTL of a host's records.
func SetDDNSTTL(ctx context.Context, q querier, id string, ttl uint32) error {
	return execOne(ctx, q, `UPDATE ddns_hosts SET ttl = ? WHERE id = ?`, ttl, id)
}

// SetDDNSAddresses records what a host's records say now, and where the change came from.
func SetDDNSAddresses(ctx context.Context, q querier, id, ip4, ip6, source string, at time.Time) error {
	return execOne(ctx, q, `UPDATE ddns_hosts SET ip4 = ?, ip6 = ?, last_source = ?, last_update_at = ? WHERE id = ?`,
		ip4, ip6, source, FormatTime(at), id)
}

// DeleteDDNSHost removes a host (its records stay).
func DeleteDDNSHost(ctx context.Context, q querier, id string) error {
	return execOne(ctx, q, `DELETE FROM ddns_hosts WHERE id = ?`, id)
}

// DDNSUpdate is one change of a host's addresses (ADR-0239).
type DDNSUpdate struct {
	At     time.Time `json:"at"`
	Source string    `json:"source"`
	IP4    string    `json:"ip4"`
	IP6    string    `json:"ip6"`
}

// AddDDNSUpdate records a change and keeps only the newest 50 of the host.
func AddDDNSUpdate(ctx context.Context, q querier, hostID, ip4, ip6, source string, at time.Time) error {
	if _, err := q.ExecContext(ctx, `INSERT INTO ddns_updates (host_id, at, source, ip4, ip6) VALUES (?, ?, ?, ?, ?)`,
		hostID, FormatTime(at), source, ip4, ip6); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `DELETE FROM ddns_updates WHERE host_id = ? AND id NOT IN
		(SELECT id FROM ddns_updates WHERE host_id = ? ORDER BY id DESC LIMIT 50)`, hostID, hostID)
	return err
}

// DDNSUpdates returns a host's changes, newest first.
func DDNSUpdates(ctx context.Context, q querier, hostID string) ([]DDNSUpdate, error) {
	rows, err := q.QueryContext(ctx, `SELECT at, source, ip4, ip6 FROM ddns_updates WHERE host_id = ? ORDER BY id DESC`, hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DDNSUpdate{}
	for rows.Next() {
		var u DDNSUpdate
		var at string
		if err := rows.Scan(&at, &u.Source, &u.IP4, &u.IP6); err != nil {
			return nil, err
		}
		if u.At, err = ParseTime(at); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
