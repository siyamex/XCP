package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// DBServer is an external MariaDB server (ADM-DB-06). Password is sealed.
type DBServer struct {
	ID         string
	Name       string
	Host       string
	Port       int
	AdminUser  string
	Password   string
	CA         string
	ClientHost string
	IsDefault  bool
	CreatedAt  time.Time
}

const dbServerColumns = `id, name, host, port, admin_user, password, ca, client_host, is_default, created_at`

func scanDBServer(s scanner) (*DBServer, error) {
	var d DBServer
	var def int
	var created string
	err := s.Scan(&d.ID, &d.Name, &d.Host, &d.Port, &d.AdminUser, &d.Password, &d.CA, &d.ClientHost, &def, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	d.IsDefault = def != 0
	d.CreatedAt, err = ParseTime(created)
	return &d, err
}

// DBServers lists the external servers.
func (db *DB) DBServers(ctx context.Context) ([]DBServer, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT `+dbServerColumns+` FROM db_servers ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DBServer{}
	for rows.Next() {
		d, err := scanDBServer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

// DBServerByID returns a server; ErrNotFound if there is none.
func (db *DB) DBServerByID(ctx context.Context, id string) (*DBServer, error) {
	return scanDBServer(db.R.QueryRowContext(ctx, `SELECT `+dbServerColumns+` FROM db_servers WHERE id = ?`, id))
}

// DefaultDBServerID is the server new accounts get; "" is this server's own.
func (db *DB) DefaultDBServerID(ctx context.Context) (string, error) {
	var id string
	err := db.R.QueryRowContext(ctx, `SELECT id FROM db_servers WHERE is_default = 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// InsertDBServer stores a server.
func InsertDBServer(ctx context.Context, q querier, d *DBServer) error {
	d.CreatedAt = time.Now().UTC()
	_, err := q.ExecContext(ctx, `INSERT INTO db_servers (`+dbServerColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, d.Name, d.Host, d.Port, d.AdminUser, d.Password, d.CA, d.ClientHost, b2i(d.IsDefault), FormatTime(d.CreatedAt))
	if uniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// UpdateDBServer saves a server's fields (its id and creation time stay).
func UpdateDBServer(ctx context.Context, q querier, d *DBServer) error {
	_, err := q.ExecContext(ctx, `UPDATE db_servers SET name = ?, host = ?, port = ?, admin_user = ?, password = ?, ca = ?, client_host = ? WHERE id = ?`,
		d.Name, d.Host, d.Port, d.AdminUser, d.Password, d.CA, d.ClientHost, d.ID)
	if uniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// SetDefaultDBServer makes one server the default (or none: id empty).
func SetDefaultDBServer(ctx context.Context, q querier, id string) error {
	if _, err := q.ExecContext(ctx, `UPDATE db_servers SET is_default = 0 WHERE is_default = 1`); err != nil {
		return err
	}
	if id == "" {
		return nil
	}
	res, err := q.ExecContext(ctx, `UPDATE db_servers SET is_default = 1 WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteDBServer removes a server's record.
func DeleteDBServer(ctx context.Context, q querier, id string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM db_servers WHERE id = ?`, id)
	return err
}

// AccountsOnDBServer counts the accounts whose databases are on a server.
func (db *DB) AccountsOnDBServer(ctx context.Context, id string) (int, error) {
	var n int
	err := db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE db_server_id = ?`, id).Scan(&n)
	return n, err
}

type dbServerKey struct{}

// WithDBServer carries the server of an account's databases through a job that has only the account's name (the removal when an account
// is terminated or renamed).
func WithDBServer(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, dbServerKey{}, id)
}

// DBServerFrom is the server WithDBServer set; "" is this server's own.
func DBServerFrom(ctx context.Context) string {
	id, _ := ctx.Value(dbServerKey{}).(string)
	return id
}
