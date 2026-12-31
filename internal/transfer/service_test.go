package transfer

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/importer"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
)

// fakeCPanel is an SSH server that answers like a cPanel server.
type fakeCPanel struct {
	addr    string
	hostKey ssh.PublicKey
	allowed ssh.PublicKey // the client key it lets in
	archive []byte
	mu      sync.Mutex
	cmds    []string
}

func startCPanel(t *testing.T, archive []byte) *fakeCPanel {
	t.Helper()
	_, hk, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(hk)
	f := &fakeCPanel{hostKey: signer.PublicKey(), archive: archive}
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.allowed != nil && bytes.Equal(k.Marshal(), f.allowed.Marshal()) {
			return nil, nil
		}
		return nil, errors.New("denied")
	}}
	cfg.AddHostKey(signer)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	f.addr = l.Addr().String()
	go func() {
		for {
			nc, err := l.Accept()
			if err != nil {
				return
			}
			go f.serve(nc, cfg)
		}
	}()
	return f
}

func (f *fakeCPanel) serve(nc net.Conn, cfg *ssh.ServerConfig) {
	_, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		ch, reqs, err := nch.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer ch.Close()
			for req := range reqs {
				if req.Type != "exec" {
					_ = req.Reply(false, nil)
					continue
				}
				var p struct{ Cmd string }
				_ = ssh.Unmarshal(req.Payload, &p)
				_ = req.Reply(true, nil)
				f.mu.Lock()
				f.cmds = append(f.cmds, p.Cmd)
				f.mu.Unlock()
				code := uint32(0)
				switch {
				case p.Cmd == "test -x /scripts/pkgacct":
				case p.Cmd == listAccounts:
					_, _ = io.WriteString(ch, "== olduser\nDNS=old.example\nPLAN=gold\n== system\n")
				case strings.HasPrefix(p.Cmd, "mkdir -p -- xcp-transfer-"):
				case strings.HasPrefix(p.Cmd, "cat -- xcp-transfer-") && strings.HasSuffix(p.Cmd, "/cpmove-olduser.tar.gz"):
					_, _ = ch.Write(f.archive)
				case strings.HasPrefix(p.Cmd, "rm -rf -- xcp-transfer-"):
				default:
					_, _ = io.WriteString(ch.Stderr(), "unknown command")
					code = 127
				}
				_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{code}))
				return
			}
		}()
	}
}

type importStub struct {
	mu  sync.Mutex
	got []importer.StartInput
}

func (s *importStub) Start(_ context.Context, _ auth.Client, _ *auth.Principal, in importer.StartInput) (importer.Import, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, in)
	return importer.Import{ID: "IMP1"}, nil
}

