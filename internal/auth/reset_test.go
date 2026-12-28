package auth

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/store"
)

func TestPasswordReset(t *testing.T) {
	e := newEnv(t)
	e.svc.now = time.Now
	if _, err := e.svc.CreateLogin(ctx, client, nil, NewLogin{Username: "sara", Password: pw, Role: store.RoleAdmin, Email: "Sara@Example.com"}); err != nil {
		t.Fatal(err)
	}
	mails := make(chan string, 4)
	e.svc.UseResetMail(ResetMail{
		Send:     func(_ context.Context, to, _, body string) error { mails <- to + "\n" + body; return nil },
		PanelURL: func(context.Context) string { return "https://panel.example.com:2443" },
	})
	wait := func() string {
		select {
		case m := <-mails:
			return m
		case <-time.After(5 * time.Second):
			t.Fatal("no reset mail")
		}
		return ""
	}
	session := e.login(t, "sara", pw)
	// By email, any case; the link is on the panel's own address.
	if err := e.svc.RequestReset(ctx, client, "sara@example.COM"); err != nil {
		t.Fatal(err)
	}
	m := wait()
	tok := regexp.MustCompile(`https://panel\.example\.com:2443/reset-password\?token=(\S+)`).FindStringSubmatch(m)
	if tok == nil || m[:len("sara@example.com")] != "sara@example.com" {
		t.Fatalf("mail: %q", m)
	}
	// An unknown name gets the same answer and no mail.
	if err := e.svc.RequestReset(ctx, client, "nobody"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ResetPassword(ctx, client, tok[1]+"x", "a new long password 7"); !errors.Is(err, ErrResetToken) {
		t.Fatal(err)
	}
	if err := e.svc.ResetPassword(ctx, client, tok[1], "short"); err == nil {
		t.Fatal("a weak password was taken")
	}
	if err := e.svc.ResetPassword(ctx, client, tok[1], "a new long password 7"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Authenticate(ctx, session.Token); err == nil {
		t.Fatal("the old session outlived the reset")
	}
	e.login(t, "sara", "a new long password 7")
	if err := e.svc.ResetPassword(ctx, client, tok[1], "another long password 8"); !errors.Is(err, ErrResetToken) {
		t.Fatal("a link worked twice")
	}
	select {
	case m := <-mails:
		t.Fatalf("a mail for an unknown name: %q", m)
	default:
	}
	// A link older than an hour does not work.
	if err := e.svc.RequestReset(ctx, client, "sara"); err != nil {
		t.Fatal(err)
	}
	tok = regexp.MustCompile(`token=(\S+)`).FindStringSubmatch(wait())
	e.svc.now = func() time.Time { return time.Now().Add(ResetTTL + time.Minute) }
	if err := e.svc.ResetPassword(ctx, client, tok[1], "a third long password 9"); !errors.Is(err, ErrResetToken) {
		t.Fatal("an old link worked")
	}
}
