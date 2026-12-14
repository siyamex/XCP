package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Branding is an owner's white-label settings (ADR-0046).
type Branding struct {
	OwnerID      string
	ProductName  string
	Color        string
	Footer       string
	LoginMessage string
	CustomCSS    string
	Links        string // JSON list of {label, url}
	HelpURL      string // where the help links of the pages point; "" for none
	PanelHost    string // a reseller's own panel host name; "" for none
	PanelStatus  string // pending, ok, failed or skipped, from the last certificate run
	PanelDetail  string
	Logo         []byte
	LogoType     string
	Favicon      []byte
	FaviconType  string
	UpdatedAt    time.Time
}

// BrandingOf returns an owner's branding; ErrNotFound if it has none.
func BrandingOf(ctx context.Context, q querier, ownerID string) (*Branding, error) {
	var b Branding
	var at string
	err := q.QueryRowContext(ctx, `SELECT owner_id, product_name, color, footer, login_message, custom_css,
		logo, logo_type, favicon, favicon_type, updated_at, links, panel_host, panel_host_status, panel_host_detail, help_url FROM branding WHERE owner_id = ?`, ownerID).
		Scan(&b.OwnerID, &b.ProductName, &b.Color, &b.Footer, &b.LoginMessage, &b.CustomCSS, &b.Logo, &b.LogoType, &b.Favicon, &b.FaviconType, &at, &b.Links, &b.PanelHost, &b.PanelStatus, &b.PanelDetail, &b.HelpURL)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	b.UpdatedAt, err = ParseTime(at)
	return &b, err
}

// PutBranding stores an owner's branding.
func PutBranding(ctx context.Context, q querier, b *Branding) error {
	_, err := q.ExecContext(ctx, `INSERT INTO branding (owner_id, product_name, color, footer, login_message, custom_css,
		logo, logo_type, favicon, favicon_type, updated_at, links, panel_host, help_url) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (owner_id) DO UPDATE SET product_name = excluded.product_name, color = excluded.color,
		footer = excluded.footer, login_message = excluded.login_message, custom_css = excluded.custom_css,
		logo = excluded.logo, logo_type = excluded.logo_type, favicon = excluded.favicon,
		favicon_type = excluded.favicon_type, updated_at = excluded.updated_at, links = excluded.links, panel_host = excluded.panel_host, help_url = excluded.help_url`,
		b.OwnerID, b.ProductName, b.Color, b.Footer, b.LoginMessage, b.CustomCSS,
		nilIfEmpty(b.Logo), b.LogoType, nilIfEmpty(b.Favicon), b.FaviconType, FormatTime(b.UpdatedAt), linksOrEmpty(b.Links), b.PanelHost, b.HelpURL)
	if uniqueViolation(err) {
		return ErrConflict
	}
	return err
}

func nilIfEmpty(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

func linksOrEmpty(s string) string {
	if s == "" {
		return "[]"
	}
	return s
}

// BrandingByPanelHost returns the branding whose panel host name is host; ErrNotFound if none.
func BrandingByPanelHost(ctx context.Context, q querier, host string) (*Branding, error) {
	if host == "" {
		return nil, ErrNotFound
	}
	var owner string
	err := q.QueryRowContext(ctx, `SELECT owner_id FROM branding WHERE panel_host = ?`, host).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return BrandingOf(ctx, q, owner)
}

// PanelHostOwner is an owner and the panel host name it asked for.
type PanelHostOwner struct{ OwnerID, Host string }

// PanelHosts lists the panel host names resellers have set.
func PanelHosts(ctx context.Context, q querier) ([]PanelHostOwner, error) {
	rows, err := q.QueryContext(ctx, `SELECT owner_id, panel_host FROM branding WHERE panel_host <> '' ORDER BY owner_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PanelHostOwner
	for rows.Next() {
		var o PanelHostOwner
		if err := rows.Scan(&o.OwnerID, &o.Host); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// SetPanelHostStatus records how the last certificate run went for an owner's panel host name.
func SetPanelHostStatus(ctx context.Context, q querier, ownerID, status, detail string) error {
	_, err := q.ExecContext(ctx, `UPDATE branding SET panel_host_status = ?, panel_host_detail = ? WHERE owner_id = ?`, status, detail, ownerID)
	return err
}

// PanelHostCert is the certificate of a reseller's panel host name.
type PanelHostCert struct {
	OwnerID   string
	Hostname  string
	CertPEM   string
	KeyEnc    []byte
	NotAfter  time.Time
	CreatedAt time.Time
}

// PanelHostCertOf returns an owner's certificate; ErrNotFound if it has none.
func PanelHostCertOf(ctx context.Context, q querier, ownerID string) (*PanelHostCert, error) {
	return scanPanelCert(q.QueryRowContext(ctx, `SELECT owner_id, hostname, cert_pem, key_enc, not_after, created_at FROM panel_host_certs WHERE owner_id = ?`, ownerID))
}

// PanelHostCertByHost returns the certificate for a host name; ErrNotFound if none.
func PanelHostCertByHost(ctx context.Context, q querier, host string) (*PanelHostCert, error) {
	return scanPanelCert(q.QueryRowContext(ctx, `SELECT owner_id, hostname, cert_pem, key_enc, not_after, created_at FROM panel_host_certs WHERE hostname = ?`, host))
}

func scanPanelCert(s scanner) (*PanelHostCert, error) {
	var c PanelHostCert
	var na, ca string
	err := s.Scan(&c.OwnerID, &c.Hostname, &c.CertPEM, &c.KeyEnc, &na, &ca)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var errs [2]error
	c.NotAfter, errs[0] = ParseTime(na)
	c.CreatedAt, errs[1] = ParseTime(ca)
	return &c, errors.Join(errs[:]...)
}

// PutPanelHostCert stores an owner's certificate, replacing the old one.
func PutPanelHostCert(ctx context.Context, q querier, c *PanelHostCert) error {
	c.CreatedAt = time.Now().UTC()
	_, err := q.ExecContext(ctx, `INSERT INTO panel_host_certs (owner_id, hostname, cert_pem, key_enc, not_after, created_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (owner_id) DO UPDATE SET hostname = excluded.hostname, cert_pem = excluded.cert_pem, key_enc = excluded.key_enc,
		not_after = excluded.not_after, created_at = excluded.created_at`,
		c.OwnerID, c.Hostname, c.CertPEM, c.KeyEnc, FormatTime(c.NotAfter), FormatTime(c.CreatedAt))
	return err
}

// DeletePanelHostCert removes an owner's certificate.
func DeletePanelHostCert(ctx context.Context, q querier, ownerID string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM panel_host_certs WHERE owner_id = ?`, ownerID)
	return err
}
