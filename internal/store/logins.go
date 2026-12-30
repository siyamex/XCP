package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// ErrConflict is returned when a unique value (like a username) is taken.
var ErrConflict = errors.New("store: already exists")

// Login roles.
const (
	RoleAdmin    = "admin"
	RoleReseller = "reseller"
	RoleUser     = "user"
	RoleSubuser  = "subuser"
)

// Login statuses.
const (
	LoginActive    = "active"
	LoginSuspended = "suspended"
	LoginLocked    = "locked"
)

// Login is a panel identity (admin, reseller, user or sub-user).
type Login struct {
	ID                 string
	Username           string
	Role               string
	PasswordHash       string
	TOTPSecretEnc      []byte
	TOTPPendingEnc     []byte
	TOTPLastStep       int64
	Status             string
	Email              string
	Locale             string
	MustChangePassword bool
	OwnerID            string
	AccountID          string
	CreatedAt          time.Time
	UpdatedAt          time.Time
	LastLoginAt        *time.Time
	// Permissions are the areas of the panel a sub-user may use (role
	// subuser); nil for every other login. The panel's router lets a
	// sub-user through to the services as a customer of the account, so a
	// Login with Permissions != nil is a sub-user whatever its Role says.
	Permissions []string
	// StaffAreas are the areas of the admin's panel a staff login (role admin)
	// may use; nil for a full admin and for every other login (ADR-0089).
	StaffAreas []string
}

// TOTPEnabled reports whether 2FA is active for the login.
func (l *Login) TOTPEnabled() bool { return len(l.TOTPSecretEnc) > 0 }

const loginColumns = `id, username, role, password_hash, totp_secret_enc, totp_pending_enc, totp_last_step,
	status, email, locale, must_change_password, COALESCE(owner_id, ''), COALESCE(account_id, ''),
	created_at, updated_at, last_login_at, permissions, staff_areas`

func scanLogin(s scanner) (*Login, error) {
	var (
		l                Login
		created, updated string
		lastLogin        sql.NullString
		perms, staff     sql.NullString
	)
	err := s.Scan(&l.ID, &l.Username, &l.Role, &l.PasswordHash, &l.TOTPSecretEnc, &l.TOTPPendingEnc, &l.TOTPLastStep,
		&l.Status, &l.Email, &l.Locale, &l.MustChangePassword, &l.OwnerID, &l.AccountID, &created, &updated, &lastLogin, &perms, &staff)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var errs [3]error
	l.CreatedAt, errs[0] = ParseTime(created)
	l.UpdatedAt, errs[1] = ParseTime(updated)
	l.LastLoginAt, errs[2] = NullTime(lastLogin)
	if perms.Valid && perms.String != "" {
		if err := json.Unmarshal([]byte(perms.String), &l.Permissions); err != nil {
			errs = [3]error{errs[0], errs[1], errors.Join(errs[2], err)}
		}
	}
	if l.Role == RoleAdmin && staff.Valid && staff.String != "" {
		if err := json.Unmarshal([]byte(staff.String), &l.StaffAreas); err != nil {
			return nil, err
		}
		if l.StaffAreas == nil {
			l.StaffAreas = []string{}
		}
	}
	if l.Role == RoleSubuser && l.Permissions == nil {
		l.Permissions = []string{} // a sub-user with nothing granted is still a sub-user
	}
	return &l, errors.Join(errs[:]...)
}

type scanner interface{ Scan(...any) error }

