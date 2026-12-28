package auth

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/store"
)

func TestEmailChangeAndCheck(t *testing.T) {
	e := newEnv(t)
	e.svc.now = time.Now
	l, err := e.svc.CreateLogin(ctx, client, nil, NewLogin{Username: "omar", Password: pw, Role: store.RoleAdmin, Email: "omar@old.example"})
	if err != nil {
		t.Fatal(err)
	}
	var sent []string
	e.svc.UseResetMail(ResetMail{
		Send:     func(_ context.Context, to, _, body string) error { sent = append(sent, to+" "+body); return nil },
		PanelURL: func(context.Context) string { return "https://panel.example.com:2443" },
	})
	p := e.principal(t, e.login(t, "omar", pw).Token)
	token := func() string {
		m := regexp.MustCompile(`/verify-email\?token=(\S+)`).FindStringSubmatch(sent[len(sent)-1])
		if m == nil {
			t.Fatalf("no link: %q", sent)
		}
		return m[1]
	}
	if st, _ := e.svc.Email(ctx, p); st.Verified || st.Email != "omar@old.example" {
		t.Fatalf("%+v", st)
	}
	// The current address, confirmed.
	if err := e.svc.SendEmailCheck(ctx, client, p); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.VerifyEmail(ctx, client, token()); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.svc.Email(ctx, p); !st.Verified {
		t.Fatalf("%+v", st)
	}
	// A change needs the password, and waits for its link.
	if err := e.svc.ChangeEmail(ctx, client, p, "wrong", "omar@new.example"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatal(err)
	}
	if err := e.svc.ChangeEmail(ctx, client, p, pw, "not an address"); err == nil {
		t.Fatal("a bad address was taken")
	}
	if err := e.svc.ChangeEmail(ctx, client, p, pw, "Omar@New.example"); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.svc.Email(ctx, p); st.Email != "omar@old.example" || !st.Verified || st.Pending != "omar@new.example" {
		t.Fatalf("changed before the link: %+v", st)
	}
	tok := token()
	if err := e.svc.VerifyEmail(ctx, client, tok+"x"); !errors.Is(err, ErrVerifyToken) {
		t.Fatal(err)
	}
	if err := e.svc.VerifyEmail(ctx, client, tok); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.svc.Email(ctx, p); st.Email != "omar@new.example" || !st.Verified || st.Pending != "" {
		t.Fatalf("%+v", st)
	}
	if err := e.svc.VerifyEmail(ctx, client, tok); !errors.Is(err, ErrVerifyToken) {
		t.Fatal("a link worked twice")
	}
	// Any other change of the address makes it unconfirmed.
	if _, err := e.db.W.Exec(`UPDATE logins SET email = 'someone@else.example' WHERE id = ?`, l.ID); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.svc.Email(ctx, p); st.Verified {
		t.Fatal("an admin's change kept the check")
	}
}
