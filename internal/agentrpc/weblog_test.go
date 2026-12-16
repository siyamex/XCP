package agentrpc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

func TestWebLogReadsInChunksAndRefusesOtherFiles(t *testing.T) {
	dir := t.TempDir()
	s := &Server{WebLogDir: dir}
	ctx := context.Background()
	write := func(name, body string, appendTo bool) {
		flag := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
		if appendTo {
			flag = os.O_CREATE | os.O_WRONLY | os.O_APPEND
		}
		f, err := os.OpenFile(filepath.Join(dir, name), flag, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString(body)
		f.Close()
	}
	write("shop.example.access.log", "old line\n", false)
	write("notes.txt", "not a log\n", false)
	write("evil.access.log.bak", "x\n", false)
	l, err := s.WebLogList(ctx, &agentv1.WebLogListRequest{})
	if err != nil || len(l.Names) != 1 || l.Names[0] != "shop.example.access.log" {
		t.Fatalf("%v %v", l, err)
	}
	name := l.Names[0]
	// first sight: only the end is marked
	r, err := s.WebLogRead(ctx, &agentv1.WebLogReadRequest{Name: name, FromEnd: true})
	if err != nil || len(r.Data) != 0 || r.Offset != int64(len("old line\n")) {
		t.Fatalf("%+v %v", r, err)
	}
	// 5 MB of lines arrive: they come in pieces of at most 2 MiB, each ending at a line, together all of them
	line := strings.Repeat("x", 99) + "\n"
	write(name, strings.Repeat(line, 50_000), true)
	var got int
	ino, off := r.Inode, r.Offset
	for range 10 {
		c, err := s.WebLogRead(ctx, &agentv1.WebLogReadRequest{Name: name, Inode: ino, Offset: off})
		if err != nil {
			t.Fatal(err)
		}
		if len(c.Data) > weblogChunk || (len(c.Data) > 0 && c.Data[len(c.Data)-1] != '\n') {
			t.Fatalf("a chunk of %d bytes", len(c.Data))
		}
		got += len(c.Data)
		if len(c.Data) == 0 {
			break
		}
		ino, off = c.Inode, c.Offset
	}
	if got != 50_000*100 {
		t.Fatalf("read %d bytes, want %d", got, 50_000*100)
	}
	for _, bad := range []string{"../etc/passwd", "notes.txt", "a/b.access.log", "evil.access.log.bak", ".access.log", ""} {
		if _, err := s.WebLogRead(ctx, &agentv1.WebLogReadRequest{Name: bad}); err == nil {
			t.Errorf("read of %q accepted", bad)
		}
	}
	if _, err := s.WebLogRead(ctx, &agentv1.WebLogReadRequest{Name: name, Offset: -1}); err == nil {
		t.Error("a negative offset")
	}
}
