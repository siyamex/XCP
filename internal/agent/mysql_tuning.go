package agent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/fsx"
)

// MariaDB server settings (ADM-DB-01): the admin's values for a known set
// of settings, written to their own file after xcp-install's and the remote
// access one. MariaDB restarts; if it does not come back, the old file is
// put back and it restarts again.
const (
	MySQLTuningConf = "/etc/mysql/mariadb.conf.d/92-xcp-tuning.cnf"
	mysqlStartWait  = 30 * time.Second
)

// MySQLTunable is a setting the admin may give, with its bounds; sizes are
// in MB.
type MySQLTunable struct {
	Min, Max int64
	MB       bool    // written as <n>M; MariaDB reports bytes
	Choices  []int64 // when set, the only values
}

// MySQLTunables are the settings of ADM-DB-01.
var MySQLTunables = map[string]MySQLTunable{
	"innodb_buffer_pool_size":        {Min: 32, Max: 1 << 20, MB: true},
	"innodb_log_file_size":           {Min: 16, Max: 16384, MB: true},
	"innodb_flush_log_at_trx_commit": {Choices: []int64{0, 1, 2}},
	"max_connections":                {Min: 10, Max: 10000},
	"max_allowed_packet":             {Min: 1, Max: 1024, MB: true},
	"tmp_table_size":                 {Min: 1, Max: 16384, MB: true},
	"max_heap_table_size":            {Min: 1, Max: 16384, MB: true},
	"table_open_cache":               {Min: 64, Max: 100000},
	"thread_cache_size":              {Min: 0, Max: 16384},
	"wait_timeout":                   {Min: 10, Max: 86400},
	"interactive_timeout":            {Min: 10, Max: 86400},
	"slow_query_log":                 {Choices: []int64{0, 1}},
	"long_query_time":                {Min: 0, Max: 3600},
}

// CheckMySQLTuning validates settings; the buffer pool may take at most
// 80% of the memory (memMB 0: not checked).
func CheckMySQLTuning(values map[string]int64, memMB int64) error {
	for k, v := range values {
		t, ok := MySQLTunables[k]
		switch {
		case !ok:
			return invalid("%q is not a MariaDB setting XCP manages", k)
		case t.Choices != nil && !slices.Contains(t.Choices, v):
			return invalid("%s is one of %v", k, t.Choices)
		case t.Choices == nil && (v < t.Min || v > t.Max):
			return invalid("%s is %d to %d", k, t.Min, t.Max)
		}
	}
	if pool, ok := values["innodb_buffer_pool_size"]; ok && memMB > 0 && pool > memMB*8/10 {
		return invalid("the InnoDB buffer pool may take at most 80%% of the memory (%d MB)", memMB*8/10)
	}
	return nil
}

// renderMySQLTuning renders the settings file; no settings: no file.
func renderMySQLTuning(values map[string]int64) string {
	if len(values) == 0 {
		return ""
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	b.WriteString("# Managed by XCP: MariaDB server settings from the panel (ADM-DB-01). Do not edit.\n[mysqld]\n")
	for _, k := range keys {
		v := strconv.FormatInt(values[k], 10)
		if MySQLTunables[k].MB {
			v += "M"
		}
		fmt.Fprintf(&b, "%s = %s\n", k, v)
	}
	return b.String()
}

// MemTotalMB is the server's memory in MB; 0 when unknown.
func MemTotalMB() int64 {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	return int64(parseMeminfo(b)["MemTotal"] >> 20) //nolint:gosec // G115: memory in MB fits
}

func (m *MySQL) tuningConf() string {
	if m.TuningConf != "" {
		return m.TuningConf
	}
	return MySQLTuningConf
}

// SetTuning writes the settings and restarts MariaDB when they changed. If
// MariaDB does not start with them, the old file comes back.
func (m *MySQL) SetTuning(ctx context.Context, values map[string]int64) (bool, error) {
	if _, err := os.Stat(m.Server); errors.Is(err, fs.ErrNotExist) {
		return false, ErrNotInstalled
	}
	if err := CheckMySQLTuning(values, MemTotalMB()); err != nil {
		return false, err
	}
	conf := m.tuningConf()
	content := renderMySQLTuning(values)
	m.mu.Lock()
	defer m.mu.Unlock()
	old, err := os.ReadFile(conf) //nolint:gosec // G304: a fixed path
	existed := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if string(old) == content && (existed || content == "") {
		return false, nil
	}
	dir, err := fsx.OpenRoot(filepath.Dir(conf))
	if err != nil {
		return false, err
	}
	defer dir.Close()
	put := func(b []byte, exists bool) error {
		if !exists {
			if err := dir.Remove(filepath.Base(conf)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return nil
		}
		return dir.WriteFileAtomic(filepath.Base(conf), b, 0o644)
	}
	if err := put([]byte(content), content != ""); err != nil {
		return false, err
	}
	if m.db != nil { // the restart ends the connection
		_ = m.db.Close()
		m.db = nil
	}
	if err := m.Services.Do(ctx, MySQLUnit, ActionRestart); err != nil {
		if perr := put(old, existed); perr != nil {
			return false, errors.Join(err, perr)
		}
		_ = m.Services.Do(ctx, MySQLUnit, ActionRestart)
		return false, &ValidationFailedError{Output: "MariaDB did not start with these settings, so they were not kept: " + err.Error()}
	}
	return true, nil
}

// Variables returns the values MariaDB uses now for the managed settings,
// sizes in MB.
func (m *MySQL) Variables(ctx context.Context) (map[string]int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, mysqlStartWait)
	defer cancel()
	c, err := m.conn(ctx)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	rows, err := c.QueryContext(ctx, `SELECT VARIABLE_NAME, VARIABLE_VALUE FROM information_schema.GLOBAL_VARIABLES`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var k string
		var v sql.NullString
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		k = strings.ToLower(k)
		t, ok := MySQLTunables[k]
		if !ok {
			continue
		}
		s := strings.ToUpper(v.String)
		var n int64
		switch s {
		case "ON":
			n = 1
		case "OFF":
			n = 0
		default:
			f, err := strconv.ParseFloat(s, 64)
			if err != nil {
				continue
			}
			n = int64(f)
		}
		if t.MB {
			n >>= 20
		}
		out[k] = n
	}
	return out, rows.Err()
}
