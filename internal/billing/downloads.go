package billing

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
)

// MaxDownload is the largest file a store offers (ADR-0234).
const (
	MaxDownload  = 25 << 20
	maxDownloads = 100
)

// Download is a file a store offers its customers.
type Download struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	FileName    string    `json:"file_name"`
	Size        int64     `json:"size"`
	PackageID   string    `json:"package_id"`
	AddonID     string    `json:"addon_id"`
	CreatedAt   time.Time `json:"created_at"`
}

// DownloadInput describes a new file; the file itself is the request body.
type DownloadInput struct {
	Title, Description, FileName, PackageID, AddonID string
}

var unsafeFileName = regexp.MustCompile(`[^\p{L}\p{N} ._()+-]`)

func cleanFileName(n string) string {
	n = strings.TrimSpace(unsafeFileName.ReplaceAllString(filepath.Base(strings.ReplaceAll(n, `\`, "/")), "_"))
	if n == "" || n == "." || n == ".." {
		n = "file"
	}
	if r := []rune(n); len(r) > 100 {
		n = string(r[len(r)-100:])
	}
	return n
}

const downloadCols = `id, title, description, file_name, size, package_id, addon_id, created_at`

func (s *Service) queryDownloads(ctx context.Context, where string, args ...any) ([]Download, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT `+downloadCols+` FROM downloads WHERE `+where+` ORDER BY title`, args...) //nolint:gosec // G202: where is one of this file's constants
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Download{}
	for rows.Next() {
		var d Download
		var at string
		if err := rows.Scan(&d.ID, &d.Title, &d.Description, &d.FileName, &d.Size, &d.PackageID, &d.AddonID, &at); err != nil {
			return nil, err
		}
		d.CreatedAt, _ = store.ParseTime(at)
		out = append(out, d)
	}
	return out, rows.Err()
}

// Downloads lists the store's files, for staff.
func (s *Service) Downloads(ctx context.Context, p *auth.Principal) ([]Download, error) {
	ctx, err := scope(ctx, p)
	if err != nil {
		return nil, err
	}
	return s.queryDownloads(ctx, `seller_id = ?`, sellerOf(ctx))
}

// AddDownload stores a file read from body.
func (s *Service) AddDownload(ctx context.Context, c auth.Client, p *auth.Principal, in DownloadInput, body io.Reader) (Download, error) {
	ctx, err := scope(ctx, p)
	if err != nil {
		return Download{}, err
	}
	d := Download{ID: ids.New(), Title: strings.TrimSpace(in.Title), Description: strings.TrimSpace(in.Description), FileName: cleanFileName(in.FileName), PackageID: in.PackageID, AddonID: in.AddonID, CreatedAt: s.now()}
	if d.Title == "" || !plainText(d.Title, 100) {
		return Download{}, bad("title", "a title of up to 100 characters")
	}
	if !plainText(d.Description, 1000) {
		return Download{}, bad("description", "up to 1000 characters of plain text")
	}
	if d.PackageID != "" {
		if pl, err := s.plans(ctx, false, d.PackageID); err != nil || len(pl) == 0 {
			return Download{}, bad("package_id", "a package of this store")
		}
	}
	if d.AddonID != "" {
		var n int
		if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM store_addons WHERE id = ?`, d.AddonID).Scan(&n); err != nil {
			return Download{}, err
		}
		if n == 0 || sellerOf(ctx) != "" {
			return Download{}, bad("addon_id", "an add-on of the admins' store")
		}
	}
	data, err := io.ReadAll(io.LimitReader(body, MaxDownload+1))
	if err != nil {
		return Download{}, err
	}
	if len(data) == 0 || len(data) > MaxDownload {
		return Download{}, bad("file", "1 byte to 25 MiB")
	}
	d.Size = int64(len(data))
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM downloads WHERE seller_id = ?`, sellerOf(ctx)).Scan(&n); err != nil {
			return err
		}
		if n >= maxDownloads {
			return apperr.NewConflict("limit_reached", "at most 100 downloads")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO downloads (id, seller_id, title, description, file_name, size, data, package_id, addon_id, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			d.ID, sellerOf(ctx), d.Title, d.Description, d.FileName, d.Size, data, d.PackageID, d.AddonID, store.FormatTime(d.CreatedAt)); err != nil {
			return err
		}
		e := event(c, p, "store.download_add", d.ID, map[string]any{"title": d.Title, "file": d.FileName, "size": d.Size})
		e.TargetType = "download"
		return s.audit.RecordTx(ctx, tx, e)
	})
	return d, err
}

// DeleteDownload removes a file.
func (s *Service) DeleteDownload(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	ctx, err := scope(ctx, p)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := execOne(ctx, tx, `DELETE FROM downloads WHERE id = ? AND seller_id = ?`, id, sellerOf(ctx)); err != nil {
			return err
		}
		e := event(c, p, "store.download_delete", id, nil)
		e.TargetType = "download"
		return s.audit.RecordTx(ctx, tx, e)
	})
}

// myDownloadsWhere is what a customer may fetch: their store's files for any package or theirs, and for no
// add-on or one they have.
const myDownloadsWhere = `seller_id = ? AND (package_id = '' OR package_id = (SELECT package_id FROM accounts WHERE id = ?))
	AND (addon_id = '' OR addon_id IN (SELECT addon_id FROM account_addons WHERE account_id = ? AND state = 'active'))`

// MyDownloads lists the files the customer may fetch.
func (s *Service) MyDownloads(ctx context.Context, p *auth.Principal) ([]Download, error) {
	if err := customerOnly(p); err != nil {
		return nil, err
	}
	acc := p.Login.AccountID
	ctx = s.byAccount(ctx, acc)
	return s.queryDownloads(ctx, myDownloadsWhere, sellerOf(ctx), acc, acc)
}

// MyDownload returns one of them, with its bytes.
func (s *Service) MyDownload(ctx context.Context, p *auth.Principal, id string) (string, []byte, error) {
	if err := customerOnly(p); err != nil {
		return "", nil, err
	}
	acc := p.Login.AccountID
	ctx = s.byAccount(ctx, acc)
	var name string
	var data []byte
	err := s.db.R.QueryRowContext(ctx, `SELECT file_name, data FROM downloads WHERE id = ? AND `+myDownloadsWhere, id, sellerOf(ctx), acc, acc).Scan(&name, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, store.ErrNotFound
	}
	return name, data, err
}
