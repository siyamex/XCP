package install

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func (e *env) runNode(t *testing.T, bundle string) (*Result, error) {
	t.Helper()
	e.sys.calls = nil
	return Run(context.Background(), Options{
		Root: e.root, BinDir: e.bin, Hostname: "node1.example.com", IPs: []string{"203.0.113.5"},
		AdminUser: "admin", Node: true, NodeBundle: bundle, Out: io.Discard, Sys: e.sys,
	})
}

func writeBundle(t *testing.T, cert string) string {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"ca": "-----BEGIN CERTIFICATE-----\nCA\n-----END CERTIFICATE-----\n", "cert": cert, "key": "-----BEGIN EC PRIVATE KEY-----\nKEY\n-----END EC PRIVATE KEY-----\n", "listen": ":2555"})
	p := filepath.Join(t.TempDir(), "node-bundle.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNodeInstall(t *testing.T) {
	e := newEnv(t)
	if _, err := e.runNode(t, ""); err == nil || !strings.Contains(err.Error(), "--node-bundle") {
		t.Fatalf("a node without its bundle: %v", err)
	}
	bundle := writeBundle(t, "-----BEGIN CERTIFICATE-----\nNODE\n-----END CERTIFICATE-----\n")
	res, err := e.runNode(t, bundle)
	if err != nil {
		t.Fatal(err)
	}
	if res.AdminCreated || slices.Contains(e.sys.calls, "admin") {
		t.Error("a node has no admin")
	}
	for _, c := range e.sys.calls {
		if strings.Contains(c, "xcp-api") && strings.Contains(c, "enable") || strings.HasPrefix(c, "dns ") || c == "health" {
			t.Errorf("the panel's side was set up on a node: %q", c)
		}
	}
	if !slices.Contains(e.sys.calls, "systemctl enable --now xcp-agent.service xcp-logd.service xcp-firewall.service") {
		t.Errorf("the agent is not started: %q", e.sys.calls)
	}
	if !slices.Contains(e.sys.calls, "systemctl restart xcp-isolation.service") {
		t.Errorf("a node's accounts reach its internal services: %q", e.sys.calls)
	}
	if !slices.Contains(e.sys.calls, "mail install") {
		t.Errorf("a node serves its accounts' mail (ADR-0160): %q", e.sys.calls)
	}
	if !slices.Contains(e.sys.calls, "web install") || !slices.Contains(e.sys.calls, "systemctl restart xcp-agent.service xcp-logd.service") {
		t.Errorf("the web server and the agent restart: %q", e.sys.calls)
	}
	cfg := string(e.read(t, ConfigFile))
	for _, want := range []string{"[agent.node]", `listen = ":2555"`, `cert = "` + NodeCert + `"`, `key = "` + NodeKey + `"`, `client_ca = "` + NodeCA + `"`} {
		if !strings.Contains(cfg, want) {
			t.Errorf("the config lacks %q:\n%s", want, cfg)
		}
	}
	if !strings.Contains(string(e.read(t, NodeCert)), "NODE") || !strings.Contains(string(e.read(t, NodeCA)), "CA") {
		t.Error("the bundle was not put on the node")
	}
	if fi, err := os.Stat(filepath.Join(e.root, filepath.FromSlash(NodeKey))); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0) {
		t.Errorf("the key is not private: %v %v", fi, err)
	}
	if _, err := os.Stat(filepath.Join(e.root, filepath.FromSlash(MailmanSecret))); err == nil {
		t.Error("a node got mail things")
	}
	// A second run with nothing new changes nothing and restarts nothing.
	res, err = e.runNode(t, bundle)
	if err != nil || len(res.Changed) != 0 || slices.Contains(e.sys.calls, "systemctl restart xcp-agent.service xcp-logd.service") {
		t.Errorf("a second run: %v %v %q", res, err, e.sys.calls)
	}
	// Without the flag the bundle is kept, and a new bundle replaces the certificate and restarts the agent.
	if _, err := e.runNode(t, ""); err != nil {
		t.Errorf("a node keeps its bundle: %v", err)
	}
	if strings.Count(string(e.read(t, ConfigFile)), nodeSection) != 1 {
		t.Error("the node section was added twice")
	}
	if _, err := e.runNode(t, writeBundle(t, "-----BEGIN CERTIFICATE-----\nNEWER\n-----END CERTIFICATE-----\n")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(e.read(t, NodeCert)), "NEWER") || !slices.Contains(e.sys.calls, "systemctl restart xcp-agent.service xcp-logd.service") {
		t.Errorf("a new certificate: %q", e.sys.calls)
	}
	// A bundle that is not one is refused.
	bad := filepath.Join(t.TempDir(), "bad.json")
	_ = os.WriteFile(bad, []byte(`{"ca":""}`), 0o600)
	if _, err := e.runNode(t, bad); err == nil {
		t.Error("a bundle without a key was accepted")
	}
}