// querier is satisfied by *sql.DB and *sql.Tx.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Querier is querier for other packages: a *sql.DB or a *sql.Tx.
type Querier = querier

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// CreateLogin inserts l (ID, Username, Role, PasswordHash must be set).
// q may be db.W or a transaction.
func CreateLogin(ctx context.Context, q querier, l *Login) error {
	now := time.Now().UTC()
	if l.Status == "" {
		l.Status = LoginActive
	}
	if l.Locale == "" {
		l.Locale = "en"
	}
	l.CreatedAt, l.UpdatedAt = now, now
	var perms any
	if l.Role == RoleSubuser {
		b, _ := json.Marshal(append([]string{}, l.Permissions...))
		perms = string(b)
	}
	var staff any
	if l.Role == RoleAdmin && l.StaffAreas != nil {
		b, _ := json.Marshal(append([]string{}, l.StaffAreas...))
		staff = string(b)
	}
	_, err := q.ExecContext(ctx, `INSERT INTO logins (id, username, role, password_hash, status, email, locale,
		must_change_password, owner_id, account_id, created_at, updated_at, permissions, staff_areas)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		l.ID, l.Username, l.Role, l.PasswordHash, l.Status, l.Email, l.Locale, l.MustChangePassword,
		nullIfEmpty(l.OwnerID), nullIfEmpty(l.AccountID), FormatTime(now), FormatTime(now), perms, staff)
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed: logins.username") {
		return ErrConflict
	}
	return err
}

// LoginByUsername returns the login with that username.
func (db *DB) LoginByUsername(ctx context.Context, username string) (*Login, error) {
	return scanLogin(db.R.QueryRowContext(ctx, `SELECT `+loginColumns+` FROM logins WHERE username = ?`, username))
}

// AdminLoginsByEmail returns the admin logins (staff included) with that email, ignoring case.
func (db *DB) AdminLoginsByEmail(ctx context.Context, email string) ([]Login, error) {
	return db.loginsByEmail(ctx, true, email)
}

// CustomerLoginsByEmail returns the logins that are not an admin's with that email, ignoring case.
func (db *DB) CustomerLoginsByEmail(ctx context.Context, email string) ([]Login, error) {
	return db.loginsByEmail(ctx, false, email)
}

func (db *DB) loginsByEmail(ctx context.Context, admins bool, email string) ([]Login, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT `+loginColumns+` FROM logins WHERE (role = 'admin') = ? AND email != '' AND LOWER(email) = LOWER(?)`, admins, email)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Login
	for rows.Next() {
		l, err := scanLogin(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *l)
	}
	return out, rows.Err()
}

// LoginByID returns the login with that ID.
func (db *DB) LoginByID(ctx context.Context, id string) (*Login, error) {
	return scanLogin(db.R.QueryRowContext(ctx, `SELECT `+loginColumns+` FROM logins WHERE id = ?`, id))
}

// CountLogins returns how many logins exist (0 means the panel needs its first admin).
func (db *DB) CountLogins(ctx context.Context) (int, error) {
	var n int
	err := db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM logins`).Scan(&n)
	return n, err
}

func execOne(ctx context.Context, q querier, query string, args ...any) error {
	res, err := q.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetLoginPassword replaces the password hash.
func SetLoginPassword(ctx context.Context, q querier, id, hash string, mustChange bool) error {
	return execOne(ctx, q, `UPDATE logins SET password_hash = ?, must_change_password = ?, updated_at = ? WHERE id = ?`,
		hash, mustChange, FormatTime(time.Now()), id)
}

// SetLoginMustChange sets or clears the forced password change, keeping the password.
func SetLoginMustChange(ctx context.Context, q querier, id string, mustChange bool) error {
	return execOne(ctx, q, `UPDATE logins SET must_change_password = ?, updated_at = ? WHERE id = ?`,
		mustChange, FormatTime(time.Now()), id)
}

// SetLoginTOTP sets the active and pending TOTP secrets (nil clears) and resets the replay counter.
func SetLoginTOTP(ctx context.Context, q querier, id string, secretEnc, pendingEnc []byte) error {
	return execOne(ctx, q, `UPDATE logins SET totp_secret_enc = ?, totp_pending_enc = ?, totp_last_step = 0,
		updated_at = ? WHERE id = ?`, secretEnc, pendingEnc, FormatTime(time.Now()), id)
}

// AdvanceTOTPStep records a used TOTP step. It returns false if the step was
// already used (or an earlier one is newer), which makes code replay
// impossible even with two concurrent logins.
func (db *DB) AdvanceTOTPStep(ctx context.Context, id string, step int64) (bool, error) {
	res, err := db.W.ExecContext(ctx, `UPDATE logins SET totp_last_step = ? WHERE id = ? AND totp_last_step < ?`, step, id, step)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// TouchLastLogin records a successful login time.
func (db *DB) TouchLastLogin(ctx context.Context, id string, t time.Time) error {
	return execOne(ctx, db.W, `UPDATE logins SET last_login_at = ? WHERE id = ?`, FormatTime(t), id)
}

// ReplaceRecoveryCodes deletes old recovery codes and stores new hashes.
func ReplaceRecoveryCodes(ctx context.Context, q querier, loginID string, hashes [][]byte) error {
	if _, err := q.ExecContext(ctx, `DELETE FROM recovery_codes WHERE login_id = ?`, loginID); err != nil {
		return err
	}
	for _, h := range hashes {
		if _, err := q.ExecContext(ctx, `INSERT INTO recovery_codes (login_id, code_hash) VALUES (?, ?)`, loginID, h); err != nil {
			return err
		}
	}
	return nil
}

// UseRecoveryCode marks an unused code as used. It returns false if no
// unused code matches.
func (db *DB) UseRecoveryCode(ctx context.Context, loginID string, hash []byte) (bool, error) {
	res, err := db.W.ExecContext(ctx, `UPDATE recovery_codes SET used_at = ? WHERE login_id = ? AND code_hash = ? AND used_at IS NULL`,
		FormatTime(time.Now()), loginID, hash)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// UnusedRecoveryCodes counts the login's remaining recovery codes.
func (db *DB) UnusedRecoveryCodes(ctx context.Context, loginID string) (int, error) {
	var n int
	err := db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM recovery_codes WHERE login_id = ? AND used_at IS NULL`, loginID).Scan(&n)
	return n, err
}

