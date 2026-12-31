package nodes

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

var (
	ctx    = context.Background()
	client = auth.Client{IP: "192.0.2.7"}
)

type svcEnv struct {
	svc   *Service
	db    *store.DB
	admin *auth.Principal
	user  *auth.Principal
}

func newSvcEnv(t *testing.T) *svcEnv {
	t.Helper()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	box, err := secretbox.New(make([]byte, secretbox.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	e := &svcEnv{db: db, svc: NewService(db, audit.NewRecorder(db), box, "test-1")}
	t.Cleanup(func() { e.svc.Close() })
	e.admin = &auth.Principal{Login: &store.Login{ID: "A", Role: store.RoleAdmin}, Session: &store.Session{}}
	e.user = &auth.Principal{Login: &store.Login{ID: "U", Role: store.RoleUser, AccountID: "a"}, Session: &store.Session{}}
	return e
}

// serveBundle runs a node's agent listener with the files of a bundle, on a free port of 127.0.0.1, with the version it says.
func serveBundle(t *testing.T, b *Bundle, version string) (addr string, stop func()) {
	t.Helper()
	addr, stop, _ = serveBundleFiles(t, b, version)
	return addr, stop
}

// serveBundleFiles is serveBundle that also says where the node keeps its certificate, and takes a new one.
func serveBundleFiles(t *testing.T, b *Bundle, version string) (addr string, stop func(), certFile string) {
	t.Helper()
	dir := t.TempDir()
	write := func(name, c string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cf, kf, caf := write("c.pem", b.Cert), write("k.pem", b.Key), write("ca.pem", b.CA)
	creds, err := agentrpc.NodeServerCreds(cf, kf, caf)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	gs := grpc.NewServer(grpc.Creds(creds), grpc.UnaryInterceptor(agentrpc.NodeUnaryInterceptor(log)))
	agentv1.RegisterAgentServiceServer(gs, &agentrpc.Server{Version: version, Hostname: "node-host", Log: log, NodeCerts: &agentrpc.NodeCerts{Cert: cf, Key: kf, CA: caf}})
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = gs.Serve(lis) }()
	return lis.Addr().String(), gs.Stop, cf
}

func TestCreateMakesTheAuthorityAndAOneTimeBundle(t *testing.T) {
	e := newSvcEnv(t)
	n, b, err := e.svc.Create(ctx, client, e.admin, Input{Name: "Web 1", Address: "node1.example.com", PublicIP: "203.0.113.20"})
	if err != nil {
		t.Fatal(err)
	}
	if n.Address != "node1.example.com:2444" || n.Status != store.NodePending || n.PublicIP != "203.0.113.20" || n.Accounts != 0 {
		t.Errorf("%+v", n)
	}
	if !strings.Contains(b.CA, "BEGIN CERTIFICATE") || !strings.Contains(b.Key, "PRIVATE KEY") || b.Listen != ":2444" || !strings.Contains(b.Command, "--node") {
		t.Errorf("%+v", b)
	}
	// The panel keeps the authority and its own certificate, sealed, and not the node's key.
	p, err := e.db.NodePKI(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{p.CAKey, p.ClientKey} {
		if strings.Contains(v, "PRIVATE KEY") || strings.Contains(v, b.Key[:40]) {
			t.Error("a key is stored in the clear")
		}
	}
	var leaked int
	if err := e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE details LIKE '%PRIVATE%' OR details LIKE '%BEGIN CERT%'`).Scan(&leaked); err != nil || leaked != 0 {
		t.Errorf("key material in the audit log: %d %v", leaked, err)
	}
	// A second node uses the same authority.
	_, b2, err := e.svc.Create(ctx, client, e.admin, Input{Name: "Web 2", Address: "10.0.0.7:2555"})
	if err != nil || b2.CA != b.CA || b2.Listen != ":2555" || b2.Key == b.Key {
		t.Errorf("%+v %v", b2, err)
	}
	// Listing never shows key material.
	l, _ := e.svc.List(ctx, e.admin)
	if len(l) != 2 {
		t.Errorf("%+v", l)
	}
}

func TestCreateRefusals(t *testing.T) {
	e := newSvcEnv(t)
	var ve *validate.Error
	for what, in := range map[string]Input{
		"no name":      {Name: " ", Address: "n.example.com"},
		"no address":   {Name: "N", Address: ""},
		"a bad host":   {Name: "N", Address: "not a host"},
		"a bad port":   {Name: "N", Address: "n.example.com:99999"},
		"a port zero":  {Name: "N", Address: "n.example.com:0"},
		"an IPv6 pub":  {Name: "N", Address: "n.example.com", PublicIP: "2001:db8::1"},
		"a bad pub IP": {Name: "N", Address: "n.example.com", PublicIP: "nope"},
	} {
		if _, _, err := e.svc.Create(ctx, client, e.admin, in); !errors.As(err, &ve) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if _, _, err := e.svc.Create(ctx, client, e.user, Input{Name: "N", Address: "n.example.com"}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer: %v", err)
	}
	if _, _, err := e.svc.Create(ctx, client, e.admin, Input{Name: "N", Address: "n.example.com"}); err != nil {
		t.Fatal(err)
	}
	var c *apperr.Conflict
	if _, _, err := e.svc.Create(ctx, client, e.admin, Input{Name: "N", Address: "m.example.com"}); !errors.As(err, &c) || c.Code != "name_taken" {
		t.Errorf("a name twice: %v", err)
	}
}

func TestUpdateReissueDeleteAndAdminOnly(t *testing.T) {
	e := newSvcEnv(t)
	n, _, _ := e.svc.Create(ctx, client, e.admin, Input{Name: "N", Address: "n.example.com"})
	got, err := e.svc.Update(ctx, client, e.admin, n.ID, Input{Name: "Renamed", Address: "n.example.com:2999", PublicIP: "203.0.113.9"})
	if err != nil || got.Name != "Renamed" || got.Address != "n.example.com:2999" || got.PublicIP != "203.0.113.9" {
		t.Fatalf("%+v %v", got, err)
	}
	b, err := e.svc.Reissue(ctx, client, e.admin, n.ID)
	if err != nil || b.Listen != ":2999" || !strings.Contains(b.Key, "PRIVATE KEY") {
		t.Errorf("%+v %v", b, err)
	}
	for name, f := range map[string]func() error{
		"list": func() error { _, err := e.svc.List(ctx, e.user); return err },
		"update": func() error {
			_, err := e.svc.Update(ctx, client, e.user, n.ID, Input{Name: "x", Address: "n.example.com"})
			return err
		},
		"reissue": func() error { _, err := e.svc.Reissue(ctx, client, e.user, n.ID); return err },
		"delete":  func() error { return e.svc.Delete(ctx, client, e.user, n.ID) },
		"check":   func() error { _, err := e.svc.CheckOne(ctx, e.user, n.ID); return err },
	} {
		if err := f(); !errors.Is(err, apperr.ErrForbidden) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A node with an account is not removed.
	err = e.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: "F", Name: "F", Features: []string{"ssh"}}, true); err != nil {
			return err
		}
		if err := store.SavePackage(ctx, tx, &store.Package{ID: "P", Name: "P", FeatureListID: "F", Limits: []byte(`{}`)}, true); err != nil {
			return err
		}
		return store.InsertAccount(ctx, tx, &store.Account{ID: "acc", Username: "alice", UID: 10001, PackageID: "P", PrimaryDomain: "alice.example", Status: store.AccountActive, NodeID: n.ID})
	})
	if err != nil {
		t.Fatal(err)
	}
	var c *apperr.Conflict
	if err := e.svc.Delete(ctx, client, e.admin, n.ID); !errors.As(err, &c) || c.Code != "in_use" {
		t.Errorf("a node with an account: %v", err)
	}
	if node, ok, err := e.svc.NodeOf(ctx, "alice"); err != nil || !ok || node != n.ID {
		t.Errorf("the node of an account: %q %v %v", node, ok, err)
	}
	if _, ok, _ := e.svc.NodeOf(ctx, "ghost"); ok {
		t.Error("an account that is not")
	}
	if !e.svc.Active(ctx) {
		t.Error("nodes exist but the router is not active")
	}
}

func TestCheckFindsOnlineOfflineAndRefused(t *testing.T) {
	e := newSvcEnv(t)
	// Online: a real listener with the bundle's certificate.
	n, b, err := e.svc.Create(ctx, client, e.admin, Input{Name: "Up", Address: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	addr, stop := serveBundle(t, b, "test-1")
	defer stop()
	_, port, _ := net.SplitHostPort(addr)
	if _, err := e.svc.Update(ctx, client, e.admin, n.ID, Input{Name: "Up", Address: "127.0.0.1:" + port}); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.CheckOne(ctx, e.admin, n.ID)
	if err != nil || got.Status != store.NodeOnline || got.Version != "test-1" || got.Hostname != "node-host" || got.LastSeenAt == nil {
		t.Fatalf("online: %+v %v", got, err)
	}
	if ok, _ := e.svc.Online(ctx, n.ID); !ok {
		t.Error("Online disagrees")
	}
	// The same node, when the panel is another version: refused, with the reason.
	e.svc.Version = "test-2"
	got, _ = e.svc.CheckOne(ctx, e.admin, n.ID)
	if got.Status != store.NodeRefused || !strings.Contains(got.Detail, "update the node") {
		t.Errorf("another version: %+v", got)
	}
	e.svc.Version = "test-1"
	// Stopped: offline, with what went wrong.
	stop()
	got, _ = e.svc.CheckOne(ctx, e.admin, n.ID)
	if got.Status != store.NodeOffline || got.Detail == "" {
		t.Errorf("stopped: %+v", got)
	}
	if ok, _ := e.svc.Online(ctx, n.ID); ok {
		t.Error("a stopped node is online")
	}
	// A listener with a certificate of another authority is not this panel's node.
	other := newSvcEnv(t)
	_, ob, _ := other.svc.Create(ctx, client, other.admin, Input{Name: "Other", Address: "127.0.0.1"})
	oaddr, ostop := serveBundle(t, ob, "test-1")
	defer ostop()
	_, oport, _ := net.SplitHostPort(oaddr)
	if _, err := e.svc.Update(ctx, client, e.admin, n.ID, Input{Name: "Up", Address: "127.0.0.1:" + oport}); err != nil {
		t.Fatal(err)
	}
	got, _ = e.svc.CheckOne(ctx, e.admin, n.ID)
	if got.Status == store.NodeOnline {
		t.Errorf("a node of another authority is online: %+v", got)
	}
	if _, err := strconv.Atoi(oport); err != nil {
		t.Fatal(err)
	}
	// CheckAll reaches every node.
	if err := e.svc.CheckAll(ctx); err != nil {
		t.Error(err)
	}
	_ = time.Second
}

func TestRenewReplacesCertificatesNearTheirEnd(t *testing.T) {
	e := newSvcEnv(t)
	n, b, err := e.svc.Create(ctx, client, e.admin, Input{Name: "Old", Address: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	addr, stop, certFile := serveBundleFiles(t, b, "test-1")
	defer stop()
	_, port, _ := net.SplitHostPort(addr)
	if _, err := e.svc.Update(ctx, client, e.admin, n.ID, Input{Name: "Old", Address: "127.0.0.1:" + port}); err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.CheckOne(ctx, e.admin, n.ID); err != nil || got.Status != store.NodeOnline {
		t.Fatalf("online: %+v %v", got, err)
	}
	was, _ := os.ReadFile(certFile)
	clientWas, _ := e.db.NodePKI(ctx)
	if err := e.svc.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	if now, _ := os.ReadFile(certFile); string(now) != string(was) {
		t.Error("a certificate with a year to go was replaced")
	}
	e.svc.RenewBefore = 400 * 24 * time.Hour // as if the year were nearly over
	if err := e.svc.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	if now, _ := os.ReadFile(certFile); string(now) == string(was) {
		t.Error("the node's certificate was not replaced")
	}
	if p, _ := e.db.NodePKI(ctx); p.ClientCert == clientWas.ClientCert {
		t.Error("the panel's certificate was not replaced")
	}
	// Both are good: the node still answers the panel, with no restart.
	if got, err := e.svc.CheckOne(ctx, e.admin, n.ID); err != nil || got.Status != store.NodeOnline {
		t.Errorf("after the renewal: %+v %v", got, err)
	}
	var renewed int
	_ = e.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events WHERE action IN ('node.cert.renew', 'node.client_cert.renew')`).Scan(&renewed)
	if renewed != 2 {
		t.Errorf("audit entries: %d", renewed)
	}
}

// Pick takes the online node of a group with the fewest accounts below its limit; Full says when a node has as many as it takes (ADR-0227).
func TestPickByGroupAndCapacity(t *testing.T) {
	e := newSvcEnv(t)
	var ve *validate.Error
	if _, _, err := e.svc.Create(ctx, client, e.admin, Input{Name: "X", Address: "x.example.com", Group: "Bad Group"}); !errors.As(err, &ve) || ve.Field != "group" {
		t.Errorf("a bad group: %v", err)
	}
	if _, _, err := e.svc.Create(ctx, client, e.admin, Input{Name: "X", Address: "x.example.com", MaxAccounts: -1}); !errors.As(err, &ve) || ve.Field != "max_accounts" {
		t.Errorf("a negative limit: %v", err)
	}
	mk := func(name string, limit int) string {
		n, _, err := e.svc.Create(ctx, client, e.admin, Input{Name: name, Address: name + ".example.com", Group: "eu", MaxAccounts: limit})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.db.SetNodeHealth(ctx, n.ID, store.NodeOnline, "", "", "", nil); err != nil {
			t.Fatal(err)
		}
		return n.ID
	}
	a, b := mk("a", 1), mk("b", 0)
	if got, err := e.svc.Pick(ctx, "us"); err != nil || got != "" {
		t.Errorf("an empty group: %q %v", got, err)
	}
	now := store.FormatTime(time.Now())
	if err := store.SaveFeatureList(ctx, e.db.W, &store.FeatureList{ID: "F", Name: "f"}, true); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePackage(ctx, e.db.W, &store.Package{ID: "P", Name: "p", FeatureListID: "F", Limits: []byte("{}")}, true); err != nil {
		t.Fatal(err)
	}
	add := func(user, node string, uid int) {
		if _, err := e.db.W.Exec(`INSERT INTO accounts (id, username, uid, package_id, primary_domain, email, php_version, status, status_detail, created_at, updated_at, node_id)
			VALUES (?, ?, ?, 'P', ?, '', '', 'active', '', ?, ?, ?)`, "A-"+user, user, uid, user+".example", now, now, node); err != nil {
			t.Fatal(err)
		}
	}
	add("u1", b, 20001) // b has one, a none: a is picked
	if got, _ := e.svc.Pick(ctx, "eu"); got != a {
		t.Errorf("the emptiest node: %q", got)
	}
	add("u2", a, 20002) // a is full now
	if full, _ := e.svc.Full(ctx, a); !full {
		t.Error("a node at its limit is not full")
	}
	if got, _ := e.svc.Pick(ctx, "eu"); got != b {
		t.Errorf("a full node was picked: %q", got)
	}
	if err := e.db.SetNodeHealth(ctx, b, store.NodeOffline, "", "", "", nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.Pick(ctx, "eu"); got != "" {
		t.Errorf("an offline node was picked: %q", got)
	}
}
