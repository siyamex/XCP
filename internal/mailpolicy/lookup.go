package mailpolicy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/siyamex/XCP/internal/store"
)

// DBDecider finds the sending limit of a mailbox login in the panel database:
// the mail_per_hour of its account's package.
type DBDecider struct {
	DB  *store.DB
	TTL time.Duration // how long an answer is kept; 0: a minute
	Now func() time.Time

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	key   string
	limit int64
	until time.Time
}

// Limit implements Decider.
func (d *DBDecider) Limit(ctx context.Context, login string) (string, int64, error) {
	login = strings.ToLower(strings.TrimSpace(login))
	now := time.Now()
	if d.Now != nil {
		now = d.Now()
	}
	d.mu.Lock()
	if c, ok := d.cache[login]; ok && now.Before(c.until) {
		d.mu.Unlock()
		return c.key, c.limit, nil
	}
	d.mu.Unlock()

	key, limit, err := d.find(ctx, `SELECT a.id, p.limits, h.account_id IS NOT NULL FROM mailboxes m
		JOIN domains dm ON dm.id = m.domain_id
		JOIN accounts a ON a.id = dm.account_id
		JOIN packages p ON p.id = a.package_id
		LEFT JOIN mail_holds h ON h.account_id = a.id
		WHERE lower(m.local_part) || '@' || lower(dm.name) = ?`, login)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		key = "login:" + login // not a mailbox of ours: no limit
	case err != nil:
		return "", 0, err
	}
	ttl := d.TTL
	if ttl == 0 {
		ttl = time.Minute
	}
	d.mu.Lock()
	if d.cache == nil || len(d.cache) > 10000 {
		d.cache = map[string]cached{}
	}
	d.cache[login] = cached{key, limit, now.Add(ttl)}
	d.mu.Unlock()
	return key, limit, nil
}

// find returns the key and the limit of the account a query names.
func (d *DBDecider) find(ctx context.Context, query, arg string) (key string, limit int64, err error) {
	var accountID, limitsJSON string
	var held bool
	if err := d.DB.R.QueryRowContext(ctx, query, arg).Scan(&accountID, &limitsJSON, &held); err != nil {
		return "", 0, err
	}
	var l struct {
		MailPerHour *int64 `json:"mail_per_hour"`
	}
	if err := json.Unmarshal([]byte(limitsJSON), &l); err != nil {
		return "", 0, err
	}
	switch {
	case held:
		limit = Held
	case l.MailPerHour != nil:
		limit = *l.MailPerHour
	}
	return "account:" + accountID, limit, nil
}

// Account implements Decider.
func (d *DBDecider) Account(ctx context.Context, username, senderDomain string) (string, int64, bool, error) {
	key, limit, err := d.find(ctx, `SELECT a.id, p.limits, h.account_id IS NOT NULL FROM accounts a
		JOIN packages p ON p.id = a.package_id
		LEFT JOIN mail_holds h ON h.account_id = a.id
		WHERE a.username = ?`, username)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, false, ErrNoAccount
	}
	if err != nil {
		return "", 0, false, err
	}
	for _, name := range parents(senderDomain) {
		var owner string
		err := d.DB.R.QueryRowContext(ctx, `SELECT account_id FROM domains WHERE name = ?`, name).Scan(&owner)
		if err == nil {
			return key, limit, "account:"+owner != key, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", 0, false, err
		}
	}
	return key, limit, false, nil
}
