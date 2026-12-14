package agent

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/fsx"
)

func gz(t *testing.T, s string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, _ = w.Write([]byte(s))
	_ = w.Close()
	return b.Bytes()
}

const goodDump = "-- MariaDB dump 10.19\n/*!40101 SET x */;\nCREATE TABLE t (a int);\nINSERT INTO t VALUES (1);\n\n-- Dump completed on 2026-12-14\n"

func TestParseAptPolicy(t *testing.T) {
	in, c := parseAptPolicy("mariadb-server:\n  Installed: 1:10.11.8-0ubuntu0.24.04.1\n  Candidate: 1:10.11.14-0ubuntu0.24.04.1\n  Version table:\n")
	if in != "1:10.11.8-0ubuntu0.24.04.1" || c != "1:10.11.14-0ubuntu0.24.04.1" {
		t.Errorf("%q %q", in, c)
	}
	in, c = parseAptPolicy("mariadb-server:\n  Installed: (none)\n  Candidate: (none)\n")
	if in != "" || c != "" {
		t.Errorf("none: %q %q", in, c)
	}
}

func TestCheckDump(t *testing.T) {
	if err := checkDump(bytes.NewReader(gz(t, goodDump))); err != nil {
		t.Errorf("a complete dump: %v", err)
	}
	cut := goodDump[:strings.Index(goodDump, "-- Dump completed")]
	for name, b := range map[string][]byte{
		"no marker":  gz(t, cut),
		"not gzip":   []byte("plain text, not a dump"),
		"too short":  gz(t, "-- Dump completed\n"),
		"data after": gz(t, goodDump+"INSERT INTO t VALUES (2);\n"),
		"cut stream": gz(t, goodDump)[:30],
		"empty":      {},
	} {
		if err := checkDump(bytes.NewReader(b)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestUpgradeFlagRefusesCalls(t *testing.T) {
	m := &MySQL{Server: os.Args[0], Socket: "/nonexistent.sock"}
	m.upgrading.Store(true)
	if _, err := m.conn(context.Background()); !errors.Is(err, ErrUpgrading) {
		t.Fatalf("conn during an upgrade: %v", err)
	}
	if _, err := m.Status(context.Background()); !errors.Is(err, ErrUpgrading) {
		t.Fatalf("status during an upgrade: %v", err)
	}
}

func TestUpgradeRunRefusals(t *testing.T) {
	dir := t.TempDir()
	run, err := execx.NewRunner()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	m := &MySQL{Server: os.Args[0], Socket: "/nonexistent.sock", UpgradeDir: dir, Run: run, Now: func() time.Time { return now }}
	ctx := context.Background()
	for _, bad := range []string{"", "../etc/passwd", "all-databases-1.sql.gz", "/etc/passwd", "all-databases-20261214T000000Z.sql.gz.part"} {
		if _, err := m.UpgradeRun(ctx, bad); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	name := "all-databases-20261214T100000Z.sql.gz"
	if _, err := m.UpgradeRun(ctx, name); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("a dump that is not there: %v", err)
	}
	write := func(b []byte, age time.Duration) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	write(gz(t, goodDump), 25*time.Hour)
	if _, err := m.UpgradeRun(ctx, name); !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), "a day old") {
		t.Errorf("an old dump: %v", err)
	}
	write(gz(t, goodDump[:20]), time.Hour)
	if _, err := m.UpgradeRun(ctx, name); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("an incomplete dump: %v", err)
	}
	// A good, fresh dump passes the checks; the run then fails at MariaDB (there is none here), and the flag is down again.
	write(gz(t, goodDump), time.Hour)
	if _, err := m.UpgradeRun(ctx, name); err == nil || errors.Is(err, ErrInvalidRequest) {
		t.Errorf("a good dump: %v", err)
	}
	if m.upgrading.Load() || m.upgradeBusy.Load() {
		t.Error("the flags stay up after a failed run")
	}
}

func TestListAndPruneDumps(t *testing.T) {
	dir := t.TempDir()
	m := &MySQL{UpgradeDir: dir}
	base := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	for i, n := range []string{"20261210T000000Z", "20261211T000000Z", "20261212T000000Z", "20261213T000000Z", "20261214T000000Z"} {
		p := filepath.Join(dir, "all-databases-"+n+".sql.gz")
		_ = os.WriteFile(p, gz(t, goodDump), 0o600)
		_ = os.Chtimes(p, base.AddDate(0, 0, i), base.AddDate(0, 0, i))
	}
	_ = os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600)
	ds, err := m.listDumps()
	if err != nil || len(ds) != 5 || ds[0].Name != "all-databases-20261214T000000Z.sql.gz" {
		t.Fatalf("%v %v", ds, err)
	}
	root, err := openRootForTest(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	m.pruneDumps(root, "all-databases-20261214T000000Z.sql.gz")
	ds, _ = m.listDumps()
	if len(ds) != upgradeKeep || ds[len(ds)-1].Name != "all-databases-20261212T000000Z.sql.gz" {
		t.Errorf("kept %v", ds)
	}
	if _, err := os.Stat(filepath.Join(dir, "notes.txt")); err != nil {
		t.Error("another file was removed")
	}
}

func openRootForTest(dir string) (*fsx.Root, error) { return fsx.OpenRoot(dir) }
