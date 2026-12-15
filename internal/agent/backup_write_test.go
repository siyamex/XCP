package agent

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestBackupWriteInPartsNeverReplaces(t *testing.T) {
	b := &Backups{Dir: t.TempDir()}
	name := "alice-20261102T101500Z.tar.zst"
	part1, part2 := bytes.Repeat([]byte("a"), 1000), []byte("tail")
	if n, err := b.Write("alice", name, 0, part1, false, false); err != nil || n != 1000 {
		t.Fatalf("first part: %d %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(b.Dir, "alice", name)); err == nil {
		t.Error("the file is there before the last part")
	}
	if _, err := b.Write("alice", name, 999, part2, true, false); err == nil {
		t.Error("a part at the wrong offset was accepted")
	}
	if _, err := b.Write("alice", name, 1000, part2, true, false); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(b.Dir, "alice", name))
	if err != nil || !bytes.Equal(got, append(part1, part2...)) {
		t.Fatalf("the file: %d bytes, %v", len(got), err)
	}
	if _, err := os.Stat(filepath.Join(b.Dir, "alice", name+".part")); err == nil {
		t.Error("the part was left")
	}
	if _, err := b.Write("alice", name, 0, part2, true, false); err == nil {
		t.Error("a backup that is there was replaced")
	}
	// A start from 0 truncates an old part; abort removes it.
	other := "alice-20261102T101600Z.tar.zst"
	_, _ = b.Write("alice", other, 0, part1, false, false)
	if n, err := b.Write("alice", other, 0, part2, false, false); err != nil || n != 4 {
		t.Errorf("starting again: %d %v", n, err)
	}
	if _, err := b.Write("alice", other, 0, nil, false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(b.Dir, "alice", other+".part")); err == nil {
		t.Error("abort left the part")
	}
	// Names that are not the account's backups, and too big a part.
	for _, f := range []string{"bob-20261102T101500Z.tar.zst", "../x", name + ".part"} {
		if _, err := b.Write("alice", f, 0, part2, true, false); err == nil {
			t.Errorf("%q was accepted", f)
		}
	}
	if _, err := b.Write("alice", other, 0, make([]byte, BackupMaxRead+1), false, false); err == nil {
		t.Error("a part over the limit was accepted")
	}
}
