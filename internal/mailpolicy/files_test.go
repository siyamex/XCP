package mailpolicy

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFileDecider(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("alice.json", `{"account":"alice","per_hour":100,"held":false,"logins":["info@alice.example"],"domains":["alice.example"]}`)
	write("bob.json", `{"account":"bob","per_hour":50,"held":true,"logins":["Me@Bob.example"]}`)
	write("junk.json", `not json`)
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	d := &FileDecider{Dir: dir, Now: func() time.Time { return now }}
	for login, want := range map[string]struct {
		key   string
		limit int64
	}{
		"INFO@alice.example": {"account:alice", 100},
		"me@bob.example":     {"account:bob", Held},
		"other@x.example":    {"login:other@x.example", 0},
	} {
		key, limit, err := d.Limit(context.Background(), login)
		if err != nil || key != want.key || limit != want.limit {
			t.Errorf("%s: %q %d %v, want %+v", login, key, limit, err, want)
		}
	}
	for _, tt := range []struct {
		user, domain string
		limit        int64
		others       bool
	}{
		{"alice", "alice.example", 100, false},
		{"alice", "shop.alice.example", 100, false},
		{"bob", "alice.example", Held, true},
		{"bob", "shop.alice.example", Held, true},
		{"bob", "elsewhere.example", Held, false},
		{"new", "alice.example", 0, true}, // no file yet
	} {
		if key, limit, others, err := d.Account(context.Background(), tt.user, tt.domain); err != nil || key != "account:"+tt.user || limit != tt.limit || others != tt.others {
			t.Errorf("%s as %s: %s %d %v %v", tt.user, tt.domain, key, limit, others, err)
		}
	}
	// a change is seen after the minute, not before
	write("alice.json", `{"account":"alice","per_hour":7,"logins":["info@alice.example"]}`)
	if _, l, _ := d.Limit(context.Background(), "info@alice.example"); l != 100 {
		t.Fatalf("read again within the minute: %d", l)
	}
	now = now.Add(61 * time.Second)
	if _, l, _ := d.Limit(context.Background(), "info@alice.example"); l != 7 {
		t.Fatalf("not read again after the minute: %d", l)
	}
}
