package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Account statuses.
const (
	AccountCreating    = "creating"
	AccountActive      = "active"
	AccountSuspended   = "suspended"
	AccountTerminating = "terminating"
	AccountError       = "error"
)

// UID range for hosting accounts (system users stay below 10000).
const (
	FirstAccountUID = 10000
	LastAccountUID  = 59999
)

// Account is a hosting account.
type Account struct {
	ID            string
	Username      string
	UID           int
	OwnerID       string
	PackageID     string
	PrimaryDomain string
	Email         string
	PHPVersion    string // "" = server default
	Status        string
	StatusDetail  string
	Demo          bool   // read-only for its own logins (ADR-0102)
	NodeID        string // the node it lives on; "" is this server (ADR-0119)
	DBServerID    string // the external MariaDB server its databases are on; "" is this server's own (ADR-0118)
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

const accountColumns = `id, username, uid, COALESCE(owner_id, ''), package_id, primary_domain, email,
	php_version, status, status_detail, created_at, updated_at, demo, db_server_id, node_id`

func scanAccount(s scanner) (*Account, error) {
	var (
		a                Account
		created, updated string
	)
	err := s.Scan(&a.ID, &a.Username, &a.UID, &a.OwnerID, &a.PackageID, &a.PrimaryDomain, &a.Email,
		&a.PHPVersion, &a.Status, &a.StatusDetail, &created, &updated, &a.Demo, &a.DBServerID, &a.NodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var errs [2]error
	a.CreatedAt, errs[0] = ParseTime(created)
	a.UpdatedAt, errs[1] = ParseTime(updated)
	return &a, errors.Join(errs[:]...)
}

// AccountFilter narrows ListAccounts.
type AccountFilter struct {
	OwnerID string // "" = admin-owned accounts only; "*" = all owners
	Search  string // matches username or primary domain
	Status  string
}

// ListAccounts returns accounts, newest first.
func (db *DB) ListAccounts(ctx context.Context, f AccountFilter) ([]Account, error) {
	q := `SELECT ` + accountColumns + ` FROM accounts WHERE 1 = 1`
	var args []any
	if f.OwnerID != "*" {
		q += ` AND COALESCE(owner_id, '') = ?`
		args = append(args, f.OwnerID)
	}
	if s := strings.TrimSpace(f.Search); s != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(s)) + "%"
		q += ` AND (username LIKE ? ESCAPE '\' OR primary_domain LIKE ? ESCAPE '\')`
		args = append(args, like, like)
	}
	if f.Status != "" {
		q += ` AND status = ?`
		args = append(args, f.Status)
	}
	rows, err := db.R.QueryContext(ctx, q+` ORDER BY created_at DESC, id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Account
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// AccountByID returns one account.
func (db *DB) AccountByID(ctx context.Context, id string) (*Account, error) {
	return scanAccount(db.R.QueryRowContext(ctx, `SELECT `+accountColumns+` FROM accounts WHERE id = ?`, id))
}

// NextAccountUID returns the lowest free UID above the highest one in use.
// Call it inside the transaction that inserts the account.
func NextAccountUID(ctx context.Context, q querier) (int, error) {
	var maxUID sql.NullInt64
	if err := q.QueryRowContext(ctx, `SELECT MAX(uid) FROM accounts`).Scan(&maxUID); err != nil {
		return 0, err
	}
	next := FirstAccountUID
	if maxUID.Valid {
		next = int(maxUID.Int64) + 1
	}
	if next > LastAccountUID {
		return 0, errors.New("store: no account UIDs left")
	}
	return next, nil
}

// InsertAccount adds a new account. ErrConflict means the username or primary domain is taken.
func InsertAccount(ctx context.Context, q querier, a *Account) error {
	now := time.Now().UTC()
	a.CreatedAt, a.UpdatedAt = now, now
	_, err := q.ExecContext(ctx, `INSERT INTO accounts (id, username, uid, owner_id, package_id, primary_domain,
		email, php_version, status, status_detail, created_at, updated_at, db_server_id, node_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.Username, a.UID, nullIfEmpty(a.OwnerID), a.PackageID, a.PrimaryDomain, a.Email,
		a.PHPVersion, a.Status, a.StatusDetail, FormatTime(now), FormatTime(now), a.DBServerID, a.NodeID)
	if uniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// UpdateAccount saves package, email, status and detail.
func UpdateAccount(ctx context.Context, q querier, a *Account) error {
	a.UpdatedAt = time.Now().UTC()
	return execOne(ctx, q, `UPDATE accounts SET package_id = ?, email = ?, php_version = ?, status = ?, status_detail = ?,
		updated_at = ? WHERE id = ?`, a.PackageID, a.Email, a.PHPVersion, a.Status, a.StatusDetail, FormatTime(a.UpdatedAt), a.ID)
}

// MoveAccount gives an account to another owner ("" = the admins) with one
// of that owner's packages; loginOwner becomes the owner of its login.
func MoveAccount(ctx context.Context, q querier, id, ownerID, packageID, loginOwner string) error {
	now := FormatTime(time.Now())
	if err := execOne(ctx, q, `UPDATE accounts SET owner_id = ?, package_id = ?, updated_at = ? WHERE id = ?`,
		nullIfEmpty(ownerID), packageID, now, id); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `UPDATE logins SET owner_id = ?, updated_at = ? WHERE account_id = ? AND role IN (?, ?)`,
		nullIfEmpty(loginOwner), now, id, RoleUser, RoleSubuser)
	return err
}

// SetAccountStatus changes only the status fields.
func (db *DB) SetAccountStatus(ctx context.Context, id, status, detail string) error {
	return execOne(ctx, db.W, `UPDATE accounts SET status = ?, status_detail = ?, updated_at = ? WHERE id = ?`,
		status, detail, FormatTime(time.Now()), id)
}

// DeleteAccount removes the account row and its logins.
func DeleteAccount(ctx context.Context, q querier, id string) error {
	if _, err := q.ExecContext(ctx, `DELETE FROM logins WHERE account_id = ?`, id); err != nil {
		return err
	}
	return execOne(ctx, q, `DELETE FROM accounts WHERE id = ?`, id)
}

// AccountLogin returns the account's own panel login (role user).
func (db *DB) AccountLogin(ctx context.Context, accountID string) (*Login, error) {
	return scanLogin(db.R.QueryRowContext(ctx, `SELECT `+loginColumns+` FROM logins
		WHERE account_id = ? AND role = 'user'`, accountID))
}

// SetLoginStatus sets a login's status (active, suspended, locked).
func SetLoginStatus(ctx context.Context, q querier, id, status string) error {
	return execOne(ctx, q, `UPDATE logins SET status = ?, updated_at = ? WHERE id = ?`, status, FormatTime(time.Now()), id)
}

// UsernameTaken reports whether a login or an account already uses name.
func UsernameTaken(ctx context.Context, q querier, name string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM logins WHERE username = ?) +
		(SELECT COUNT(*) FROM accounts WHERE username = ?)`, name, name).Scan(&n)
	return n > 0, err
}

// PackageInUse reports how many accounts use a package.
func PackageInUse(ctx context.Context, q querier, packageID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE package_id = ?`, packageID).Scan(&n)
	return n, err
}

