package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetServerName(t *testing.T) {
	dir := t.TempDir()
	svc, fail := &fakeServices{}, false
	w := &Web{VhostDir: filepath.Join(dir, "xcp", "vhosts"), Services: svc, versions: func() []string { return nil }, Check: func(context.Context, []string) error {
		if fail {
			return errors.New("apachectl -t: bad")
		}
		return nil
	}}
	if err := w.SetServerName(context.Background(), "a.example"); err != nil || len(svc.did) != 0 {
		t.Fatalf("without a web server: %v %v", err, svc.did)
	}
	file := filepath.Join(dir, "sites-available", "xcp.conf")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("<VirtualHost *:443>\n    ServerName old.example\n    # shop.old.example stays\n</VirtualHost>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		name, want string
		fail       bool
		reloads    int
	}{{"new.example", "new.example", false, 1}, {"new.example", "new.example", false, 1}, {"bad.example", "new.example", true, 1}} {
		fail = step.fail
		if err := w.SetServerName(context.Background(), step.name); (err != nil) != step.fail {
			t.Fatalf("%+v: %v", step, err)
		}
		b, _ := os.ReadFile(file)
		if s := string(b); !strings.Contains(s, "ServerName "+step.want+"\n") || !strings.Contains(s, "shop.old.example stays") || len(svc.did) != step.reloads {
			t.Fatalf("%+v: %v\n%s", step, svc.did, s)
		}
	}
}
