package store

import (
	"context"
	"database/sql"
	"errors"
)

// AccountRedisSetting is an account's Redis (ADR-0065).
type AccountRedisSetting struct {
	Enabled  bool
	MemoryMB int
	Engine   string // redis or memcached (ADR-0240)
}

// AccountRedis returns an account's Redis setting (off, 64 MB when never set).
func AccountRedis(ctx context.Context, q querier, accountID string) (AccountRedisSetting, error) {
	r := AccountRedisSetting{MemoryMB: 64, Engine: "redis"}
	err := q.QueryRowContext(ctx, `SELECT enabled, memory_mb, engine FROM account_redis WHERE account_id = ?`, accountID).Scan(&r.Enabled, &r.MemoryMB, &r.Engine)
	if errors.Is(err, sql.ErrNoRows) {
		return r, nil
	}
	return r, err
}

// SetAccountRedis stores an account's Redis setting.
func SetAccountRedis(ctx context.Context, q querier, accountID string, r AccountRedisSetting) error {
	if r.Engine == "" {
		r.Engine = "redis"
	}
	_, err := q.ExecContext(ctx, `INSERT INTO account_redis (account_id, enabled, memory_mb, engine) VALUES (?, ?, ?, ?)
		ON CONFLICT (account_id) DO UPDATE SET enabled = excluded.enabled, memory_mb = excluded.memory_mb, engine = excluded.engine`, accountID, r.Enabled, r.MemoryMB, r.Engine)
	return err
}
