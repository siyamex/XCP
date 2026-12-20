package agent

import (
	"archive/tar"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/siyamex/XCP/internal/fsx"
)

// A mailbox's calendars go into a backup as calendars/<address>/... and come back into another server's Radicale folder (ADR-0165): only the
// mailboxes named, only regular files, the backup's folder replacing what was there.
func TestCalendarsInBackups(t *testing.T) {
	src := t.TempDir()
	write := func(base, rel, content string) {
		t.Helper()
		p := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(src, "ann@a.example/cal1/.Radicale.props", `{"tag":"VCALENDAR"}`)
	write(src, "ann@a.example/cal1/ev1.ics", "BEGIN:VCALENDAR")
	write(src, "ann@a.example/book/c1.vcf", "BEGIN:VCARD")
	write(src, "bob@a.example/cal1/x.ics", "not asked for")
	if runtime.GOOS == "linux" {
		secret := filepath.Join(t.TempDir(), "shadow")
		write(filepath.Dir(secret), "shadow", "root's secret")
		if err := os.Symlink(secret, filepath.Join(src, "ann@a.example", "cal1", "link.ics")); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	ht := &hashingTar{tw: tar.NewWriter(&buf), sums: map[string]string{}}
	b := &Backups{CalendarDir: src}
	if err := b.backupCalendars(context.Background(), ht, []string{"ann@a.example", "../etc", "nobody@a.example"}); err != nil {
		t.Fatal(err)
	}
	if err := ht.tw.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"calendars/ann@a.example/cal1/ev1.ics", "calendars/ann@a.example/book/c1.vcf", "calendars/ann@a.example/cal1/.Radicale.props"} {
		if _, ok := ht.sums[name]; !ok {
			t.Errorf("%s is not in the backup: %v", name, ht.sums)
		}
	}
	for name := range ht.sums {
		if bytes.Contains([]byte(name), []byte("bob@")) || bytes.Contains([]byte(name), []byte("link.ics")) {
			t.Errorf("%s was backed up", name)
		}
	}

	dst := t.TempDir()
	write(dst, "ann@a.example/old/stale.ics", "the old server's")
	write(dst, "bob@a.example/cal1/keep.ics", "another mailbox's")
	root, err := fsx.OpenRoot(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var owned []string
	n, err := restoreCalendars(context.Background(), tar.NewReader(bytes.NewReader(buf.Bytes())), root, map[string]bool{"ann@a.example": true}, func(rel string) { owned = append(owned, rel) })
	if err != nil || n != 3 {
		t.Fatalf("restored %d: %v", n, err)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "ann@a.example", "cal1", "ev1.ics")); err != nil || string(b) != "BEGIN:VCALENDAR" {
		t.Fatalf("the event: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "ann@a.example", "old")); !os.IsNotExist(err) {
		t.Fatal("the mailbox's folder was not replaced")
	}
	if _, err := os.Stat(filepath.Join(dst, "bob@a.example", "cal1", "keep.ics")); err != nil {
		t.Fatal("another mailbox's calendars were touched")
	}
	if len(owned) == 0 {
		t.Fatal("nothing was given to Radicale's user")
	}
}
