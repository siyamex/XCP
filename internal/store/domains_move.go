package store

import (
	"context"
	"strings"
	"time"
)

// MoveDomain gives a domain to another account, with a new kind, parent and
// document root (a domain becoming an account of its own, ADR-0096). Its
// settings, certificates, mailboxes and redirects follow by the domain's ID.
func MoveDomain(ctx context.Context, q querier, id, accountID, kind, parentID, docroot string) error {
	return execOne(ctx, q, `UPDATE domains SET account_id = ?, kind = ?, parent_id = ?, docroot = ?, updated_at = ? WHERE id = ?`,
		accountID, kind, nullIfEmpty(parentID), docroot, FormatTime(time.Now().UTC()), id)
}

// MoveZones gives the DNS zones made for the given domains to another account.
func MoveZones(ctx context.Context, q querier, toAccount string, domainIDs []string) error {
	if len(domainIDs) == 0 {
		return nil
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(domainIDs)), ",")
	args := []any{toAccount, FormatTime(time.Now().UTC())}
	for _, id := range domainIDs {
		args = append(args, id)
	}
	_, err := q.ExecContext(ctx, `UPDATE dns_zones SET account_id = ?, updated_at = ? WHERE domain_id IN (`+marks+`)`, args...) //nolint:gosec // G202: only placeholders
	return err
}