// AccountByUsername returns the account with this name.
func (db *DB) AccountByUsername(ctx context.Context, username string) (*Account, error) {
	return scanAccount(db.R.QueryRowContext(ctx, `SELECT `+accountColumns+` FROM accounts WHERE username = ?`, username))
}

// RenameAccount gives an account's rows its new name: the account, its own login and
// its backups (whose file names carry it; files maps old names to new ones).
func RenameAccount(ctx context.Context, q querier, id, oldName, newName string, files map[string]string) error {
	if err := execOne(ctx, q, `UPDATE accounts SET username = ?, updated_at = ? WHERE id = ? AND username = ?`,
		newName, FormatTime(time.Now().UTC()), id, oldName); err != nil {
		return err
	}
	if _, err := q.ExecContext(ctx, `UPDATE logins SET username = ? WHERE account_id = ? AND username = ?`, newName, id, oldName); err != nil {
		return err
	}
	for from, to := range files {
		if _, err := q.ExecContext(ctx, `UPDATE backups SET username = ?, file = ? WHERE account_id = ? AND file = ?`, newName, to, id, from); err != nil {
			return err
		}
	}
	_, err := q.ExecContext(ctx, `UPDATE backups SET username = ? WHERE account_id = ?`, newName, id)
	return err
}

// SetAccountDemo turns the read-only demo mode of an account on or off.
func SetAccountDemo(ctx context.Context, q querier, id string, demo bool) error {
	return execOne(ctx, q, `UPDATE accounts SET demo = ?, updated_at = ? WHERE id = ?`, demo, FormatTime(time.Now().UTC()), id)
}

// AccountNodeID is the node an account lives on, read through q (a transaction sees an account made in it).
func AccountNodeID(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, accountID string,
) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT node_id FROM accounts WHERE id = ?`, accountID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}

// SetAccountNode records the node an account lives on ("" is this server): the one place that changes it after the account was made.
func SetAccountNode(ctx context.Context, q querier, id, nodeID string) error {
	return execOne(ctx, q, `UPDATE accounts SET node_id = ?, updated_at = ? WHERE id = ?`, nodeID, FormatTime(time.Now().UTC()), id)
}

// MoveBlockers lists what an account has that does not work on a node yet (ADR-0119, ADR-0120), in words for the admin.
func MoveBlockers(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, accountID string,
) ([]string, error) {
	var out []string
	for _, c := range []struct{ what, query string }{
		{"mailboxes", `SELECT COUNT(*) FROM mailboxes m JOIN domains d ON d.id = m.domain_id WHERE d.account_id = ?`},
		{"email forwarders", `SELECT COUNT(*) FROM mail_forwarders m JOIN domains d ON d.id = m.domain_id WHERE d.account_id = ?`},
		{"mailing lists", `SELECT COUNT(*) FROM mailing_lists WHERE account_id = ?`},
		{"certificates", `SELECT COUNT(*) FROM certificates c JOIN domains d ON d.id = c.domain_id WHERE d.account_id = ?`},
		{"PostgreSQL databases", `SELECT COUNT(*) FROM databases WHERE engine = '` + EnginePG + `' AND account_id = ?`},
	} {
		var n int
		if err := q.QueryRowContext(ctx, c.query, accountID).Scan(&n); err != nil {
			return nil, err
		}
		if n > 0 {
			out = append(out, c.what)
		}
	}
	return out, nil
}

// SetAccountDBServer records the MariaDB server an account's databases are on ("" is this server's own).
func SetAccountDBServer(ctx context.Context, q querier, id, server string) error {
	return execOne(ctx, q, `UPDATE accounts SET db_server_id = ?, updated_at = ? WHERE id = ?`, server, FormatTime(time.Now().UTC()), id)
}
