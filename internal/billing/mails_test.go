package billing

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// ADR-0214: the store's own email text, the customer's choice of emails, the email log and the gateway log with failure notices.
func TestMailTemplatesPrefsAndLogs(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	var mu sync.Mutex
	var sent []string
	r.s.UseMail(func(_ context.Context, _, subject, body string) error {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, subject+"|"+body)
		return nil
	})
	got := func() []string { r.mailed(); mu.Lock(); defer mu.Unlock(); return append([]string(nil), sent...) }

	tpl := map[string]Template{"hosting_ready": {Subject: "Welcome, {{username}}", Body: "Hello,\n\n{{body}}\n\n-- ACME ({{store_url}})"}}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Templates: &map[string]Template{"nope": {Subject: "x"}}}); err == nil {
		t.Fatal("an unknown kind was saved")
	}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Templates: &tpl}); err != nil {
		t.Fatal(err)
	}
	o := r.order("PBIG", "hal")
	if err := r.hook(completed("evt_h1", o.ID, "cs_1", 500, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(o.ID, Active)
	g := got()
	if len(g) != 1 || !strings.HasPrefix(g[0], "Welcome, hal|Hello,\n\nYour PBIG hosting for hal.example.com is ready.") || !strings.Contains(g[0], "-- ACME (https://panel.example.com") {
		t.Fatalf("%q", g)
	}

	// The customer switches receipts off; a kind it may not switch off is refused.
	var acc string
	_ = r.db.R.QueryRow(`SELECT account_id FROM orders WHERE id = ?`, o.ID).Scan(&acc)
	me := &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: acc}, Session: &store.Session{}}
	if _, err := r.s.SetMyMailPrefs(ctx, c, me, []string{"hosting_ready"}); err == nil {
		t.Fatal("a needed email was switched off")
	}
	pr, err := r.s.SetMyMailPrefs(ctx, c, me, []string{"renewal_received"})
	if err != nil || pr.Email != "hal@example.com" || len(pr.Off) != 1 || len(pr.Optional) < 3 {
		t.Fatalf("%+v %v", pr, err)
	}
	r.s.notify(ctx, "HAL@example.com", "renewal_received", nil, "Renewal received", "x")
	r.s.notify(ctx, "hal@example.com", "renews_soon", nil, "Renews soon", "x")
	if g := got(); len(g) != 2 || !strings.HasPrefix(g[1], "Renews soon") {
		t.Fatalf("switched-off kind was sent: %q", g)
	}

	// The log, and sending one again.
	log, err := r.s.Emails(ctx, r.admin, "hal@example.com", "")
	if err != nil || len(log) != 2 || log[1].Kind != "hosting_ready" || log[1].Status != "sent" {
		t.Fatalf("%+v %v", log, err)
	}
	if err := r.s.ResendEmail(ctx, c, r.admin, log[1].ID); err != nil {
		t.Fatal(err)
	}
	if g := got(); len(g) != 3 || !strings.HasPrefix(g[2], "Welcome, hal") {
		t.Fatalf("%q", g)
	}

	// A gateway says a payment failed: the buyer hears once, and the log has the callbacks.
	gws := []GatewayInput{{ID: "mygw", Name: "My Bank", URL: "http://127.0.0.1:9/pay", Secret: gwSecret}}
	if _, err := r.s.SaveSettings(ctx, c, r.admin, SettingsInput{SiteURL: "https://panel.example.com", Gateways: &gws}); err != nil {
		t.Fatal(err)
	}
	open := r.order("PBIG", "ivy")
	body, _ := json.Marshal(map[string]any{"event_id": "f1", "invoice": open.ID, "status": "failed", "reason": "card declined"})
	for range 2 {
		if err := r.s.GatewayCallback(ctx, c, "mygw", body, signGateway(gwSecret, body, r.s.now())); err != nil {
			t.Fatal(err)
		}
	}
	if g := got(); len(g) != 4 || !strings.HasPrefix(g[3], "Your payment did not go through") || !strings.Contains(g[3], "card declined") {
		t.Fatalf("%q", g)
	}
	gl, err := r.s.GatewayLog(ctx, r.admin, "mygw", open.ID)
	if err != nil || len(gl) != 3 {
		t.Fatalf("%+v %v", gl, err)
	}
}
