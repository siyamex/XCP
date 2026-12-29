package agent

import (
	"context"
	"fmt"
	"io"
)

// CopyDatabase copies one MariaDB database of an account into another of its databases, which exists already (an app's clone,
// ADR-0180). The dump names no database, so it loads into the target, as a temporary user that may use only the target.
func (b *Backups) CopyDatabase(ctx context.Context, username, from, to string) error {
	for _, db := range []string{from, to} {
		if err := CheckMySQLName(username, db, MaxDatabaseName); err != nil {
			return err
		}
	}
	if from == to {
		return invalid("a database is not copied onto itself")
	}
	if _, _, _, err := b.account(username); err != nil {
		return err
	}
	if b.MySQL == nil {
		return fmt.Errorf("the database server is not installed: %w", ErrNotInstalled)
	}
	pr, pw := io.Pipe()
	dumped := make(chan error, 1)
	go func() {
		err := b.mysqlDumpAs(ctx, from, pw, false)
		pw.CloseWithError(err)
		dumped <- err
	}()
	err := b.MySQL.runDump(ctx, b.Run, username, to, pr, true)
	pr.CloseWithError(io.ErrClosedPipe) // a load that stopped early must not leave the dump writing for ever
	derr := <-dumped
	if err != nil { // a load that failed makes the dump fail too (a broken pipe): the load's error is the one that says why
		return fmt.Errorf("load into %s: %w", to, err)
	}
	if derr != nil {
		return fmt.Errorf("dump %s: %w", from, derr)
	}
	return nil
}
