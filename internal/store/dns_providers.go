package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// DNSProvider is an external DNS service the panel may keep zones at.
type DNSProvider struct {
	ID          string
	Name        string
	Kind        string
	TokenSealed []byte
	AccountID   string
	CreatedAt   time.Time
}

// ZoneProvider says that a zone is kept at a provider as well, and how the last sync went.
type ZoneProvider struct {
	ZoneID       string
	ProviderID   string
	RemoteZoneID string
	NameServers  []string
	LastAt       *time.Time
	LastError    string
	Records      int // pushed
	Extra        int // at the provider, not ours, left alone
	Skipped      int // of a type the provider backend does not carry
	CreatedAt    time.Time
}

const dnsProviderColumns = `id, name, kind, token_sealed, account_id, created_at`

func scanDNSProvider(s scanner) (*DNSProvider, error) {
	var p DNSProvider
	var created string
	err := s.Scan(&p.ID, &p.Name, &p.Kind, &p.TokenSealed, &p.AccountID, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.CreatedAt, err = ParseTime(created)
	return &p, err
}

// DNSProviders lists the providers.
func (db *DB) DNSProviders(ctx context.Context) ([]DNSProvider, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT `+dnsProviderColumns+` FROM dns_providers ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DNSProvider{}
	for rows.Next() {
		p, err := scanDNSProvider(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// DNSProviderByID returns one provider.
func (db *DB) DNSProviderByID(ctx context.Context, id string) (*DNSProvider, error) {
	return scanDNSProvider(db.R.QueryRowContext(ctx, `SELECT `+dnsProviderColumns+` FROM dns_providers WHERE id = ?`, id))
}

// InsertDNSProvider stores a provider.
func InsertDNSProvider(ctx context.Context, q querier, p *DNSProvider) error {
	p.CreatedAt = time.Now().UTC()
	_, err := q.ExecContext(ctx, `INSERT INTO dns_providers (`+dnsProviderColumns+`) VALUES (?, ?, ?, ?, ?, ?)`,
		p.ID, p.Name, p.Kind, p.TokenSealed, p.AccountID, FormatTime(p.CreatedAt))
	return err
}

// UpdateDNSProvider changes a provider's name, token and account.
func UpdateDNSProvider(ctx context.Context, q querier, p *DNSProvider) error {
	_, err := q.ExecContext(ctx, `UPDATE dns_providers SET name = ?, token_sealed = ?, account_id = ? WHERE id = ?`, p.Name, p.TokenSealed, p.AccountID, p.ID)
	return err
}

// DeleteDNSProvider removes a provider that no zone uses.
func DeleteDNSProvider(ctx context.Context, q querier, id string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM dns_providers WHERE id = ?`, id)
	return err
}

// ProviderZoneCounts counts the zones at each provider.
func (db *DB) ProviderZoneCounts(ctx context.Context) (map[string]int, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT provider_id, COUNT(*) FROM dns_zone_providers GROUP BY provider_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

const zoneProviderColumns = `zone_id, provider_id, remote_zone_id, name_servers, last_at, last_error, records, extra, skipped, created_at`

func scanZoneProvider(s scanner) (*ZoneProvider, error) {
	var z ZoneProvider
	var ns, created string
	var last sql.NullString
	err := s.Scan(&z.ZoneID, &z.ProviderID, &z.RemoteZoneID, &ns, &last, &z.LastError, &z.Records, &z.Extra, &z.Skipped, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(ns), &z.NameServers); err != nil {
		return nil, err
	}
	var errs [2]error
	z.LastAt, errs[0] = NullTime(last)
	z.CreatedAt, errs[1] = ParseTime(created)
	return &z, errors.Join(errs[:]...)
}

// ZoneProviderOf returns the provider a zone is kept at.
func (db *DB) ZoneProviderOf(ctx context.Context, zoneID string) (*ZoneProvider, error) {
	return scanZoneProvider(db.R.QueryRowContext(ctx, `SELECT `+zoneProviderColumns+` FROM dns_zone_providers WHERE zone_id = ?`, zoneID))
}

// AllZoneProviders lists every assignment.
func (db *DB) AllZoneProviders(ctx context.Context) ([]ZoneProvider, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT `+zoneProviderColumns+` FROM dns_zone_providers ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ZoneProvider{}
	for rows.Next() {
		z, err := scanZoneProvider(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *z)
	}
	return out, rows.Err()
}

// SetZoneProvider assigns a zone to a provider (changing it forgets the remote zone).
func SetZoneProvider(ctx context.Context, q querier, zoneID, providerID string) error {
	_, err := q.ExecContext(ctx, `INSERT INTO dns_zone_providers (zone_id, provider_id, created_at) VALUES (?, ?, ?)
		ON CONFLICT (zone_id) DO UPDATE SET provider_id = excluded.provider_id, remote_zone_id = '', name_servers = '[]', last_error = '', last_at = NULL`,
		zoneID, providerID, FormatTime(time.Now()))
	return err
}

// ClearZoneProvider takes a zone off its provider.
func ClearZoneProvider(ctx context.Context, q querier, zoneID string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM dns_zone_providers WHERE zone_id = ?`, zoneID)
	return err
}

// RecordProviderSync saves what a sync found.
func (db *DB) RecordProviderSync(ctx context.Context, z *ZoneProvider) error {
	ns, _ := json.Marshal(z.NameServers)
	var last any
	if z.LastAt != nil {
		last = FormatTime(*z.LastAt)
	}
	_, err := db.W.ExecContext(ctx, `UPDATE dns_zone_providers SET remote_zone_id = ?, name_servers = ?, last_at = ?, last_error = ?, records = ?, extra = ?, skipped = ? WHERE zone_id = ?`,
		z.RemoteZoneID, string(ns), last, z.LastError, z.Records, z.Extra, z.Skipped, z.ZoneID)
	return err
}
