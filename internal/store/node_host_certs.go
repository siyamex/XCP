package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// NodeHostCert is the certificate of a node's host name (ADR-0159).
type NodeHostCert struct {
	NodeID   string
	Hostname string
	NotAfter time.Time
	CertPEM  string
	KeyEnc   []byte
}

// NodeHostCertificate returns a node's host name certificate; ErrNotFound if it has none.
func (db *DB) NodeHostCertificate(ctx context.Context, nodeID string) (*NodeHostCert, error) {
	var c NodeHostCert
	var notAfter string
	err := db.R.QueryRowContext(ctx, `SELECT node_id, hostname, not_after, cert_pem, key_enc FROM node_host_certs WHERE node_id = ?`, nodeID).
		Scan(&c.NodeID, &c.Hostname, &notAfter, &c.CertPEM, &c.KeyEnc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	c.NotAfter, err = ParseTime(notAfter)
	return &c, err
}

// PutNodeHostCertificate stores a node's host name certificate, replacing the one it had.
func PutNodeHostCertificate(ctx context.Context, q querier, c *NodeHostCert) error {
	_, err := q.ExecContext(ctx, `INSERT INTO node_host_certs (node_id, hostname, not_after, cert_pem, key_enc, created_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (node_id) DO UPDATE SET hostname = excluded.hostname, not_after = excluded.not_after, cert_pem = excluded.cert_pem,
		key_enc = excluded.key_enc, created_at = excluded.created_at`,
		c.NodeID, c.Hostname, FormatTime(c.NotAfter), c.CertPEM, c.KeyEnc, FormatTime(time.Now().UTC()))
	return err
}