// LoginPrefs returns a login's preferences, JSON ("{}" when none).
func (db *DB) LoginPrefs(ctx context.Context, id string) (string, error) {
	var p string
	err := db.R.QueryRowContext(ctx, `SELECT prefs FROM logins WHERE id = ?`, id).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return p, err
}

// SetLoginPrefs stores a login's preferences (JSON).
func (db *DB) SetLoginPrefs(ctx context.Context, id, prefs string) error {
	_, err := db.W.ExecContext(ctx, `UPDATE logins SET prefs = ? WHERE id = ?`, prefs, id)
	return err
}

// AdminsWithout2FA returns the user names of the active admins that have
// neither an authenticator app nor a passkey (a passkey is a second factor
// too, ADR-0048).
func (db *DB) AdminsWithout2FA(ctx context.Context) ([]string, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT username FROM logins l
		WHERE role = ? AND status = ? AND (totp_secret_enc IS NULL OR LENGTH(totp_secret_enc) = 0)
		AND NOT EXISTS (SELECT 1 FROM passkeys p WHERE p.login_id = l.id) ORDER BY username`, RoleAdmin, LoginActive)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// IsSubUser reports whether the login is a sub-user of an account.
func (l *Login) IsSubUser() bool { return l.Permissions != nil }

// ListSubUsers returns an account's sub-users by name.
func (db *DB) ListSubUsers(ctx context.Context, accountID string) ([]Login, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT `+loginColumns+` FROM logins
		WHERE account_id = ? AND role = 'subuser' ORDER BY username`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Login
	for rows.Next() {
		l, err := scanLogin(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *l)
	}
	return out, rows.Err()
}

// SetLoginPermissions sets what a sub-user may use.
func SetLoginPermissions(ctx context.Context, q querier, id string, perms []string) error {
	b, _ := json.Marshal(append([]string{}, perms...))
	return execOne(ctx, q, `UPDATE logins SET permissions = ?, updated_at = ? WHERE id = ? AND role = 'subuser'`, string(b), FormatTime(time.Now()), id)
}

// DeleteSubUser removes a sub-user; its sessions, API tokens and passkeys go with it.
func DeleteSubUser(ctx context.Context, q querier, accountID, id string) error {
	return execOne(ctx, q, `DELETE FROM logins WHERE id = ? AND account_id = ? AND role = 'subuser'`, id, accountID)
}

// CountSubUsers returns how many sub-users an account has.
func CountSubUsers(ctx context.Context, q querier, accountID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM logins WHERE account_id = ? AND role = 'subuser'`, accountID).Scan(&n)
	return n, err
}

// IsStaff reports a login of role admin that may use only some areas.
func (l *Login) IsStaff() bool { return l.Role == RoleAdmin && l.StaffAreas != nil }

// SetStaffAreas changes the areas of a staff login. ErrNotFound: not a staff login.
func SetStaffAreas(ctx context.Context, q querier, id string, areas []string) error {
	b, err := json.Marshal(append([]string{}, areas...))
	if err != nil {
		return err
	}
	res, err := q.ExecContext(ctx, `UPDATE logins SET staff_areas = ?, updated_at = ? WHERE id = ? AND role = ? AND staff_areas IS NOT NULL`,
		string(b), FormatTime(time.Now().UTC()), id, RoleAdmin)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// StaffLogins returns the staff logins, by name.
func (db *DB) StaffLogins(ctx context.Context) ([]Login, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT `+loginColumns+` FROM logins WHERE role = ? AND staff_areas IS NOT NULL ORDER BY username`, RoleAdmin)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Login
	for rows.Next() {
		l, err := scanLogin(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *l)
	}
	return out, rows.Err()
}

// DeleteStaffLogin removes a staff login (and what hangs on it by foreign keys).
func DeleteStaffLogin(ctx context.Context, q querier, id string) error {
	if err := DeleteLoginSessions(ctx, q, id, nil); err != nil {
		return err
	}
	return execOne(ctx, q, `DELETE FROM logins WHERE id = ? AND role = ? AND staff_areas IS NOT NULL`, id, RoleAdmin)
}
