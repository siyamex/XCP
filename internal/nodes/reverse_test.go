package nodes

import (
	"context"
	"crypto/tls"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/store"
)

// dialIn starts a node that dials the panel's listener with the files of a bundle, and returns what stops it.
func dialIn(t *testing.T, b *Bundle, connect, version string) context.CancelFunc {
	t.Helper()
	dir := t.TempDir()
	write := func(name, c string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cfg, err := agentrpc.ReverseTLS(write("c.pem", b.Cert), write("k.pem", b.Key), write("ca.pem", b.CA))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	gs := grpc.NewServer(agentrpc.ReverseServerOptions(log)...)
	agentv1.RegisterAgentServiceServer(gs, &agentrpc.Server{Version: version, Hostname: "behind-nat", Log: log})
	cctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { agentrpc.ReverseLoop(cctx, log, connect, cfg, gs); close(done) }()
	return func() { cancel(); gs.Stop(); <-done }
}

func TestANodeBehindNATDialsThePanel(t *testing.T) {
	e := newSvcEnv(t)
	n, b, err := e.svc.Create(ctx, client, e.admin, Input{Name: "Behind NAT", Address: "panel.example.com", Outbound: true})
	if err != nil {
		t.Fatal(err)
	}
	if !n.Outbound || n.Address != "panel.example.com:2445" || b.Connect != "panel.example.com:2445" || b.Listen != "" {
		t.Fatalf("%+v %+v", n, b)
	}
	lctx, stopPanel := context.WithCancel(ctx)
	defer stopPanel()
	ln, err := e.svc.ListenReverse(lctx, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = e.svc.serveReverseOn(lctx, ln) }()
	addr := ln.Addr().String()

	// before the node is there, the panel says so and does not hang
	short, cancelShort := context.WithTimeout(ctx, 1500*time.Millisecond)
	cc0, err := e.svc.Conn(short, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agentv1.NewAgentServiceClient(cc0).Ping(short, &agentv1.PingRequest{}); err == nil {
		t.Fatal("a node that is not connected answered")
	}
	cancelShort()

	stop := dialIn(t, b, addr, "test-1")
	var pong *agentv1.PingResponse
	for range 20 {
		c, err := e.svc.Conn(ctx, n.ID)
		if err != nil {
			t.Fatal(err)
		}
		pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		pong, err = agentv1.NewAgentServiceClient(c).Ping(pctx, &agentv1.PingRequest{})
		cancel()
		if err == nil {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if pong == nil || pong.Hostname != "behind-nat" || pong.Version != "test-1" {
		t.Fatalf("%+v", pong)
	}
	// the panel's own look at the node marks it online, as for any node
	node, _ := e.db.NodeByID(ctx, n.ID)
	e.svc.Check(ctx, *node)
	if got, _ := e.db.NodeByID(ctx, n.ID); got.Status != store.NodeOnline || got.Hostname != "behind-nat" {
		t.Fatalf("%+v", got)
	}
	// the node restarts (its connection is gone): it dials again and the panel's calls work again, with no action by the panel
	stop()
	stop2 := dialIn(t, b, addr, "test-2")
	defer stop2()
	var again *agentv1.PingResponse
	for range 40 {
		c, _ := e.svc.Conn(ctx, n.ID)
		pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		again, err = agentv1.NewAgentServiceClient(c).Ping(pctx, &agentv1.PingRequest{})
		cancel()
		if err == nil && again.Version == "test-2" {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if again == nil || again.Version != "test-2" {
		t.Fatalf("after the node restarted: %+v %v", again, err)
	}
}

func TestOnlyOutboundNodesOfThePanelAreTaken(t *testing.T) {
	e := newSvcEnv(t)
	_, fwd, err := e.svc.Create(ctx, client, e.admin, Input{Name: "Forward", Address: "127.0.0.1:2444"})
	if err != nil {
		t.Fatal(err)
	}
	out, ob, err := e.svc.Create(ctx, client, e.admin, Input{Name: "Out", Address: "panel.example.com", Outbound: true})
	if err != nil {
		t.Fatal(err)
	}
	lctx, stop := context.WithCancel(ctx)
	defer stop()
	ln, err := e.svc.ListenReverse(lctx, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = e.svc.serveReverseOn(lctx, ln) }()
	dial := func(b *Bundle) error {
		dir := t.TempDir()
		for name, c := range map[string]string{"c": b.Cert, "k": b.Key, "ca": b.CA} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(c), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		cfg, err := agentrpc.ReverseTLS(filepath.Join(dir, "c"), filepath.Join(dir, "k"), filepath.Join(dir, "ca"))
		if err != nil {
			return err
		}
		c, err := tls.Dial("tcp", ln.Addr().String(), cfg)
		if err != nil {
			return err
		}
		defer c.Close()
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, err = c.Read(make([]byte, 1)) // a kept connection stays silent until the panel speaks: the panel closes one it does not take
		return err
	}
	// a node that is dialled by the panel has a certificate for serving, not for dialling in: refused
	if err := dial(fwd); err == nil {
		t.Error("a forward node's certificate dialled in")
	}
	// an outbound node's certificate whose node was deleted
	if err := e.svc.Delete(ctx, client, e.admin, out.ID); err != nil {
		t.Fatal(err)
	}
	if err := dial(ob); err == nil {
		t.Error("the certificate of a node that is gone was taken")
	}
	// a certificate of another authority is refused at the handshake
	other, _ := NewCA(time.Now())
	foreign, _ := IssueOutboundNode(other, time.Now(), out.ID)
	if err := dial(&Bundle{CA: other.Cert, Cert: foreign.Cert, Key: foreign.Key}); err == nil {
		t.Error("a certificate of another authority was taken")
	}
}
