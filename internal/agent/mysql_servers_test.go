package agent

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func testCA(t *testing.T) string {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test ca"}, NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func goodServer(id string) MySQLServer {
	return MySQLServer{ID: id, Host: "db1.example.com", Port: 3306, User: "xcp_admin", Password: "a long admin password", ClientHost: "203.0.113.5"}
}

func TestCheckMySQLServer(t *testing.T) {
	if err := CheckMySQLServer(goodServer("db1")); err != nil {
		t.Fatal(err)
	}
	ca := testCA(t)
	ok := goodServer("db1")
	ok.CA = ca
	ok.Host = "192.0.2.9"
	ok.ClientHost = "203.0.113.0/255.255.255.0"
	if err := CheckMySQLServer(ok); err != nil {
		t.Errorf("an IP host, a CA and a network: %v", err)
	}
	for name, mut := range map[string]func(*MySQLServer){
		"id upper":         func(s *MySQLServer) { s.ID = "DB1" },
		"id empty":         func(s *MySQLServer) { s.ID = "" },
		"id slash":         func(s *MySQLServer) { s.ID = "a/b" },
		"host with space":  func(s *MySQLServer) { s.Host = "db 1" },
		"host with path":   func(s *MySQLServer) { s.Host = "db1/../x" },
		"host empty":       func(s *MySQLServer) { s.Host = "" },
		"port 0":           func(s *MySQLServer) { s.Port = 0 },
		"port high":        func(s *MySQLServer) { s.Port = 70000 },
		"user quote":       func(s *MySQLServer) { s.User = "a'b" },
		"user long":        func(s *MySQLServer) { s.User = strings.Repeat("a", 33) },
		"no password":      func(s *MySQLServer) { s.Password = "" },
		"password newline": func(s *MySQLServer) { s.Password = "a\nb" },
		"no client host":   func(s *MySQLServer) { s.ClientHost = "" },
		"any client host":  func(s *MySQLServer) { s.ClientHost = "%" },
		"bad client host":  func(s *MySQLServer) { s.ClientHost = "not a host" },
		"bad CA":           func(s *MySQLServer) { s.CA = "not pem" },
	} {
		s := goodServer("db1")
		mut(&s)
		if err := CheckMySQLServer(s); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestServersKeptRootOnlyAndReloaded(t *testing.T) {
	dir := t.TempDir()
	m := &MySQL{ServersFile: filepath.Join(dir, "db-servers.json")}
	if err := m.LoadServers(); err != nil {
		t.Fatalf("no file: %v", err)
	}
	if err := m.SetServers([]MySQLServer{goodServer("db2"), goodServer("db1")}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(m.ServersFile); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0) {
		t.Errorf("the file must be private: %v %v", fi, err)
	}
	m2 := &MySQL{ServersFile: m.ServersFile}
	if err := m2.LoadServers(); err != nil {
		t.Fatal(err)
	}
	if ids := m2.ServerIDs(); strings.Join(ids, ",") != "db1,db2" {
		t.Errorf("after a restart: %v", ids)
	}
	if err := m.SetServers([]MySQLServer{goodServer("db1"), goodServer("db1")}); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("a duplicate id: %v", err)
	}
	if ids := m.ServerIDs(); len(ids) != 2 {
		t.Errorf("a refused list changed the servers: %v", ids)
	}
	bad := goodServer("db3")
	bad.Port = 0
	if err := m.SetServers([]MySQLServer{goodServer("db1"), bad}); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("a bad profile: %v", err)
	}
	if b, _ := os.ReadFile(m.ServersFile); strings.Contains(string(b), "db3") {
		t.Error("a refused list was written")
	}
	if err := m.SetServers(nil); err != nil || len(m.ServerIDs()) != 0 {
		t.Errorf("removing all: %v %v", err, m.ServerIDs())
	}
	_ = os.WriteFile(m.ServersFile, []byte("{not json"), 0o600)
	if err := (&MySQL{ServersFile: m.ServersFile}).LoadServers(); err == nil {
		t.Error("a broken file was accepted")
	}
}

