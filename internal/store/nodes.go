package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Node statuses.
const (
	NodePending = "pending" // made, not reached yet
	NodeOnline  = "online"
	NodeOffline = "offline" // did not answer
	NodeRefused = "refused" // answered, but not as this panel's node (its certificate, its version)
)

// Node is another server whose agent the panel calls.
type Node struct {
	ID          string
	Name        string
	Address     string
	PublicIP    string
	Status      string
	Detail      string
	Version     string
	Hostname    string
	Outbound    bool // the node dials the panel (behind NAT); Address is then the panel's address as the node reaches it
	Group       string
	MaxAccounts int // 0: no limit
	CreatedAt   time.Time
	LastSeenAt  *time.Time
}

const nodeColumns = `id, name, address, public_ip, status, detail, version, hostname, outbound, created_at, last_seen_at, group_name, max_accounts`

func scanNode(s scanner) (*Node, error) {
	var n Node
	var created string
	var seen sql.NullString
	err := s.Scan(&n.ID, &n.Name, &n.Address, &n.PublicIP, &n.Status, &n.Detail, &n.Version, &n.Hostname, &n.Outbound, &created, &seen, &n.Group, &n.MaxAccounts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var errs [2]error
	n.CreatedAt, errs[0] = ParseTime(created)
	n.LastSeenAt, errs[1] = NullTime(seen)
	return &n, errors.Join(errs[:]...)
}

// Nodes lists the nodes.
func (db *DB) Nodes(ctx context.Context) ([]Node, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT `+nodeColumns+` FROM nodes ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Node{}
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *n)
	}
	return out, rows.Err()
}

// NodeByID returns a node; ErrNotFound if there is none.
func (db *DB) NodeByID(ctx context.Context, id string) (*Node, error) {
	return scanNode(db.R.QueryRowContext(ctx, `SELECT `+nodeColumns+` FROM nodes WHERE id = ?`, id))
}

// CountNodes counts the nodes.
func (db *DB) CountNodes(ctx context.Context) (int, error) {
	var n int
	err := db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes`).Scan(&n)
	return n, err
}

// InsertNode stores a node.
func InsertNode(ctx context.Context, q querier, n *Node) error {
	n.CreatedAt = time.Now().UTC()
	if n.Status == "" {
		n.Status = NodePending
	}
	_, err := q.ExecContext(ctx, `INSERT INTO nodes (id, name, address, public_ip, status, detail, version, hostname, outbound, created_at, group_name, max_accounts) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		n.ID, n.Name, n.Address, n.PublicIP, n.Status, n.Detail, n.Version, n.Hostname, n.Outbound, FormatTime(n.CreatedAt), n.Group, n.MaxAccounts)
	if uniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// UpdateNode saves a node's name, address, public IP, group and capacity.
func UpdateNode(ctx context.Context, q querier, n *Node) error {
	_, err := q.ExecContext(ctx, `UPDATE nodes SET name = ?, address = ?, public_ip = ?, outbound = ?, group_name = ?, max_accounts = ? WHERE id = ?`,
		n.Name, n.Address, n.PublicIP, n.Outbound, n.Group, n.MaxAccounts, n.ID)
	if uniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// SetNodeHealth records what the last look at a node found.
func (db *DB) SetNodeHealth(ctx context.Context, id, status, detail, version, hostname string, seen *time.Time) error {
	var at any
	if seen != nil {
		at = FormatTime(*seen)
	}
	_, err := db.W.ExecContext(ctx, `UPDATE nodes SET status = ?, detail = ?, version = CASE WHEN ? != '' THEN ? ELSE version END,
		hostname = CASE WHEN ? != '' THEN ? ELSE hostname END, last_seen_at = COALESCE(?, last_seen_at) WHERE id = ?`,
		status, detail, version, version, hostname, hostname, at, id)
	return err
}

// DeleteNode removes a node's record.
func DeleteNode(ctx context.Context, q querier, id string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM nodes WHERE id = ?`, id)
	return err
}

// AccountsOnNode counts the accounts that live on a node.
func (db *DB) AccountsOnNode(ctx context.Context, id string) (int, error) {
	var n int
	err := db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE node_id = ?`, id).Scan(&n)
	return n, err
}

// PickNode is the online node of a group with the fewest accounts that is below its limit; ErrNotFound if none is.
func (db *DB) PickNode(ctx context.Context, group string) (string, error) {
	var id string
	err := db.R.QueryRowContext(ctx, `SELECT id FROM (SELECT n.id, n.name, n.max_accounts, (SELECT COUNT(*) FROM accounts a WHERE a.node_id = n.id) AS cnt
		FROM nodes n WHERE n.group_name = ? AND n.status = ?) WHERE max_accounts = 0 OR cnt < max_accounts ORDER BY cnt, name LIMIT 1`, group, NodeOnline).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}

// NodePKI is the panel's authority for nodes and its own client certificate (PEM; the keys are sealed).
type NodePKI struct {
	CACert, CAKey, ClientCert, ClientKey string
}

// NodePKI returns the authority; ErrNotFound before the first node is made.
func (db *DB) NodePKI(ctx context.Context) (*NodePKI, error) {
	var p NodePKI
	err := db.R.QueryRowContext(ctx, `SELECT ca_cert, ca_key, client_cert, client_key FROM node_pki WHERE id = 1`).Scan(&p.CACert, &p.CAKey, &p.ClientCert, &p.ClientKey)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &p, err
}

// PutNodePKI stores the authority once; a second call keeps the first.
func PutNodePKI(ctx context.Context, q querier, p *NodePKI) error {
	_, err := q.ExecContext(ctx, `INSERT OR IGNORE INTO node_pki (id, ca_cert, ca_key, client_cert, client_key, created_at) VALUES (1, ?, ?, ?, ?, ?)`,
		p.CACert, p.CAKey, p.ClientCert, p.ClientKey, FormatTime(time.Now().UTC()))
	return err
}

type nodeKey struct{}

// WithNode names the node an account-level agent call must go to (and "" the controller), for jobs that have only a user name and no account
// row to look it up by (a rename, a termination).
func WithNode(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, nodeKey{}, id)
}

// NodeFrom is the node WithNode set; ok is false when none was.
func NodeFrom(ctx context.Context) (id string, ok bool) {
	id, ok = ctx.Value(nodeKey{}).(string)
	return id, ok
}

// UpdateNodeClient replaces the certificate and (sealed) key the panel dials nodes with.
func UpdateNodeClient(ctx context.Context, q querier, cert, sealedKey string) error {
	return execOne(ctx, q, `UPDATE node_pki SET client_cert = ?, client_key = ? WHERE id = 1`, cert, sealedKey)
}
