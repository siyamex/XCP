package store

import (
	"context"
	"encoding/json"
)

// StoredCert is a certificate in the admin's SSL storage (ADM-SSL-03).
type StoredCert struct {
	Certificate        // DomainID and Source are empty
	Label       string // the admin's name for it
}

const storedColumns = `id, '', '', names, issuer, not_before, not_after, cert_pem, key_enc, created_at, label`

func scanStored(s scanner) (*StoredCert, error) {
	var label string
	c, err := scanCert(scannerFunc(func(dest ...any) error { return s.Scan(append(dest, &label)...) }))
	if err != nil {
		return nil, err
	}
	return &StoredCert{Certificate: *c, Label: label}, nil
}

type scannerFunc func(dest ...any) error

func (f scannerFunc) Scan(dest ...any) error { return f(dest...) }

// PutStoredCert adds a certificate to the SSL storage.
func PutStoredCert(ctx context.Context, q querier, c *StoredCert) error {
	names, err := json.Marshal(c.Names)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `INSERT INTO ssl_store (id, label, names, issuer, not_before, not_after, cert_pem, key_enc, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, c.ID, c.Label, string(names), c.Issuer, FormatTime(c.NotBefore), FormatTime(c.NotAfter),
		c.CertPEM, c.KeyEnc, FormatTime(c.CreatedAt))
	return err
}

// StoredCerts lists the SSL storage, soonest to expire first.
func (db *DB) StoredCerts(ctx context.Context) ([]StoredCert, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT `+storedColumns+` FROM ssl_store ORDER BY not_after, label`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StoredCert
	for rows.Next() {
		c, err := scanStored(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// StoredCert returns one certificate of the SSL storage.
func (db *DB) StoredCert(ctx context.Context, id string) (*StoredCert, error) {
	return scanStored(db.R.QueryRowContext(ctx, `SELECT `+storedColumns+` FROM ssl_store WHERE id = ?`, id))
}

// DeleteStoredCert removes a certificate from the SSL storage; domains it
// was installed on keep their copy.
func DeleteStoredCert(ctx context.Context, q querier, id string) (bool, error) {
	res, err := q.ExecContext(ctx, `DELETE FROM ssl_store WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ServerDomain is a domain of an active or suspended account.
type ServerDomain struct {
	ID, Name, Username string
}

// ServerDomains lists the domains of all active and suspended accounts.
func ServerDomains(ctx context.Context, q querier) ([]ServerDomain, error) {
	rows, err := q.QueryContext(ctx, `SELECT d.id, d.name, a.username FROM domains d JOIN accounts a ON a.id = d.account_id
		WHERE a.status IN ('active', 'suspended') ORDER BY d.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ServerDomain
	for rows.Next() {
		var d ServerDomain
		if err := rows.Scan(&d.ID, &d.Name, &d.Username); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
