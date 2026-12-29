package agent

import (
	"bufio"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeMemcached answers stats and flush_all on a Unix socket below home/alice/.memcached.
func fakeMemcached(t *testing.T, home string) {
	t.Helper()
	dir := filepath.Join(home, "alice", MemcachedSocketDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(dir, "memcached.sock"))
	if err != nil {
		t.Skip("no Unix sockets here:", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				line, _ := bufio.NewReader(c).ReadString('\n')
				switch strings.TrimSpace(line) {
				case "stats":
					_, _ = c.Write([]byte("STAT pid 1\r\nSTAT bytes 2048\r\nSTAT curr_items 7\r\nSTAT limit_maxbytes 67108864\r\nEND\r\n"))
				case "flush_all":
					_, _ = c.Write([]byte("OK\r\n"))
				default:
					_, _ = c.Write([]byte("ERROR\r\n"))
				}
			}()
		}
	}()
}

func TestMemcachedStatusAndFlush(t *testing.T) {
	home := t.TempDir()
	fakeMemcached(t, home)
	a := &Accounts{HomesRoot: home, Services: &fakeManager{}}
	ctx := context.Background()
	i, err := a.MemcachedStatus(ctx, "alice")
	if err != nil || i.Active != "active" || i.UsedBytes != 2048 || i.Keys != 7 || i.MaxMemory != 64<<20 {
		t.Fatalf("%+v %v", i, err)
	}
	if err := a.MemcachedFlush(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := memcachedSay(ctx, MemcachedSocket(home, "alice"), "nonsense", "END"); err == nil {
		t.Error("an ERROR answer passed")
	}
	if err := a.MemcachedFlush(ctx, "../x"); err == nil {
		t.Error("bad name accepted")
	}
}
