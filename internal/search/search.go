// Package search finds the things a login may see by name (USR-DASH-02):
// for customers their domains, mailboxes, forwarders, databases, database
// users, FTP accounts and cron jobs; for admins and resellers their
// accounts and those accounts' domains. Pages and tools are searched in the
// browser.
package search

import (
	"context"
	"strings"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// MaxResults bounds an answer.
const MaxResults = 20

// Item is one thing found; To and Hash say where the panel shows it.
type Item struct {
	Kind   string `json:"kind"` // account, domain, mailbox, forwarder, database, db_user, ftp, cron, app
	Label  string `json:"label"`
	Detail string `json:"detail"`
	To     string `json:"to"`
	Hash   string `json:"hash,omitempty"`
}

// Service searches.
type Service struct{ db *store.DB }

// NewService returns the service.
func NewService(db *store.DB) *Service { return &Service{db: db} }

func like(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(strings.ToLower(q)) + "%"
}

type query struct {
	kind, sql, to, hash string
}

// account-scoped searches; ? is the account, then the pattern.
var userQueries = []query{
	{"domain", `SELECT name, kind FROM domains WHERE account_id = ? AND name LIKE ? ESCAPE '\' ORDER BY name LIMIT 20`, "/domains", "domains"},
	{"mailbox", `SELECT m.local_part || '@' || d.name, '' FROM mailboxes m JOIN domains d ON d.id = m.domain_id
		WHERE d.account_id = ? AND lower(m.local_part || '@' || d.name) LIKE ? ESCAPE '\' ORDER BY 1 LIMIT 20`, "/email", "mailboxes"},
	{"forwarder", `SELECT f.local_part || '@' || d.name, f.destinations FROM mail_forwarders f JOIN domains d ON d.id = f.domain_id
		WHERE d.account_id = ? AND lower(f.local_part || '@' || d.name) LIKE ? ESCAPE '\' ORDER BY 1 LIMIT 20`, "/email", "forwarders"},
	{"database", `SELECT name, '' FROM databases WHERE account_id = ? AND lower(name) LIKE ? ESCAPE '\' ORDER BY name LIMIT 20`, "/databases", "databases"},
	{"db_user", `SELECT name, '' FROM db_users WHERE account_id = ? AND lower(name) LIKE ? ESCAPE '\' ORDER BY name LIMIT 20`, "/databases", "users"},
	{"ftp", `SELECT f.name, f.home_rel FROM ftp_accounts f JOIN domains d ON d.id = f.domain_id
		WHERE d.account_id = ? AND lower(f.name) LIKE ? ESCAPE '\' ORDER BY f.name LIMIT 20`, "/ftp", ""},
	{"cron", `SELECT command, schedule FROM cron_jobs WHERE account_id = ? AND lower(command) LIKE ? ESCAPE '\' ORDER BY command LIMIT 20`, "/cron", ""},
	{"app", `SELECT url, recipe FROM app_installs WHERE account_id = ? AND lower(recipe || ' ' || url) LIKE ? ESCAPE '\' ORDER BY url LIMIT 20`, "/installer", ""},
}

// Find returns what the login may see whose name contains q (at least 2
// characters).
func (s *Service) Find(ctx context.Context, p *auth.Principal, q string) ([]Item, error) {
	if p == nil {
		return nil, apperr.ErrForbidden
	}
	q = strings.TrimSpace(q)
	out := []Item{}
	if len([]rune(q)) < 2 || len(q) > 200 {
		return out, nil
	}
	pat := like(q)
	switch p.Login.Role {
	case store.RoleUser:
		if p.Login.AccountID == "" {
			return out, nil
		}
		for _, uq := range userQueries {
			if err := s.collect(ctx, &out, uq, p.Login.AccountID, pat); err != nil {
				return nil, err
			}
		}
	case store.RoleAdmin, store.RoleReseller:
		owner := ""
		if p.Login.Role == store.RoleReseller {
			owner = p.Login.ID
		}
		if err := s.accounts(ctx, &out, owner, pat); err != nil {
			return nil, err
		}
	default:
		return nil, apperr.ErrForbidden
	}
	if len(out) > MaxResults {
		out = out[:MaxResults]
	}
	return out, nil
}

func (s *Service) collect(ctx context.Context, out *[]Item, q query, accountID, pat string) error {
	rows, err := s.db.R.QueryContext(ctx, q.sql, accountID, pat)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var label, detail string
		if err := rows.Scan(&label, &detail); err != nil {
			return err
		}
		if q.kind == "forwarder" {
			detail = strings.NewReplacer(`[`, ``, `]`, ``, `"`, ``).Replace(detail)
		}
		*out = append(*out, Item{Kind: q.kind, Label: label, Detail: detail, To: q.to, Hash: q.hash})
	}
	return rows.Err()
}

// accounts finds accounts by name, email or any of their domains; owner ""
// is every account (admins), else a reseller's.
func (s *Service) accounts(ctx context.Context, out *[]Item, owner, pat string) error {
	sql := `SELECT a.id, a.username, a.primary_domain,
		COALESCE((SELECT d.name FROM domains d WHERE d.account_id = a.id AND d.name LIKE ? ESCAPE '\' AND d.name != a.primary_domain LIMIT 1), '')
		FROM accounts a WHERE a.status != 'terminated' AND (lower(a.username) LIKE ? ESCAPE '\' OR lower(a.email) LIKE ? ESCAPE '\'
		OR a.id IN (SELECT account_id FROM domains WHERE name LIKE ? ESCAPE '\'))`
	args := []any{pat, pat, pat, pat}
	if owner != "" {
		sql += ` AND a.owner_id = ?`
		args = append(args, owner)
	}
	rows, err := s.db.R.QueryContext(ctx, sql+` ORDER BY a.username LIMIT 20`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, user, primary, other string
		if err := rows.Scan(&id, &user, &primary, &other); err != nil {
			return err
		}
		detail := primary
		if other != "" {
			detail += ", " + other
		}
		*out = append(*out, Item{Kind: "account", Label: user, Detail: detail, To: "/accounts/" + id})
	}
	return rows.Err()
}
