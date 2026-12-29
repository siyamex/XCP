package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"strings"

	"github.com/siyamex/XCP/internal/execx"
)

// Dumps of PostgreSQL databases for backups (ADR-0058).

// PgDumpPath is Ubuntu's pg_dump (postgresql-common's wrapper).
const PgDumpPath = "/usr/bin/pg_dump"

// PGDumpPrefix marks a PostgreSQL database in backup listings and restore
// lists ("pgsql:<name>"); MariaDB's go by their names alone.
const PGDumpPrefix = "pgsql:"

// dumpEntry tells which database an archive entry dumps: "mysql/<db>.sql"
// or "pgsql/<db>.sql". key is what listings show.
func dumpEntry(name string) (key, engine, db string, ok bool) {
	for _, e := range []string{"mysql", "pgsql"} {
		if rest, found := strings.CutPrefix(name, e+"/"); found {
			if db, found := strings.CutSuffix(rest, ".sql"); found && db != "" {
				if e == "pgsql" {
					return PGDumpPrefix + db, e, db, true
				}
				return db, e, db, true
			}
		}
	}
	return "", "", "", false
}

// Dump writes a plain SQL dump of a database to w: no owners or grants
// (the panel makes those), objects dropped before they are made again.
func (p *PostgreSQL) Dump(ctx context.Context, username, db string, w io.Writer) error {
	if err := CheckPGName(username, db, MaxPGDatabase); err != nil {
		return err
	}
	if err := p.ready(); err != nil {
		return err
	}
	res, err := p.Run.Run(ctx, execx.Cmd{
		Path: RunuserPath, Dir: "/", Timeout: backupMaxRuntime, Stdout: w,
		Args: []string{"-u", "postgres", "--", PgDumpPath, "--no-owner", "--no-privileges", "--clean", "--if-exists", "-d", db},
	})
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(res.Stderr)))
	}
	return nil
}

// RestoreDump runs a dump in a database as a temporary role that is a
// member of the database's owner role and nothing else, and works as it in
// the database: a dump cannot reach anything else, and what it makes
// belongs to the database.
func (p *PostgreSQL) RestoreDump(ctx context.Context, username, db string, dump io.Reader) error {
	if err := CheckPGName(username, db, MaxPGDatabase); err != nil {
		return err
	}
	if err := p.ready(); err != nil {
		return err
	}
	uid, gid, err := accountIDs(username)
	if err != nil {
		return err
	}
	b := make([]byte, 20)
	_, _ = rand.Read(b) // never fails (crypto/rand)
	role := "xcp:restore:" + hex.EncodeToString(b[:4])
	pass := hex.EncodeToString(b[4:])
	ri, oi := pgIdent(role), pgOwner(db)
	if _, err := p.sql(ctx, "postgres", fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD %s IN ROLE %s;\nALTER ROLE %s IN DATABASE %s SET role = %s;\n",
		ri, pgLit(pass), oi, ri, pgIdent(db), pgLit(PGOwnerPrefix+db))); err != nil {
		return err
	}
	defer func() { // even when the restore was canceled
		bg := context.WithoutCancel(ctx)
		_, _ = p.sql(bg, db, fmt.Sprintf("REASSIGN OWNED BY %s TO %s;\nDROP OWNED BY %s;\n", ri, oi, ri))
		_, _ = p.sql(bg, "postgres", fmt.Sprintf("DROP OWNED BY %[1]s;\nDROP ROLE %[1]s;\n", ri))
	}()
	res, err := p.Run.Run(ctx, execx.Cmd{
		Path: SystemdRunPath, Stdin: dump, Dir: "/", Timeout: backupMaxRuntime, MaxOutput: 64 << 10, // as the account: psql runs "\\!" from a dump (ADR-0244)
		Args: asAccount(username, uid, gid, p.psql(), "-X", "-q", "-v", "ON_ERROR_STOP=1", "-h", "127.0.0.1", "-U", role, "-d", db, "-f", "-"),
		Env:  clientEnv("PGPASSWORD=" + pass),
	})
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(res.Stderr)))
	}
	return nil
}
