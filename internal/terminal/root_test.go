package terminal

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

func TestRootGrant(t *testing.T) {
	s := &Service{}
	admin := &auth.Principal{Login: &store.Login{ID: "a1", Role: store.RoleAdmin}, Session: &store.Session{IDHash: []byte{1, 2}}}
	other := &auth.Principal{Login: &store.Login{ID: "a2", Role: store.RoleAdmin}, Session: &store.Session{IDHash: []byte{3}}}
	helping := &auth.Principal{Login: &store.Login{ID: "a1", Role: store.RoleAdmin}, Session: &store.Session{IDHash: []byte{4}, ImpersonatorID: "x"}}
	user := &auth.Principal{Login: &store.Login{ID: "u", Role: store.RoleUser}, Session: &store.Session{IDHash: []byte{5}}}
	for _, p := range []*auth.Principal{helping, user, nil} {
		if err := RootAccess(p); !errors.Is(err, apperr.ErrForbidden) {
			t.Errorf("%+v: %v", p, err)
		}
	}
	if _, err := s.OpenRoot(context.Background(), auth.Client{}, admin, 80, 24); err == nil {
		t.Error("opened without a grant")
	}
	if until := s.GrantRoot(admin); time.Until(until) < 4*time.Minute {
		t.Errorf("grant until %v", until)
	}
	if s.takeGrant(other) {
		t.Error("another session used the grant")
	}
	if !s.takeGrant(admin) || s.takeGrant(admin) {
		t.Error("the grant is not single-use")
	}
	s.GrantRoot(admin)
	s.roots.at[sessionKey(admin)] = time.Now().Add(-6 * time.Minute)
	if s.takeGrant(admin) {
		t.Error("an old grant was taken")
	}
}
