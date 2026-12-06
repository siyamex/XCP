package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApacheGlobal(t *testing.T) {
	if err := CheckApacheGlobal(DefaultApacheGlobal); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*ApacheGlobal){
		"timeout":   func(g *ApacheGlobal) { g.Timeout = 5 },
		"keepalive": func(g *ApacheGlobal) { g.KeepAliveTimeout = 0 },
		"requests":  func(g *ApacheGlobal) { g.MaxKeepAliveRequests = -1 },
		"workers":   func(g *ApacheGlobal) { g.MaxRequestWorkers = 5000 },
		"frame":     func(g *ApacheGlobal) { g.FrameOptions = "ALLOW-FROM x" },
		"referrer":  func(g *ApacheGlobal) { g.ReferrerPolicy = "unsafe-url\"\nHeader set X y" },
		"too few":   func(g *ApacheGlobal) { g.MaxRequestWorkers = 10 },
	} {
		g := DefaultApacheGlobal
		change(&g)
		if err := CheckApacheGlobal(g); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	g := ApacheGlobal{
		Timeout: 60, KeepAlive: false, KeepAliveTimeout: 3, MaxKeepAliveRequests: 0, MaxRequestWorkers: 260,
		HTTP2: true, Compression: false, Nosniff: true, FrameOptions: "SAMEORIGIN", ReferrerPolicy: "strict-origin-when-cross-origin", HideVersion: true,
	}
	out := renderApacheGlobal(g)
	for _, want := range []string{
		"Timeout 60\nKeepAlive Off\nKeepAliveTimeout 3\nMaxKeepAliveRequests 0\n",
		"ServerLimit 11\n    ThreadsPerChild 25\n    MaxRequestWorkers 275\n", // whole servers of 25 threads
		"LoadModule http2_module " + HTTP2Module, "Protocols h2 http/1.1\n",
		"SetEnv no-gzip 1\n",
		`Header always setifempty X-Content-Type-Options "nosniff"`, `Header always setifempty X-Frame-Options "SAMEORIGIN"`,
		`Header always setifempty Referrer-Policy "strict-origin-when-cross-origin"`,
		"ServerTokens Prod\nServerSignature Off\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	plain := renderApacheGlobal(DefaultApacheGlobal)
	if strings.Contains(plain, "Protocols") || strings.Contains(plain, "Header") || strings.Contains(plain, "ServerTokens") || !strings.Contains(plain, "AddOutputFilterByType DEFLATE") {
		t.Errorf("defaults:\n%s", plain)
	}
}

func TestSetApacheGlobal(t *testing.T) {
	dir := t.TempDir()
	vhosts := filepath.Join(dir, "vhosts")
	if err := os.Mkdir(vhosts, 0o755); err != nil {
		t.Fatal(err)
	}
	svc := &fakeServices{}
	fail := false
	w := &Web{VhostDir: vhosts, Services: svc, versions: func() []string { return nil }, Check: func(context.Context, []string) error {
		if fail {
			return errors.New("apachectl -t: bad")
		}
		return nil
	}}
	g := DefaultApacheGlobal
	g.HTTP2 = true
	if changed, err := w.SetApacheGlobal(context.Background(), g); err != nil || !changed {
		t.Fatalf("set: %v %v", changed, err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, ApacheGlobalConf))
	if !strings.Contains(string(b), "Protocols h2") || strings.Join(svc.did, ",") != "reload-or-restart apache2.service" {
		t.Errorf("file or reload:\n%s\n%v", b, svc.did)
	}
	fail = true
	g.HTTP2 = false
	if _, err := w.SetApacheGlobal(context.Background(), g); err == nil {
		t.Fatal("a failed check was accepted")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ApacheGlobalConf)); !strings.Contains(string(b), "Protocols h2") {
		t.Error("the old file was not put back")
	}

	// Stapling on or off restarts Apache; other changes reload it.
	fail = false
	for _, step := range []struct {
		stapling, http2 bool
		want            string
	}{{true, true, "restart"}, {true, false, "reload-or-restart"}, {false, false, "restart"}} {
		svc.did = nil
		g.OCSPStapling, g.HTTP2 = step.stapling, step.http2
		if _, err := w.SetApacheGlobal(context.Background(), g); err != nil {
			t.Fatal(err)
		}
		if strings.Join(svc.did, ",") != step.want+" apache2.service" {
			t.Errorf("stapling %v http2 %v: %v", step.stapling, step.http2, svc.did)
		}
	}
}

func TestPoolSettings(t *testing.T) {
	w := testWeb()
	s := demoSite()
	s.MaxChildren = 12
	s.PM, s.MaxRequests, s.TerminateTimeout = PMDynamic, 1000, 120
	got := string(render(poolTmpl, w.data(s, false)))
	for _, want := range []string{"pm = dynamic\npm.max_children = 12\npm.start_servers = 3\npm.min_spare_servers = 1\npm.max_spare_servers = 6\npm.max_requests = 1000\nrequest_terminate_timeout = 120s\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("dynamic pool:\n%s", got)
		}
	}
	s.PM, s.TerminateTimeout, s.IdleTimeout = PMStatic, 0, 99
	got = string(render(poolTmpl, w.data(s, false)))
	if !strings.Contains(got, "pm = static\npm.max_children = 12\npm.max_requests = 1000\n") || strings.Contains(got, "idle") || strings.Contains(got, "terminate") {
		t.Errorf("static pool:\n%s", got)
	}
	s.PM = PMOndemand
	got = string(render(poolTmpl, w.data(s, false)))
	if !strings.Contains(got, "pm = ondemand\npm.max_children = 12\npm.process_idle_timeout = 99s\n") {
		t.Errorf("ondemand pool:\n%s", got)
	}
	for _, bad := range []Site{{PM: "adaptive"}, {IdleTimeout: 4000}, {MaxRequests: 200000}, {TerminateTimeout: 9999}} {
		if err := checkPool(bad); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

func TestTLSSettings(t *testing.T) {
	for name, g := range map[string]ApacheGlobal{
		"profile": {TLSProfile: "legacy"},
		"hsts":    {HSTSMaxAgeDays: 1000},
	} {
		x := DefaultApacheGlobal
		x.TLSProfile, x.HSTSMaxAgeDays = g.TLSProfile, g.HSTSMaxAgeDays
		if err := CheckApacheGlobal(x); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	g := DefaultApacheGlobal
	g.TLSProfile, g.OCSPStapling, g.HSTSMaxAgeDays, g.HSTSSubdomains = TLSIntermediate, true, 365, true
	out := renderApacheGlobal(g)
	for _, want := range []string{
		"<IfModule mod_ssl.c>\n    SSLProtocol -all +TLSv1.2 +TLSv1.3\n    SSLCipherSuite " + IntermediateCiphers + "\n",
		"    SSLUseStapling On\n", "${APACHE_RUN_DIR}/ssl_stapling",
		"<If \"%{HTTPS} == 'on'\">\n        Header always setifempty Strict-Transport-Security \"max-age=31536000; includeSubDomains\"\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	g.TLSProfile, g.OCSPStapling, g.HSTSMaxAgeDays = TLSModern, false, 0
	out = renderApacheGlobal(g)
	if !strings.Contains(out, "SSLProtocol -all +TLSv1.3\n") || strings.Contains(out, "SSLCipherSuite") || strings.Contains(out, "Stapling") || strings.Contains(out, "Strict-Transport") {
		t.Errorf("modern:\n%s", out)
	}
	if strings.Contains(renderApacheGlobal(DefaultApacheGlobal), "mod_ssl") {
		t.Error("the defaults change TLS")
	}
}