func TestTransfer(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	adminLogin := &store.Login{ID: "LA", Username: "root", Role: store.RoleAdmin, PasswordHash: "x"}
	if err := db.Tx(ctx, func(tx *sql.Tx) error { return store.CreateLogin(ctx, tx, adminLogin) }); err != nil {
		t.Fatal(err)
	}
	q := jobs.NewQueue(db)
	box, _ := secretbox.New(make([]byte, secretbox.KeySize))
	fake := agentrpc.NewFake()
	imp := &importStub{}
	s := NewService(db, audit.NewRecorder(db), q, fake, box, imp)
	w := jobs.NewWorker(q, "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	w.Poll = 10 * time.Millisecond
	s.RegisterJobs(w)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx); close(done) }()
	defer func() { stop(); <-done }()
	p := &auth.Principal{Login: adminLogin, Session: &store.Session{}}
	c := auth.Client{}

	archive := make([]byte, 20<<20) // more than two chunks
	_, _ = rand.Read(archive)
	srv := startCPanel(t, archive)
	host, portS, _ := net.SplitHostPort(srv.addr)
	var port int
	_, _ = fmt.Sscan(portS, &port)

	if _, err := s.AddSource(ctx, c, p, SourceInput{Name: "old", Host: "bad host;rm", Port: port}); err == nil {
		t.Error("a bad host")
	}
	src, err := s.AddSource(ctx, c, p, SourceInput{Name: "old", Host: host, Port: port})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(src.PublicKey, "ssh-ed25519 ") || src.Username != "root" || src.Fingerprint != "" {
		t.Fatalf("source: %+v", src)
	}
	if _, err := s.Start(ctx, c, p, StartInput{SourceID: src.ID, PackageID: "P", Password: "a long password", Accounts: []StartAccount{{User: "olduser"}}}); !errors.As(err, new(*apperr.Conflict)) {
		t.Errorf("a transfer before the test: %v", err)
	}
	if _, err := s.Test(ctx, c, p, src.ID); err == nil {
		t.Error("let in before the key was added")
	}
	k, _, _, _, _ := ssh.ParseAuthorizedKey([]byte(src.PublicKey))
	srv.mu.Lock()
	srv.allowed = k
	srv.mu.Unlock()
	res, err := s.Test(ctx, c, p, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Pinned || res.Fingerprint != Fingerprint(srv.hostKey) || res.Panel != "cpanel" || len(res.Accounts) != 1 || res.Accounts[0] != (RemoteAccount{User: "olduser", Domain: "old.example", Plan: "gold"}) {
		t.Fatalf("test: %+v", res)
	}
	if res, _ := s.Test(ctx, c, p, src.ID); res.Pinned {
		t.Error("pinned twice")
	}

	// A changed host key is refused until it is forgotten.
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	os, _ := ssh.NewSignerFromKey(other)
	_ = store.SetTransferHostKey(ctx, db.W, src.ID, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(os.PublicKey()))))
	if _, err := s.Test(ctx, c, p, src.ID); err == nil || !strings.Contains(err.Error(), "host key changed") {
		t.Fatalf("a changed host key: %v", err)
	}
	if err := s.ForgetHostKey(ctx, c, p, src.ID); err != nil {
		t.Fatal(err)
	}
	if res, err := s.Test(ctx, c, p, src.ID); err != nil || !res.Pinned {
		t.Fatalf("after forgetting: %+v %v", res, err)
	}

	for _, bad := range []StartAccount{{User: "olduser; rm -rf /"}, {User: "olduser", Username: "Bad Name"}} {
		if _, err := s.Start(ctx, c, p, StartInput{SourceID: src.ID, PackageID: "P", Password: "a long password", Accounts: []StartAccount{bad}}); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	ts, err := s.Start(ctx, c, p, StartInput{SourceID: src.ID, PackageID: "P", Password: "a long password", Accounts: []StartAccount{{User: "olduser"}}})
	if err != nil {
		t.Fatal(err)
	}
	for range 6000 {
		if j, _ := q.Get(ctx, ts[0].JobID); j != nil && (j.Status == jobs.StatusSucceeded || j.Status == jobs.StatusFailed) {
			if j.Status == jobs.StatusFailed {
				t.Fatalf("transfer: %s", j.Error)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	list, _ := s.List(ctx, p)
	if len(list) != 1 || list[0].Status != "ok" || list[0].ImportID != "IMP1" {
		t.Fatalf("transfers: %+v", list)
	}
	if len(imp.got) != 1 || !strings.HasPrefix(imp.got[0].File, "cpmove-olduser-") || imp.got[0].Username != "" || imp.got[0].Password != "a long password" || imp.got[0].PackageID != "P" {
		t.Fatalf("import: %+v", imp.got)
	}
	if !strings.Contains(strings.Join(fake.Calls(), "\n"), fmt.Sprintf("ImportUploadFinish %s %d", imp.got[0].File, len(archive))) {
		t.Errorf("the archive did not arrive whole: %v", fake.Calls())
	}
	srv.mu.Lock()
	last := srv.cmds[len(srv.cmds)-1]
	srv.mu.Unlock()
	if !strings.HasPrefix(last, "rm -rf -- xcp-transfer-") {
		t.Errorf("the source was not cleaned up: %q", last)
	}
	j, _ := q.Get(ctx, ts[0].JobID)
	if strings.Contains(string(j.Payload), "a long password") {
		t.Error("the job holds the password in the clear")
	}
}
