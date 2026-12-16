package nodes

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// nodeRig is a real node agent's network listener: a gRPC server with the node transport, on a loopback port.
type nodeRig struct {
	addr string
	ca   Keys
	stop func()
}

func startNode(t *testing.T, ca Keys, host string, serverNow time.Time) *nodeRig {
	t.Helper()
	srvKeys, err := IssueNode(ca, serverNow, host)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	creds, err := agentrpc.NodeServerCreds(write("node.pem", srvKeys.Cert), write("node.key", srvKeys.Key), write("ca.pem", ca.Cert))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	gs := grpc.NewServer(grpc.Creds(creds), grpc.UnaryInterceptor(agentrpc.NodeUnaryInterceptor(log)), grpc.StreamInterceptor(agentrpc.NodeStreamInterceptor(log)))
	agentv1.RegisterAgentServiceServer(gs, &agentrpc.Server{Version: "test-1", Hostname: "node-1", Log: log})
	lis, err := net.Listen("tcp", host+":0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = gs.Serve(lis) }()
	return &nodeRig{addr: lis.Addr().String(), ca: ca, stop: gs.Stop}
}

func (n *nodeRig) ping(t *testing.T, creds credentials.TransportCredentials) error {
	t.Helper()
	cc, err := grpc.NewClient(n.addr, grpc.WithTransportCredentials(creds))
	if err != nil {
		t.Fatal(err)
	}
	defer cc.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = agentv1.NewAgentServiceClient(cc).Ping(ctx, &agentv1.PingRequest{})
	return err
}

func clientCreds(t *testing.T, ca, client Keys, name string) credentials.TransportCredentials {
	t.Helper()
	cfg, err := ClientTLS(ca, client, name)
	if err != nil {
		t.Fatal(err)
	}
	return credentials.NewTLS(cfg)
}

func TestNodeListenerTakesOnlyThePanelsCertificate(t *testing.T) {
	now := time.Now()
	ca, err := NewCA(now)
	if err != nil {
		t.Fatal(err)
	}
	n := startNode(t, ca, "127.0.0.1", now)
	defer n.stop()
	good, err := IssueController(ca, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := n.ping(t, clientCreds(t, ca, good, "127.0.0.1")); err != nil {
		t.Fatalf("the panel's certificate: %v", err)
	}

	refused := func(what string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s was accepted", what)
		}
	}
	// No TLS at all.
	cc, err := grpc.NewClient(n.addr, grpc.WithTransportCredentials(insecureCreds()))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	_, err = agentv1.NewAgentServiceClient(cc).Ping(ctx, &agentv1.PingRequest{})
	cancel()
	cc.Close()
	refused("plain TCP", err)

	// TLS with no client certificate.
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(ca.Cert))
	refused("a client with no certificate", n.ping(t, credentials.NewTLS(&tls.Config{RootCAs: pool, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS13})))

	// A certificate of another authority with the right name.
	other, _ := NewCA(now)
	foreign, _ := IssueController(other, now)
	refused("a certificate of another authority", n.ping(t, clientCreds(t, ca, foreign, "127.0.0.1")))

	// An expired certificate.
	old, _ := IssueController(ca, now.Add(-3*leafLife))
	refused("an expired certificate", n.ping(t, clientCreds(t, ca, old, "127.0.0.1")))

	// The authority's own client certificate with another name: a node's, or any other.
	someone, err := issue(ca, now, &x509.Certificate{Subject: pkix.Name{CommonName: "someone"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
	if err != nil {
		t.Fatal(err)
	}
	err = n.ping(t, clientCreds(t, ca, someone, "127.0.0.1"))
	if status.Code(err) != codes.PermissionDenied {
		t.Errorf("a certificate of the authority with another name: %v", err)
	}
	// A server certificate used as a client one (another node's, say).
	node2, _ := IssueNode(ca, now, "127.0.0.1")
	refused("another node's certificate", n.ping(t, clientCreds(t, ca, node2, "127.0.0.1")))

	// The panel checks the node too: its name, and its authority.
	refused("a node whose name is not the one dialled", n.ping(t, clientCreds(t, ca, good, "other.example")))
	otherPanel, _ := IssueController(other, now)
	refused("a node of another authority", n.ping(t, clientCreds(t, other, otherPanel, "127.0.0.1")))
}

func TestNodeCertificateForAName(t *testing.T) {
	ca, _ := NewCA(time.Now())
	k, err := IssueNode(ca, time.Now(), "node1.example.com")
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(ca.Cert))
	cert, err := tls.X509KeyPair([]byte(k.Cert), []byte(k.Key))
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(cert.Certificate[0])
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "node1.example.com", KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		t.Errorf("for its own name: %v", err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "node2.example.com", KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err == nil {
		t.Error("for another name")
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "node1.example.com", KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err == nil {
		t.Error("a node's certificate must not do for a client")
	}
}

func insecureCreds() credentials.TransportCredentials { return insecure.NewCredentials() }

// A node takes only a server certificate of the panel's authority for a new one: a wrong push cannot lock the panel out.
func TestNodeCertInstallRefusals(t *testing.T) {
	now := time.Now()
	ca, _ := NewCA(now)
	other, _ := NewCA(now)
	dir := t.TempDir()
	w := func(n, c string) string {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	nc := &agentrpc.NodeCerts{Cert: w("c.pem", "x"), Key: w("k.pem", "x"), CA: w("ca.pem", ca.Cert)}
	good, _ := IssueNode(ca, now, "127.0.0.1")
	foreign, _ := IssueNode(other, now, "127.0.0.1")
	client, _ := IssueController(ca, now)
	old, _ := IssueNode(ca, now.Add(-3*365*24*time.Hour), "127.0.0.1")
	for what, k := range map[string]Keys{"another authority": foreign, "a client certificate": client, "an expired one": old} {
		if _, err := nc.Install(k.Cert, k.Key); err == nil {
			t.Errorf("%s was accepted", what)
		}
	}
	if _, err := nc.Install(good.Cert, foreign.Key); err == nil {
		t.Error("a certificate with another key was accepted")
	}
	if b, _ := os.ReadFile(nc.Cert); string(b) != "x" {
		t.Error("a refused certificate was written")
	}
	if _, err := nc.Install(good.Cert, good.Key); err != nil {
		t.Fatal(err)
	}
	if _, err := (&agentrpc.NodeCerts{}).Install(good.Cert, good.Key); err == nil {
		t.Error("an agent that is not a node took a certificate")
	}
}
