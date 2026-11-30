package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMySQLTuningCheck(t *testing.T) {
	ok := map[string]int64{"innodb_buffer_pool_size": 1024, "max_connections": 200, "slow_query_log": 1, "innodb_flush_log_at_trx_commit": 2}
	if err := CheckMySQLTuning(ok, 4096); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]map[string]int64{
		"unknown":    {"skip_grant_tables": 1},
		"bounds":     {"max_connections": 5},
		"choice":     {"innodb_flush_log_at_trx_commit": 3},
		"pool > 80%": {"innodb_buffer_pool_size": 4000},
	} {
		if err := CheckMySQLTuning(bad, 4096); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	got := renderMySQLTuning(ok)
	if want := "[mysqld]\ninnodb_buffer_pool_size = 1024M\ninnodb_flush_log_at_trx_commit = 2\nmax_connections = 200\nslow_query_log = 1\n"; !strings.HasSuffix(got, want) {
		t.Errorf("render:\n%s", got)
	}
	if renderMySQLTuning(nil) != "" {
		t.Error("no settings render a file")
	}
}

type flakyServices struct {
	fakeServices
	fail int // restarts that fail
}

func (f *flakyServices) Do(ctx context.Context, unit string, a Action) error {
	_ = f.fakeServices.Do(ctx, unit, a)
	if f.fail > 0 {
		f.fail--
		return errors.New("mariadb.service failed")
	}
	return nil
}

func TestMySQLSetTuning(t *testing.T) {
	dir := t.TempDir()
	server := filepath.Join(dir, "mariadbd")
	if err := os.WriteFile(server, nil, 0o600); err != nil { //nolint:forbidigo // test fixture
		t.Fatal(err)
	}
	svc := &flakyServices{}
	conf := filepath.Join(dir, "92-xcp-tuning.cnf")
	m := &MySQL{Server: server, TuningConf: conf, Services: svc}
	ctx := context.Background()
	if changed, err := m.SetTuning(ctx, map[string]int64{"max_connections": 300}); err != nil || !changed {
		t.Fatalf("set: %v %v", changed, err)
	}
	if b, _ := os.ReadFile(conf); !strings.Contains(string(b), "max_connections = 300\n") || len(svc.did) != 1 {
		t.Errorf("file %q, did %v", b, svc.did)
	}
	if changed, _ := m.SetTuning(ctx, map[string]int64{"max_connections": 300}); changed {
		t.Error("the same settings restarted MariaDB")
	}
	// MariaDB does not start: the old file is back and it restarts again.
	svc.fail = 1
	var vf *ValidationFailedError
	if _, err := m.SetTuning(ctx, map[string]int64{"max_connections": 400}); !errors.As(err, &vf) {
		t.Fatalf("a failed start: %v", err)
	}
	if b, _ := os.ReadFile(conf); !strings.Contains(string(b), "max_connections = 300\n") || len(svc.did) != 3 {
		t.Errorf("not rolled back: %q %v", b, svc.did)
	}
	if _, err := m.SetTuning(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(conf); !os.IsNotExist(err) {
		t.Error("no settings leave the file")
	}
}
