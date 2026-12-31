package serversettings

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

func TestRootAccess(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fake := agentrpc.NewFake()
	rec := audit.NewRecorder(db)
	s := NewService(db, rec, fake, nil, nil, nil, "dev")
	admin := &auth.Principal{Login: &store.Login{ID: "a1", Role: store.RoleAdmin}, Session: &store.Session{}}
	reseller := &auth.Principal{Login: &store.Login{ID: "r1", Role: store.RoleReseller}, Session: &store.Session{}}
	c := auth.Client{}

	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	sp, _ := ssh.NewPublicKey(pub)
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp))) + " admin@laptop"

	if _, err := s.AddRootKey(ctx, c, reseller, line); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a reseller: %v", err)
	}
	var ve *validate.Error
	if _, err := s.AddRootKey(ctx, c, admin, "ssh-rsa AAAA"); !errors.As(err, &ve) {
		t.Errorf("not a key: %v", err)
	}
	ks, err := s.AddRootKey(ctx, c, admin, line)
	if err != nil || len(ks) != 1 || ks[0].Fingerprint != ssh.FingerprintSHA256(sp) || ks[0].Comment != "admin@laptop" {
		t.Fatalf("add: %+v %v", ks, err)
	}
	if ks, err := s.RemoveRootKey(ctx, c, admin, ks[0].Fingerprint); err != nil || len(ks) != 0 {
		t.Errorf("remove: %+v %v", ks, err)
	}
	if err := s.SetRootPassword(ctx, c, admin, "short"); !errors.As(err, &ve) {
		t.Errorf("a short password: %v", err)
	}
	const pw = "a long new root password"
	if err := s.SetRootPassword(ctx, c, admin, pw); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(fake.Calls(), func(s string) bool { return strings.Contains(s, pw) }) {
		t.Error("the password was recorded")
	}
	if _, err := rec.Verify(ctx); err != nil {
		t.Fatal(err)
	}
}
