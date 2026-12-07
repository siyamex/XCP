package agent

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// MariaDB's process list, killing a query or a connection, and the slow
// query log (ADM-DB-03, ADR-0077).

// Bounds of what is returned.
const (
	MaxProcessInfo   = 2000    // characters of a statement shown
	MaxSlowLogRead   = 1 << 20 // bytes read from the end of the log
	MaxSlowLogReturn = 100     // entries returned, the newest first
)

// MySQLProcess is one connection of MariaDB.
type MySQLProcess struct {
	ID      int64
	User    string
	Host    string
	DB      string
	Command string
	State   string
	Info    string // the statement; empty when idle
	TimeSec int64
}

// protectedUsers are the connections that are never killed: MariaDB's own
// threads, the panel and replication.
var protectedUsers = []string{"root", "system user", "event_scheduler", "mariadb.sys", "mysql", "unauthenticated user", "debian-sys-maint", "replication"}

// CheckKillable refuses to kill a connection of MariaDB's own or the panel's.
func CheckKillable(user string) error {
	if slices.Contains(protectedUsers, strings.ToLower(user)) {
		return invalid("the connection of %q belongs to the server and is not killed", user)
	}
	return nil
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// Processes lists the connections to MariaDB, the longest running first, but
// not the panel's own.
func (m *MySQL) Processes(ctx context.Context) ([]MySQLProcess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, mysqlStartWait)
	defer cancel()
	c, err := m.conn(ctx)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	rows, err := c.QueryContext(ctx, `SELECT ID, USER, HOST, DB, COMMAND, TIME, STATE, INFO FROM information_schema.PROCESSLIST
		WHERE ID <> CONNECTION_ID() ORDER BY TIME DESC, ID LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MySQLProcess{}
	for rows.Next() {
		var p MySQLProcess
		var db, state, info sql.NullString
		if err := rows.Scan(&p.ID, &p.User, &p.Host, &db, &p.Command, &p.TimeSec, &state, &info); err != nil {
			return nil, err
		}
		p.DB, p.State, p.Info = db.String, state.String, truncate(info.String, MaxProcessInfo)
		// The panel's connection when the pool opened another one: never listed.
		if p.User == "root" && p.Host == "localhost" && p.Command == "Sleep" {
			continue
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ErrNoProcess is the error for a connection that is gone.
func ErrNoProcess(id int64) error { return invalid("connection %d is gone", id) }

// KillProcess ends a query (queryOnly: the connection stays) or a whole
// connection. The user is read first, so a connection of the server's own is
// refused even if the caller guessed its number.
func (m *MySQL) KillProcess(ctx context.Context, id int64, queryOnly bool) error {
	if id <= 0 {
		return invalid("%d is not a connection number", id)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, mysqlStartWait)
	defer cancel()
	c, err := m.conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	var user string
	err = c.QueryRowContext(ctx, `SELECT USER FROM information_schema.PROCESSLIST WHERE ID = ? AND ID <> CONNECTION_ID()`, id).Scan(&user)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoProcess(id)
	}
	if err != nil {
		return err
	}
	if err := CheckKillable(user); err != nil {
		return err
	}
	stmt := "KILL"
	if queryOnly {
		stmt = "KILL QUERY"
	}
	_, err = c.ExecContext(ctx, fmt.Sprintf("%s %d", stmt, id))
	return err
}

// SlowQuery is one entry of the slow query log.
type SlowQuery struct {
	At           int64 // unix seconds; 0: not in the entry
	User, Host   string
	DB           string
	QueryTime    float64
	LockTime     float64
	RowsSent     int64
	RowsExamined int64
	SQL          string
}

// SlowLog is the state of the slow query log and its newest entries.
type SlowLog struct {
	Enabled       bool
	File          string
	LongQueryTime float64
	Entries       []SlowQuery
	Missing       bool // enabled, but the file cannot be read yet
}

// ParseSlowLog reads the entries of a slow query log, the newest first. A
// partial first entry (the read started in the middle of the file) is dropped.
func ParseSlowLog(r io.Reader, partial bool, limit int) []SlowQuery {
	var out []SlowQuery
	var cur *SlowQuery
	var sqlLines []string
	flush := func() {
		if cur != nil {
			cur.SQL = truncate(strings.TrimSpace(strings.Join(sqlLines, "\n")), MaxProcessInfo)
			out = append(out, *cur)
		}
		cur, sqlLines = nil, nil
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "# User@Host:"):
			flush()
			cur = &SlowQuery{}
			rest := strings.TrimSpace(strings.TrimPrefix(line, "# User@Host:"))
			// "user[user] @ localhost [127.0.0.1]"
			if u, h, ok := strings.Cut(rest, " @ "); ok {
				cur.User, _, _ = strings.Cut(u, "[")
				name, ip, _ := strings.Cut(h, "[")
				cur.Host = strings.TrimSpace(name)
				if cur.Host == "" {
					cur.Host = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(ip), "]"))
				}
			}
		case cur == nil:
			// before the first entry: a header or a cut entry
		case strings.HasPrefix(line, "# Thread_id:") || strings.HasPrefix(line, "# Query_time:"):
			f := strings.Fields(strings.ReplaceAll(strings.TrimPrefix(line, "# "), ":", ": "))
			for i := 0; i+1 < len(f); i++ {
				v := f[i+1]
				switch f[i] {
				case "Schema:":
					cur.DB = v
				case "Query_time:":
					cur.QueryTime, _ = strconv.ParseFloat(v, 64)
				case "Lock_time:":
					cur.LockTime, _ = strconv.ParseFloat(v, 64)
				case "Rows_sent:":
					cur.RowsSent, _ = strconv.ParseInt(v, 10, 64)
				case "Rows_examined:":
					cur.RowsExamined, _ = strconv.ParseInt(v, 10, 64)
				}
			}
		case strings.HasPrefix(line, "#"):
			// other statistics: Time, Rows_affected, Bytes_sent, Full_scan...
		case strings.HasPrefix(line, "SET timestamp="):
			cur.At, _ = strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(line, "SET timestamp="), ";"), 10, 64)
		case strings.HasPrefix(line, "use ") && strings.HasSuffix(line, ";") && len(sqlLines) == 0:
			if cur.DB == "" {
				cur.DB = strings.Trim(strings.TrimSuffix(strings.TrimPrefix(line, "use "), ";"), "`")
			}
		default:
			sqlLines = append(sqlLines, line)
		}
	}
	flush()
	_ = partial // an entry starts at its User@Host line, so text before the first one is skipped already
	slices.Reverse(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// SlowLog returns whether the slow query log is on, and its newest entries.
func (m *MySQL) SlowLog(ctx context.Context) (SlowLog, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, mysqlStartWait)
	defer cancel()
	c, err := m.conn(ctx)
	if err != nil {
		return SlowLog{}, err
	}
	defer c.Close()
	var on, file, lqt, output sql.NullString
	err = c.QueryRowContext(ctx, `SELECT @@global.slow_query_log, @@global.slow_query_log_file, @@global.long_query_time, @@global.log_output`).Scan(&on, &file, &lqt, &output)
	if err != nil {
		return SlowLog{}, err
	}
	res := SlowLog{Enabled: on.String == "1" || strings.EqualFold(on.String, "ON"), File: file.String}
	res.LongQueryTime, _ = strconv.ParseFloat(lqt.String, 64)
	if !res.Enabled && !strings.Contains(strings.ToUpper(output.String), "FILE") {
		return res, nil
	}
	path := file.String
	if path != "" && !filepath.IsAbs(path) {
		var dir sql.NullString
		if c.QueryRowContext(ctx, `SELECT @@global.datadir`).Scan(&dir) == nil {
			path = filepath.Join(dir.String, path)
		}
	}
	f, err := os.Open(path) //nolint:gosec // G304: the file MariaDB itself writes, named by its own setting
	if errors.Is(err, fs.ErrNotExist) {
		res.Missing = res.Enabled
		return res, nil
	}
	if err != nil {
		return res, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return res, err
	}
	partial := false
	if st.Size() > MaxSlowLogRead {
		if _, err := f.Seek(st.Size()-MaxSlowLogRead, io.SeekStart); err != nil {
			return res, err
		}
		partial = true
	}
	res.Entries = ParseSlowLog(f, partial, MaxSlowLogReturn)
	return res, nil
}
