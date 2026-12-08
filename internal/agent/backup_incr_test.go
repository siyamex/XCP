package agent

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/fsx"

	"github.com/klauspost/compress/zstd"
)

type ent struct {
	name, body string
	dir        bool
}

// writeArchive makes a backup file the way Create lays it out.
func writeBackup(t *testing.T, root, user, name string, inc *BackupIncremental, list []string, ents []ent) {
	t.Helper()
	dir := filepath.Join(root, user)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw, _ := zstd.NewWriter(&buf)
	ht := &hashingTar{tw: tar.NewWriter(zw), sums: map[string]string{}}
	now := time.Date(2026, 11, 2, 1, 0, 0, 0, time.UTC)
	file := func(n, body string) {
		if err := ht.file(n, 0o600, now, int64(len(body)), strings.NewReader(body)); err != nil {
			t.Fatal(err)
		}
	}
	file("account.json", `{"from":"`+name+`"}`)
	if inc != nil {
		j, _ := json.Marshal(inc)
		file(backupIncrName, string(j))
		file(backupListName, strings.Join(list, "\x00")+"\x00")
	}
	for _, e := range ents {
		if e.dir {
			if err := ht.tw.WriteHeader(&tar.Header{Name: e.name, Typeflag: tar.TypeDir, Mode: 0o755, ModTime: now, Format: tar.FormatPAX}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := ht.tw.WriteHeader(&tar.Header{Name: e.name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(e.body)), ModTime: now, Format: tar.FormatPAX}); err != nil {
			t.Fatal(err)
		}
		_, _ = ht.tw.Write([]byte(e.body))
		ht.sums[e.name] = sumOf(e.body)
	}
	m, _ := json.Marshal(BackupManifest{Format: BackupFormat, Username: user, Created: now, Entries: ht.sums})
	file("manifest.json", string(m))
	ht.tw.Close()
	zw.Close()
	if err := os.WriteFile(filepath.Join(dir, name), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func sumOf(s string) string { return hexSum(s) }

func readAll(t *testing.T, path string) map[string]string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := zstd.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	out := map[string]string{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		if h.Typeflag == tar.TypeDir {
			out[strings.TrimSuffix(h.Name, "/")] = "<dir>"
		} else {
			out[h.Name] = string(b)
		}
	}
}

func TestIncrementalChainIsPutTogether(t *testing.T) {
	root := t.TempDir()
	b := &Backups{Dir: root}
	f1, f2, f3 := "alice-20261101T010000Z.tar.zst", "alice-20261102T010000Z.tar.zst", "alice-20261103T010000Z.tar.zst"
	writeBackup(t, root, "alice", f1, nil, nil, []ent{
		{name: "homedir", dir: true},
		{name: "homedir/a.txt", body: "a1"},
		{name: "homedir/b.txt", body: "b1"},
		{name: "homedir/old.txt", body: "gone"},
		{name: "homedir/dir", dir: true},
		{name: "homedir/dir/c.txt", body: "c1"},
		{name: "mysql/alice_db.sql", body: "dump1"},
	})
	// The second: a.txt changed, new.txt added, old.txt deleted.
	writeBackup(t, root, "alice", f2, &BackupIncremental{Parent: f1, Since: time.Now()},
		[]string{".", "./a.txt", "./b.txt", "./dir", "./dir/c.txt", "./new.txt"},
		[]ent{{name: "homedir/a.txt", body: "a2"}, {name: "homedir/new.txt", body: "n1"}, {name: "mysql/alice_db.sql", body: "dump2"}})
	// The third: new.txt changed again, b.txt moved (a new name), dir/c.txt deleted.
	writeBackup(t, root, "alice", f3, &BackupIncremental{Parent: f2, Since: time.Now()},
		[]string{".", "./a.txt", "./moved.txt", "./dir", "./new.txt"},
		[]ent{{name: "homedir/new.txt", body: "n2"}, {name: "homedir/moved.txt", body: "b1"}, {name: "mysql/alice_db.sql", body: "dump3"}})

	chain, err := chainOf(mustRoot(t, filepath.Join(root, "alice")), "alice", f3)
	if err != nil || len(chain) != 3 || chain[0] != f3 || chain[2] != f1 {
		t.Fatalf("chain: %v %v", chain, err)
	}

	// The newest is a complete archive of the final state.
	data, size, err := b.Read("alice", f3, 0, BackupMaxRead)
	if err != nil || size == 0 || int64(len(data)) != size {
		t.Fatalf("read: %d of %d %v", len(data), size, err)
	}
	got := readAll(t, filepath.Join(root, "alice", backupFullDir, f3))
	want := map[string]string{
		"homedir": "<dir>", "homedir/dir": "<dir>", "homedir/a.txt": "a2", "homedir/new.txt": "n2", "homedir/moved.txt": "b1",
		"mysql/alice_db.sql": "dump3", "account.json": `{"from":"` + f3 + `"}`,
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	for _, k := range []string{"homedir/old.txt", "homedir/b.txt", "homedir/dir/c.txt", backupIncrName, backupListName} {
		if _, ok := got[k]; ok {
			t.Errorf("%s is in the complete archive", k)
		}
	}
	// And it passes the restore's own check against its manifest.
	plan, err := b.Inspect("alice", f3)
	if err != nil || plan.Files != 3 {
		t.Errorf("inspect: %+v %v", plan, err)
	}
	// A middle one gives its own state.
	if _, err := os.Stat(filepath.Join(root, "alice", backupFullDir, f2)); err == nil {
		t.Error("the middle backup was put together without being asked")
	}
	if _, err := b.Inspect("alice", f2); err != nil {
		t.Fatal(err)
	}
	g2 := readAll(t, filepath.Join(root, "alice", backupFullDir, f2))
	if g2["homedir/b.txt"] != "b1" || g2["homedir/dir/c.txt"] != "c1" || g2["homedir/a.txt"] != "a2" || g2["homedir/new.txt"] != "n1" {
		t.Errorf("the middle state: %v", g2)
	}
	if _, ok := g2["homedir/old.txt"]; ok {
		t.Error("a file deleted by then is back")
	}

	// Only the newest two stay put together; deleting a backup takes its copy.
	if _, err := b.Inspect("alice", f1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "alice", backupFullDir, f3)); err != nil {
		if _, err2 := os.Stat(filepath.Join(root, "alice", backupFullDir, f2)); err2 != nil {
			t.Error("both copies are gone")
		}
	}
	if ents, _ := os.ReadDir(filepath.Join(root, "alice", backupFullDir)); len(ents) > backupFullKeep {
		t.Errorf("%d copies kept", len(ents))
	}
	if _, err := b.Delete("alice", f2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "alice", backupFullDir, f2)); err == nil {
		t.Error("the copy of a deleted backup stayed")
	}
	// Without the middle one the newest cannot be put together again.
	_ = os.Remove(filepath.Join(root, "alice", backupFullDir, f3))
	if _, _, err := b.Read("alice", f3, 0, 10); !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), "gone") {
		t.Errorf("a broken chain: %v", err)
	}
}

