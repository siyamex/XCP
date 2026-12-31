package nodetraffic

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/fwcfg"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/logd"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
)

// flaky is a Fake whose log reads fail for one node.
type flaky struct {
	*agentrpc.Fake
	bad string
}

func (f *flaky) WebLogList(ctx context.Context, in *agentv1.WebLogListRequest, o ...grpc.CallOption) (*agentv1.WebLogListResponse, error) {
	if n, _ := store.NodeFrom(ctx); n == f.bad {
		return nil, status.Error(codes.Unavailable, "no answer")
	}
	return f.Fake.WebLogList(ctx, in, o...)
}

func ftp(login string, n int) string {
	return fmt.Sprintf("Mon Nov  2 10:00:00 2026 1 192.0.2.5 %d /home/x/file b _ i r %s ftp 0 * c\n", n, login)
}

func line(host string, bytes int) string {
	return fmt.Sprintf("%s:443 192.0.2.1 - - [02/Nov/2026:10:00:00 +0000] \"GET / HTTP/1.1\" 200 %d \"-\" \"agent\"\n", host, bytes)
}

func TestTrafficOfNodeAccounts(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: "F", Name: "F", Features: []string{"web"}}, true); err != nil {
			return err
		}
		if err := store.SavePackage(ctx, tx, &store.Package{ID: "P", Name: "P", FeatureListID: "F", Limits: []byte("{}")}, true); err != nil {
			return err
		}
		for _, n := range []*store.Node{{ID: "N1", Name: "one", Address: "a:1", PublicIP: "203.0.113.1"}, {ID: "N2", Name: "two", Address: "a:2"}} {
			if err := store.InsertNode(ctx, tx, n); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE nodes SET status = 'online' WHERE id = ?`, n.ID); err != nil {
				return err
			}
		}
		for i, a := range []struct{ id, user, node, domain string }{{"A1", "alice", "N1", "shop.example"}, {"A2", "bob", "", "local.example"}, {"A3", "cat", "N2", "other.example"}} {
			if err := store.InsertAccount(ctx, tx, &store.Account{ID: a.id, Username: a.user, UID: 10001 + i, PackageID: "P", PrimaryDomain: a.domain, Status: store.AccountActive, NodeID: a.node}); err != nil {
				return err
			}
			if err := store.InsertDomain(ctx, tx, &store.Domain{ID: "D" + a.id, AccountID: a.id, Name: a.domain, Kind: store.DomainPrimary, DocRoot: "public_html"}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	fake := agentrpc.NewFake()
	ag := &flaky{Fake: fake, bad: "N2"}
	s := New(db, ag, slog.New(slog.NewTextHandler(io.Discard, nil)))
	used := func(acct string) int64 {
		us, err := store.AccountUsage(ctx, db.R, acct, "2000-01-01", "2100-01-01")
		if err != nil {
			t.Fatal(err)
		}
		var sum int64
		for _, u := range us {
			sum += u.Web
		}
		return sum
	}
	usedFTP := func(acct string) int64 {
		us, _ := store.AccountUsage(ctx, db.R, acct, "2000-01-01", "2100-01-01")
		var sum int64
		for _, u := range us {
			sum += u.FTP
		}
		return sum
	}
	fake.SetWebLog("shop.example.access.log", line("shop.example", 1000)+line("shop.example", 1000)) // before it was looked at
	fake.SetFTPLog(ftp("alice@shop.example", 7777))
	// the first look only marks the logs
	res, err := s.Count(ctx)
	if err != nil || res.Nodes != 2 || res.Lines != 0 || len(res.Failed) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if used("A1") != 0 {
		t.Fatal("the past of a node was counted")
	}
	// new traffic is counted, once; a line that is not finished is left until it is
	base := line("shop.example", 1000) + line("shop.example", 1000) + line("shop.example", 500) + line("local.example", 9999)
	last := line("shop.example", 250)
	fake.SetWebLog("shop.example.access.log", base+last[:40])
	for range 3 {
		if _, err := s.Count(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := used("A1"); got != 500 {
		t.Fatalf("node account counted %d bytes, want 500 (and not twice)", got)
	}
	if got := used("A2"); got != 0 {
		t.Fatalf("a domain of an account on this server was counted from a node's log: %d", got)
	}
	fake.SetWebLog("shop.example.access.log", base+last)
	if _, err := s.Count(ctx); err != nil {
		t.Fatal(err)
	}
	if got := used("A1"); got != 750 {
		t.Fatalf("the finished line: %d bytes, want 750", got)
	}
	// FTP transfers of the node are counted from its transfer log, for the account of the domain in the login
	fake.SetFTPLog(ftp("alice@shop.example", 7777) + ftp("alice@shop.example", 2048) + ftp("bob@local.example", 99))
	if _, err := s.Count(ctx); err != nil {
		t.Fatal(err)
	}
	if got := usedFTP("A1"); got != 2048 {
		t.Fatalf("FTP bytes %d, want 2048 (the transfer before the first look is not counted)", got)
	}
	if usedFTP("A2") != 0 {
		t.Fatal("an FTP transfer of an account on this server was counted from a node")
	}
	// a node that does not answer keeps its place: when it is back, its traffic is counted
	if used("A3") != 0 {
		t.Fatal("a node that never answered has traffic")
	}

	// The node's mail log (ADR-0161): a message to a mailbox of the node's account counts as its mail bytes and is kept for "track delivery"; a
	// message of an account elsewhere is neither; a message whose lines come over two rounds is still followed.
	usedMail := func(acct string) int64 {
		us, _ := store.AccountUsage(ctx, db.R, acct, "2000-01-01", "2100-01-01")
		var sum int64
		for _, u := range us {
			sum += u.Mail
		}
		return sum
	}
	at := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC).UnixMicro()
	ml := func(msg string) *agentv1.MailLogLine { return &agentv1.MailLogLine{AtUnixMicro: at, Message: msg} }
	fake.AddMailLog(
		ml("66FC5FA99: from=<someone@example.org>, size=513, nrcpt=1 (queue active)"),
		ml("66FC5FA99: to=<info@shop.example>, relay=n1[private/dovecot-lmtp], delay=0.3, dsn=2.0.0, status=sent (250 2.0.0 Saved)"),
		ml("66FC5FA99: removed"),
		ml("77AA11BB2: from=<someone@example.org>, size=999, nrcpt=1 (queue active)"),
		ml("77AA11BB2: to=<x@local.example>, relay=n1[private/dovecot-lmtp], delay=0.3, dsn=2.0.0, status=sent (250 2.0.0 Saved)"),
		ml("88CC22DD3: from=<other@example.org>, size=700, nrcpt=1 (queue active)"),
	)
	if _, err := s.Count(ctx); err != nil {
		t.Fatal(err)
	}
	if got := usedMail("A1"); got != 513 {
		t.Fatalf("mail bytes of the node's account: %d, want 513", got)
	}
	if usedMail("A2") != 0 {
		t.Fatal("a message of an account on this server was counted from a node's log")
	}
	ds, err := db.MailDeliveries(ctx, store.DeliveryFilter{Limit: 50})
	if err != nil || len(ds) != 1 || ds[0].Recipient != "info@shop.example" || ds[0].Status != "sent" {
		t.Fatalf("deliveries kept: %+v %v", ds, err)
	}
	fake.AddMailLog(ml("88CC22DD3: to=<sales@shop.example>, relay=n1[private/dovecot-lmtp], delay=0.3, dsn=2.0.0, status=sent (250 2.0.0 Saved)"))
	if _, err := s.Count(ctx); err != nil {
		t.Fatal(err)
	}
	if got := usedMail("A1"); got != 513+700 {
		t.Fatalf("a message over two rounds: %d, want %d", got, 513+700)
	}
}

// Failed logins on a node count like this server's (ADR-0166): an address that fails too often on the node's SSH is banned by the panel (and so on
// every server); an address that fails less is not.
func TestFailedLoginsOnANodeBan(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.InsertNode(ctx, db.W, &store.Node{ID: "N1", Name: "one", Address: "a:1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.W.ExecContext(ctx, `UPDATE nodes SET status = 'online' WHERE id = 'N1'`); err != nil {
		t.Fatal(err)
	}
	cfg := fwcfg.Default(2443)
	cfg.Brute.Enabled, cfg.Brute.Threshold, cfg.Brute.WindowMinutes, cfg.Brute.BanMinutes, cfg.Brute.Sources = true, 3, 10, 60, []string{store.BanSSH} // with the firewall itself off (ADR-0268)
	if err := db.SetSetting(ctx, fwcfg.Key, cfg); err != nil {
		t.Fatal(err)
	}
	fake := agentrpc.NewFake()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(db, fake, log)
	s.Brute = &logd.Brute{DB: db, Queue: jobs.NewQueue(db), Log: log}
	if _, err := s.Count(ctx); err != nil { // the first look only marks the logs
		t.Fatal(err)
	}
	at := time.Now().UnixMicro()
	// An admin signed in to the panel from .9 last week, and from .10 long ago.
	for ip, ago := range map[string]time.Duration{"198.51.100.9": 7 * 24 * time.Hour, "198.51.100.10": 60 * 24 * time.Hour} {
		if _, err := db.W.ExecContext(ctx, `INSERT INTO audit_events (at, role, ip, action, result, hash) VALUES (?, 'admin', ?, 'auth.login', 'ok', x'00')`,
			store.FormatTime(time.Now().Add(-ago)), ip); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 3 {
		for _, ip := range []string{"198.51.100.7", "198.51.100.9", "198.51.100.10", "104.16.1.1"} {
			fake.AddMailLog(&agentv1.MailLogLine{AtUnixMicro: at + int64(i), Unit: "ssh.service", Message: "Failed password for root from " + ip + " port 4242 ssh2"})
		}
	}
	fake.AddMailLog(&agentv1.MailLogLine{AtUnixMicro: at, Unit: "ssh.service", Message: "Failed password for root from 198.51.100.8 port 4242 ssh2"})
	if _, err := s.Count(ctx); err != nil {
		t.Fatal(err)
	}
	if banned, err := store.IsBanned(ctx, db.R, "198.51.100.7", time.Now()); err != nil || !banned {
		t.Fatalf("an address that failed 3 times on the node is not banned: %v", err)
	}
	if banned, _ := store.IsBanned(ctx, db.R, "198.51.100.8", time.Now()); banned {
		t.Fatal("an address that failed once is banned")
	}
	for ip, want := range map[string]bool{"198.51.100.9": false, "198.51.100.10": true, "104.16.1.1": false} { // a recent admin, an old one, Cloudflare
		if banned, _ := store.IsBanned(ctx, db.R, ip, time.Now()); banned != want {
			t.Errorf("%s banned: %v", ip, banned)
		}
	}
}
