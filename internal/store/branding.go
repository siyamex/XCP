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
		logo, logo_type, favicon, favicon_type, updated_at, links FROM branding WHERE owner_id = ?`, ownerID).
		Scan(&b.OwnerID, &b.ProductName, &b.Color, &b.Footer, &b.LoginMessage, &b.CustomCSS, &b.Logo, &b.LogoType, &b.Favicon, &b.FaviconType, &at, &b.Links)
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
		logo, logo_type, favicon, favicon_type, updated_at, links) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (owner_id) DO UPDATE SET product_name = excluded.product_name, color = excluded.color,
		footer = excluded.footer, login_message = excluded.login_message, custom_css = excluded.custom_css,
		logo = excluded.logo, logo_type = excluded.logo_type, favicon = excluded.favicon,
		favicon_type = excluded.favicon_type, updated_at = excluded.updated_at, links = excluded.links`,
		b.OwnerID, b.ProductName, b.Color, b.Footer, b.LoginMessage, b.CustomCSS,
		nilIfEmpty(b.Logo), b.LogoType, nilIfEmpty(b.Favicon), b.FaviconType, FormatTime(b.UpdatedAt), linksOrEmpty(b.Links))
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