func TestIncrementalRefusesLoopsAndForeignParents(t *testing.T) {
	root := t.TempDir()
	b := &Backups{Dir: root}
	a, c := "alice-20261101T010000Z.tar.zst", "alice-20261102T010000Z.tar.zst"
	writeBackup(t, root, "alice", a, &BackupIncremental{Parent: c}, nil, []ent{{name: "homedir", dir: true}})
	writeBackup(t, root, "alice", c, &BackupIncremental{Parent: a}, nil, []ent{{name: "homedir", dir: true}})
	if _, _, err := b.Read("alice", a, 0, 10); err == nil {
		t.Error("a loop was followed")
	}
	writeBackup(t, root, "alice", "alice-20261103T010000Z.tar.zst", &BackupIncremental{Parent: "bob-20261101T010000Z.tar.zst"}, nil, []ent{{name: "homedir", dir: true}})
	if _, _, err := b.Read("alice", "alice-20261103T010000Z.tar.zst", 0, 10); err == nil {
		t.Error("another account's backup was a parent")
	}
	writeBackup(t, root, "alice", "alice-20261104T010000Z.tar.zst", &BackupIncremental{Parent: "../../etc/passwd"}, nil, []ent{{name: "homedir", dir: true}})
	if _, _, err := b.Read("alice", "alice-20261104T010000Z.tar.zst", 0, 10); err == nil {
		t.Error("a path was a parent")
	}
}

func mustRoot(t *testing.T, dir string) *fsx.Root {
	t.Helper()
	r, err := fsx.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

func hexSum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
