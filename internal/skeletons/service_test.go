package skeletons

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/skel"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for n, body := range files {
		w, err := zw.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	zw.Close()
	return buf.Bytes()
}

func TestSkeletons(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := NewService(db, audit.NewRecorder(db))
	admin := &auth.Principal{Login: &store.Login{ID: "a1", Role: store.RoleAdmin}, Session: &store.Session{}}
	res := &auth.Principal{Login: &store.Login{ID: "r1", Role: store.RoleReseller}, Session: &store.Session{}}
	user := &auth.Principal{Login: &store.Login{ID: "u1", Role: store.RoleUser}, Session: &store.Session{}}
	c := auth.Client{}

	if b, err := s.For(ctx, "r1"); err != nil || b != nil {
		t.Fatalf("none yet: %v %v", b, err)
	}
	if _, err := s.Get(ctx, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer reads skeletons: %v", err)
	}
	var ve *validate.Error
	if _, err := s.Put(ctx, c, admin, []byte("junk")); !errors.As(err, &ve) {
		t.Errorf("junk: %v", err)
	}
	v, err := s.Put(ctx, c, admin, zipOf(t, map[string]string{"public_html/index.html": "admin page"}))
	if err != nil || !v.Own || v.Files != 1 || v.Bytes != 10 || len(v.Entries) != 2 {
		t.Fatalf("admin put: %+v %v", v, err)
	}
	// A reseller without its own gets the admin's.
	if v, err := s.Get(ctx, res); err != nil || v.Own || !v.Inherited || v.Files != 1 {
		t.Fatalf("reseller inherits: %+v %v", v, err)
	}
	pick := func(owner string) string {
		b, err := s.For(ctx, owner)
		if err != nil {
			t.Fatal(err)
		}
		es, err := skel.Read(b)
		if err != nil {
			t.Fatal(err)
		}
		return string(es[len(es)-1].Data())
	}
	if got := pick("r1"); got != "admin page" {
		t.Errorf("reseller's customers get %q", got)
	}
	if _, err := s.Put(ctx, c, res, zipOf(t, map[string]string{"public_html/index.html": "reseller page"})); err != nil {
		t.Fatal(err)
	}
	if got, admins := pick("r1"), pick(""); got != "reseller page" || admins != "admin page" {
		t.Errorf("reseller %q, admin %q", got, admins)
	}
	if err := s.Delete(ctx, c, res); err != nil {
		t.Fatal(err)
	}
	if got := pick("r1"); got != "admin page" {
		t.Errorf("after delete: %q", got)
	}
}
