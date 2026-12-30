package agent

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
)

// AdminerFile is the database tool PostgreSQL accounts sign in to (ADR-0257).
const AdminerFile = "/usr/share/xcp/adminer/adminer.php"

// Signon creates a temporary role that works as the owner of each of the account's databases, valid for SignonTTL, and a one-time ticket
// for Adminer to sign in as it. It returns the ticket's ID.
func (p *PostgreSQL) Signon(ctx context.Context, username string, databases []string) (string, error) {
	if err := checkPGAccountName(username); err != nil {
		return "", err
	}
	for _, d := range databases {
		if err := CheckPGName(username, d, MaxPGDatabase); err != nil {
			return "", err
		}
	}
	if err := p.ready(); err != nil {
		return "", err
	}
	if _, err := os.Stat(p.Adminer); err != nil {
		return "", fmt.Errorf("the PostgreSQL tool (Adminer) is not installed: %w", ErrNotInstalled)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	expires := now.Add(SignonTTL)
	name := signonName(username, expires, randomString(6, lowerAlnum))
	password := randomString(32, lowerAlnum+"ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	if _, err := p.sql(ctx, "postgres", pgSignonScript(name, password, expires, databases)); err != nil {
		return "", err
	}
	return writeTicket(p.TicketDir, p.TicketUser, signonTicket{User: name, Password: password, Expires: now.Add(ticketTTL).Unix(), Databases: databases})
}

func pgSignonScript(name, password string, expires time.Time, databases []string) string {
	var b strings.Builder
	r := pgIdent(name)
	fmt.Fprintf(&b, "BEGIN;\nCREATE ROLE %s WITH LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION CONNECTION LIMIT 20 PASSWORD %s VALID UNTIL %s;\n",
		r, pgLit(ScramVerifier(password)), pgLit(expires.UTC().Format(time.RFC3339)))
	for _, d := range databases {
		fmt.Fprintf(&b, "GRANT %s TO %s;\nALTER ROLE %s IN DATABASE %s SET role = %s;\n", pgOwner(d), r, r, pgIdent(d), pgLit(PGOwnerPrefix+d))
	}
	b.WriteString("COMMIT;\n")
	return b.String()
}

// ExpireSignons drops the sign-on roles that have expired and reports how many. Unused tickets go with MySQL.ExpireSignons.
func (p *PostgreSQL) ExpireSignons(ctx context.Context) (int, error) {
	if p.ready() != nil {
		return 0, nil // not installed, or off: a role cannot sign in, and goes once it is on
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	return p.dropSignons(ctx, ssoPrefix, func(name string) bool {
		exp, ok := signonExpiry(name)
		return !ok || exp.After(now)
	})
}

// dropSignons drops the sign-on roles whose name starts with prefix, except those keep says to keep. What such a role owns, which it does
// only if its user left the owner role with SET ROLE, goes to the database's owner.
func (p *PostgreSQL) dropSignons(ctx context.Context, prefix string, keep func(name string) bool) (int, error) {
	out, err := p.sql(ctx, "postgres", "SELECT r.rolname, coalesce(d.datname, '') FROM pg_roles r LEFT JOIN pg_db_role_setting s ON s.setrole = r.oid"+
		" LEFT JOIN pg_database d ON d.oid = s.setdatabase WHERE r.rolname LIKE "+pgLit(strings.ReplaceAll(prefix, "_", `\_`)+"%")+" ORDER BY 1, 2;\n")
	if err != nil {
		return 0, err
	}
	dbs := map[string][]string{}
	for line := range strings.SplitSeq(out, "\n") {
		name, db, _ := strings.Cut(strings.TrimRight(line, "\r"), "\t")
		if !strings.HasPrefix(name, prefix) || keep(name) {
			continue
		}
		dbs[name] = append(dbs[name], db)
	}
	n := 0
	for _, name := range sortedKeys(dbs) {
		r := pgIdent(name)
		if _, err := p.sql(ctx, "postgres", "ALTER ROLE "+r+" NOLOGIN;\nSELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = "+pgLit(name)+";\n"); err != nil {
			return n, err
		}
		for _, d := range dbs[name] {
			if d == "" {
				continue
			}
			if _, err := p.sql(ctx, d, "REASSIGN OWNED BY "+r+" TO "+pgOwner(d)+";\nDROP OWNED BY "+r+";\n"); err != nil {
				return n, err
			}
		}
		if _, err := p.sql(ctx, "postgres", "DROP ROLE "+r+";\n"); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