func TestContextTargetsAndLocks(t *testing.T) {
	m := &MySQL{ServersFile: filepath.Join(t.TempDir(), "s.json")}
	if err := m.SetServers([]MySQLServer{goodServer("db1")}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if m.clientHost(ctx) != "localhost" || m.clientHost(WithMySQLServer(ctx, "db1")) != "203.0.113.5" {
		t.Error("the host users are made for")
	}
	if m.clientHost(WithMySQLServer(ctx, "nope")) != "localhost" {
		t.Log("an unknown server falls back for the host; the connection refuses it")
	}
	if _, err := m.conn(WithMySQLServer(ctx, "nope")); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("an unknown server: %v", err)
	}
	// A call on the external server holds its own lock only: this server's calls go on.
	unlock := m.lock(WithMySQLServer(ctx, "db1"))
	done := make(chan struct{})
	go func() {
		defer close(done)
		u := m.lock(ctx)
		u()
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("this server's lock waits for an external server's call")
	}
	// And the same external server's calls queue.
	got := make(chan struct{})
	go func() {
		u := m.lock(WithMySQLServer(ctx, "db1"))
		close(got)
		u()
	}()
	select {
	case <-got:
		t.Fatal("two calls on one external server ran together")
	case <-time.After(100 * time.Millisecond):
	}
	unlock()
	select {
	case <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("the waiting call never ran")
	}
	// Taking a server away closes what was open on it, and a new profile with the same id starts clean.
	if err := m.SetServers(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := m.conn(WithMySQLServer(ctx, "db1")); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("a removed server: %v", err)
	}
}

func TestRemoteClientFlags(t *testing.T) {
	m := &MySQL{ServersFile: filepath.Join(t.TempDir(), "s.json")}
	s := goodServer("db1")
	s.CA = testCA(t)
	if err := m.SetServers([]MySQLServer{s}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	args, env, done, err := m.remoteClient(ctx, "", "")
	if err != nil || args != nil || env != nil {
		t.Errorf("this server's own: %v %v %v", args, env, err)
	}
	done()
	args, env, done, err = m.remoteClient(WithMySQLServer(ctx, "db1"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"--host=db1.example.com", "--port=3306", "--user=xcp_admin", "--ssl", "--ssl-verify-server-cert", "--ssl-ca="} {
		if !strings.Contains(joined, want) {
			t.Errorf("flags lack %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "a long admin password") {
		t.Error("the password is in the arguments")
	}
	if !contains(env, "MYSQL_PWD=a long admin password") {
		t.Errorf("the password is not in the environment: %v", env)
	}
	var caFile string
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "--ssl-ca="); ok {
			caFile = v
		}
	}
	if b, err := os.ReadFile(caFile); err != nil || !strings.Contains(string(b), "BEGIN CERTIFICATE") {
		t.Errorf("the CA file: %v", err)
	}
	// A dump runs as the account (ADR-0244), so the account must be able to read it.
	if fi, _ := os.Stat(caFile); fi != nil && runtime.GOOS != "windows" && fi.Mode().Perm() != 0o644 {
		t.Errorf("the CA file's mode: %v", fi.Mode())
	}
	done()
	if _, err := os.Stat(caFile); err == nil {
		t.Error("the CA file stays")
	}
	// A temporary user's own login.
	_, env, done, _ = m.remoteClient(WithMySQLServer(ctx, "db1"), "xcprestore1", "temp pass")
	done()
	if !contains(env, "MYSQL_PWD=temp pass") {
		t.Errorf("the temporary user's password: %v", env)
	}
	if _, _, _, err := m.remoteClient(WithMySQLServer(ctx, "nope"), "", ""); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("an unknown server: %v", err)
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestRemoteTLSIsAlwaysVerified(t *testing.T) {
	s := goodServer("db1")
	cfg, err := s.dsnConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TLS == nil || cfg.TLS.InsecureSkipVerify || cfg.TLS.ServerName != "db1.example.com" || cfg.TLS.MinVersion < 0x0303 || cfg.AllowFallbackToPlaintext {
		t.Errorf("TLS: %+v", cfg.TLS)
	}
	s.CA = testCA(t)
	cfg, _ = s.dsnConfig()
	if cfg.TLS.RootCAs == nil {
		t.Error("the profile's CA is not used")
	}
}

func TestSignonRefusedOnExternalServer(t *testing.T) {
	m := &MySQL{ServersFile: filepath.Join(t.TempDir(), "s.json")}
	_ = m.SetServers([]MySQLServer{goodServer("db1")})
	if _, err := m.Signon(WithMySQLServer(context.Background(), "db1"), "alice", nil); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("phpMyAdmin on an external server: %v", err)
	}
}
