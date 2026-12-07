package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ServerIP is an extra address of the server (ADR-0043).
type ServerIP struct {
	ID        string
	Address   string // on one of the server's interfaces
	Public    string // what the world sees ('' = Address)
	Family    int    // 4 or 6
	AccountID string // "" = not dedicated
	Reseller  string // "" = the admins'; a reseller's login ID: theirs to dedicate
	MainFor   string // "" = no; a reseller's login ID: their shared address (RSL-IP-02)
	Note      string
	CreatedAt time.Time
}

// Seen is the address DNS records use: the public one behind NAT.
func (ip ServerIP) Seen() string {
	if ip.Public != "" {
		return ip.Public
	}
	return ip.Address
}

const serverIPColumns = `id, address, public, family, COALESCE(account_id, ''), COALESCE(reseller_id, ''), COALESCE(main_for, ''), note, created_at`

func scanServerIP(sc interface{ Scan(...any) error }) (*ServerIP, error) {
	var ip ServerIP
	var at string
	err := sc.Scan(&ip.ID, &ip.Address, &ip.Public, &ip.Family, &ip.AccountID, &ip.Reseller, &ip.MainFor, &ip.Note, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	ip.CreatedAt, err = ParseTime(at)
	return &ip, err
}

func queryServerIPs(ctx context.Context, q querier, query string, args ...any) ([]ServerIP, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ServerIP{}
	for rows.Next() {
		ip, err := scanServerIP(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *ip)
	}
	return out, rows.Err()
}

// ListServerIPs returns all extra addresses, IPv4 first, by address.
func ListServerIPs(ctx context.Context, q querier) ([]ServerIP, error) {
	return queryServerIPs(ctx, q, `SELECT `+serverIPColumns+` FROM server_ips ORDER BY family, address`)
}

// AccountServerIPs returns the addresses dedicated to an account.
func AccountServerIPs(ctx context.Context, q querier, accountID string) ([]ServerIP, error) {
	return queryServerIPs(ctx, q, `SELECT `+serverIPColumns+` FROM server_ips WHERE account_id = ? ORDER BY family`, accountID)
}

// ServerIPByID returns one address.
func ServerIPByID(ctx context.Context, q querier, id string) (*ServerIP, error) {
	return scanServerIP(q.QueryRowContext(ctx, `SELECT `+serverIPColumns+` FROM server_ips WHERE id = ?`, id))
}

// InsertServerIP adds an address. ErrConflict means it is there already.
func InsertServerIP(ctx context.Context, q querier, ip *ServerIP) error {
	_, err := q.ExecContext(ctx, `INSERT INTO server_ips (id, address, public, family, note, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		ip.ID, ip.Address, ip.Public, ip.Family, ip.Note, FormatTime(ip.CreatedAt))
	if uniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// DeleteServerIP removes an address that is not dedicated.
func DeleteServerIP(ctx context.Context, q querier, id string) error {
	res, err := q.ExecContext(ctx, `DELETE FROM server_ips WHERE id = ? AND account_id IS NULL`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetServerIPAccount dedicates an address to an account, or frees it
// (accountID ""). ErrConflict means the account has one of that family.
func SetServerIPAccount(ctx context.Context, q querier, id, accountID string) error {
	var acc any
	if accountID != "" {
		acc = accountID
	}
	_, err := q.ExecContext(ctx, `UPDATE server_ips SET account_id = ? WHERE id = ?`, acc, id)
	if uniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// SetServerIPReseller delegates an address to a reseller, or takes it back
// (resellerID "").
func SetServerIPReseller(ctx context.Context, q querier, id, resellerID string) error {
	var r any
	if resellerID != "" {
		r = resellerID
	}
	res, err := q.ExecContext(ctx, `UPDATE server_ips SET reseller_id = ? WHERE id = ?`, r, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ResellerServerIPs returns the addresses delegated to a reseller.
func ResellerServerIPs(ctx context.Context, q querier, resellerID string) ([]ServerIP, error) {
	return queryServerIPs(ctx, q, `SELECT `+serverIPColumns+` FROM server_ips WHERE reseller_id = ? ORDER BY family, address`, resellerID)
}

// ResellerMainIPs returns the addresses that are a reseller's shared addresses.
func ResellerMainIPs(ctx context.Context, q querier, resellerID string) ([]ServerIP, error) {
	return queryServerIPs(ctx, q, `SELECT `+serverIPColumns+` FROM server_ips WHERE main_for = ? ORDER BY family`, resellerID)
}

// SetServerIPMain makes an address a reseller's shared address, or ends that
// (resellerID ""). ErrConflict means the reseller has one of that family.
func SetServerIPMain(ctx context.Context, q querier, id, resellerID string) error {
	var r any
	if resellerID != "" {
		r = resellerID
	}
	_, err := q.ExecContext(ctx, `UPDATE server_ips SET main_for = ? WHERE id = ?`, r, id)
	if uniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// AccountWebIPs returns the addresses an account's websites are on: its
// dedicated ones and, for a family it has none of, the shared address of its
// reseller (RSL-IP-02). The main addresses of the server are the rest.
func AccountWebIPs(ctx context.Context, q querier, accountID string) ([]ServerIP, error) {
	return queryServerIPs(ctx, q, `SELECT `+serverIPColumns+` FROM server_ips WHERE account_id = ?1
		UNION ALL
		SELECT `+serverIPColumns+` FROM server_ips WHERE main_for = (SELECT owner_id FROM accounts WHERE id = ?1)
			AND family NOT IN (SELECT family FROM server_ips WHERE account_id = ?1)
		ORDER BY 4`, accountID)
}
