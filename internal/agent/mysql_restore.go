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

// RestoreDump runs a database dump as a temporary MariaDB user that has
// every privilege on that one database and nothing else, then drops the
// user. db has been checked by CheckMySQLName: only a-z, 0-9 and _.
func (m *MySQL) RestoreDump(ctx context.Context, run *execx.Runner, username, db string, dump io.Reader) error {
	return m.runDump(ctx, run, username, db, dump, false)
}

// runDump is RestoreDump; with selectDB the client starts in the database,
// for dumps that do not name one. The client runs as the account (ADR-0244).
func (m *MySQL) runDump(ctx context.Context, run *execx.Runner, username, db string, dump io.Reader, selectDB bool) error {
	uid, gid, err := accountIDs(username)
	if err != nil {
		return err
	}
	c, err := m.conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	b := make([]byte, 20)
	_, _ = rand.Read(b) // never fails (crypto/rand)
	user, pass := "xcprestore"+hex.EncodeToString(b[:4]), hex.EncodeToString(b[4:])
	host := m.clientHost(ctx)
	if _, err := c.ExecContext(ctx, fmt.Sprintf("CREATE USER '%s'@'%s' IDENTIFIED BY '%s'", user, host, pass)); err != nil {
		return err
	}
	defer func() { // even when the restore was canceled
		_, _ = c.ExecContext(context.WithoutCancel(ctx), fmt.Sprintf("DROP USER IF EXISTS '%s'@'%s'", user, host))
	}()
	if _, err := c.ExecContext(ctx, fmt.Sprintf("GRANT ALL PRIVILEGES ON `%s`.* TO '%s'@'%s'", db, user, host)); err != nil {
		return err
	}
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(stripDefiners(pw, dump)) }()
	args := []string{"--protocol=SOCKET", "--socket=" + m.Socket, "--user=" + user}
	if serverOf(ctx) != "" { // an external server: over the network as the temporary user, with the server's certificate checked
		flags, _, done, err := m.remoteClient(ctx, user, pass)
		if err != nil {
			return err
		}
		defer done()
		args = flags
	}
	args = append(args, mariadbDumpFlags...)
	if selectDB {
		args = append(args, "--database="+db)
	}
	res, err := run.Run(ctx, execx.Cmd{
		Path: SystemdRunPath, Stdin: pr, Timeout: backupMaxRuntime, MaxOutput: 64 << 10,
		Args: asAccount(username, uid, gid, append([]string{MariaDBClientPath}, args...)...),
		Env:  clientEnv("MYSQL_PWD=" + pass),
	})
	pr.Close()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(res.Stderr)))
	}
	return nil
}
