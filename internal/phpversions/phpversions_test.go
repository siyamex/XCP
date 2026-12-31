package phpversions

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
)

type defaults struct{ v string }

func (d *defaults) PHPDefaults(context.Context) (string, int) { return d.v, 64 }
func (d *defaults) PinPHPDefault(_ context.Context, v string) error {
	d.v = v
	return nil
}

type rep struct{}

func (rep) Progress(int)        {}
func (rep) Logf(string, ...any) {}

func TestInstallAndRemove(t *testing.T) {
	ctx := t.Context()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	q, f, d := jobs.NewQueue(db), agentrpc.NewFake(), &defaults{}
	s := NewService(db, audit.NewRecorder(db), q, f, d)
	c := auth.Client{IP: "192.0.2.7"}
	admin := &auth.Principal{Login: &store.Login{ID: "A", Role: store.RoleAdmin}, Session: &store.Session{}}

	if _, err := s.Overview(ctx, &auth.Principal{Login: &store.Login{Role: store.RoleReseller}, Session: &store.Session{}}); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatal("a reseller saw it", err)
	}
	o, err := s.Overview(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, v := range o.Items {
		names = append(names, v.Version)
		if v.Default != (v.Version == "8.3") || v.Installed != (v.Version < "8.4") {
			t.Errorf("%+v", v)
		}
	}
	if !slices.Equal(names, []string{"8.2", "8.3", "8.4", "8.5"}) || !o.Installable || o.Running {
		t.Fatalf("%+v", o)
	}
	for _, v := range []string{"8.3", "9.9", ""} {
		if _, err := s.Install(ctx, c, admin, v); err == nil {
			t.Errorf("installing %q was taken", v)
		}
	}
	for _, v := range []string{"8.3", "8.4"} { // the default, and one that is not installed
		if _, err := s.Remove(ctx, c, admin, v); err == nil {
			t.Errorf("removing %q was taken", v)
		}
	}
	id, err := s.Install(ctx, c, admin, "8.4")
	if err != nil {
		t.Fatal(err)
	}
	if o, _ = s.Overview(ctx, admin); !o.Running || o.Last.JobID != id || o.Last.Version != "8.4" || o.Last.Action != "install" {
		t.Fatalf("%+v", o.Last)
	}
	if _, err := s.Remove(ctx, c, admin, "8.2"); err == nil {
		t.Error("a second change was taken while one runs")
	}
	j, err := q.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.install(ctx, j, rep{}); err != nil {
		t.Fatal(err)
	}
	if d.v != "8.3" { // sites that chose nothing stay where they were
		t.Fatalf("the default is %q", d.v)
	}
	if !slices.Contains(f.Calls(), "PHPInstall 8.4") {
		t.Fatal(f.Calls())
	}
	if err := removable(Version{Version: "8.2", Installed: true, Domains: 1}); err == nil {
		t.Error("a version a domain chose was removable")
	}
}
