package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderNginx(t *testing.T) {
	certs := []nginxCert{{Names: []string{"example.com", "www.example.com"}, Cert: "/c/example.com.crt", Key: "/c/example.com.key"}}
	got := renderNginx([]string{"192.0.2.10", "2001:db8::10"}, certs, nil, "/p.crt", "/p.key")
	for _, want := range []string{
		"    listen 192.0.2.10:80 default_server;\n    listen [2001:db8::10]:80 default_server;\n",
		"        proxy_pass http://127.0.0.1:80;\n        proxy_set_header Host $host;\n",
		"    listen 192.0.2.10:443 ssl http2 default_server;\n",
		"    server_name _;\n    ssl_certificate /p.crt;\n",
		"    server_name example.com www.example.com;\n    ssl_certificate /c/example.com.crt;\n    ssl_certificate_key /c/example.com.key;\n",
		"proxy_pass https://127.0.0.1:443;\n        proxy_ssl_server_name on;\n        proxy_ssl_name $host;\n",
		"proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "listen 80") || strings.Contains(got, "127.0.0.1:80 ") {
		t.Errorf("Nginx must not take the loopback or all addresses:\n%s", got)
	}
}

func TestSiteCerts(t *testing.T) {
	dir := t.TempDir()
	write := func(rel string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil { //nolint:forbidigo // test fixture
			t.Fatal(err)
		}
	}
	write("alice/example.com.crt")
	write("alice/example.com.key")
	write("alice/_wildcard.example.com.crt")
	write("alice/_wildcard.example.com.key")
	write("bob/lonely.example.crt") // no key: left out
	got := siteCerts(dir)
	if len(got) != 2 || got[0].Names[0] != "*.example.com" || len(got[0].Names) != 1 || strings.Join(got[1].Names, " ") != "example.com www.example.com" {
		t.Errorf("certs: %+v", got)
	}
}

type orderServices struct {
	fakeServices
	failOn string
}

func (o *orderServices) Do(ctx context.Context, unit string, a Action) error {
	_ = o.fakeServices.Do(ctx, unit, a)
	if string(a)+" "+unit == o.failOn {
		return errors.New(o.failOn + " failed")
	}
	return nil
}

func TestSetFront(t *testing.T) {
	dir := t.TempDir()
	vhosts := filepath.Join(dir, "apache", "vhosts")
	if err := os.MkdirAll(vhosts, 0o755); err != nil {
		t.Fatal(err)
	}
	ports := filepath.Join(dir, "apache", "ports.conf")
	if err := os.WriteFile(ports, []byte(ubuntuPorts), 0o644); err != nil { //nolint:forbidigo // test fixture
		t.Fatal(err)
	}
	nginx := filepath.Join(dir, "nginx-bin")
	if err := os.WriteFile(nginx, nil, 0o600); err != nil { //nolint:forbidigo // test fixture
		t.Fatal(err)
	}
	svc := &orderServices{}
	w := &Web{
		VhostDir: vhosts, CertDir: filepath.Join(dir, "certs"), PortsConf: ports, NginxDir: filepath.Join(dir, "nginx"),
		FrontFile: filepath.Join(dir, "front"), NginxPath: nginx, Services: svc, versions: func() []string { return nil },
		Interfaces: func() []string { return []string{"192.0.2.10"} }, DefaultCert: "/p.crt", DefaultKey: "/p.key",
		Check: func(context.Context, []string) error { return nil },
	}
	if changed, err := w.SetFront(context.Background(), FrontNginx); err != nil || !changed || w.Front() != FrontNginx {
		t.Fatalf("nginx: %v %v %s", changed, err, w.Front())
	}
	if b, _ := os.ReadFile(ports); string(b) != frontPorts {
		t.Errorf("ports:\n%s", b)
	}
	if strings.Join(svc.did, ",") != "restart apache2.service,enable nginx.service,restart nginx.service" {
		t.Errorf("order: %v", svc.did)
	}
	svc.did, svc.failOn = nil, "restart apache2.service"
	if _, err := w.SetFront(context.Background(), FrontApache); err == nil {
		t.Fatal("a failed restart was accepted")
	}
	if b, _ := os.ReadFile(ports); string(b) != frontPorts || w.Front() != FrontNginx {
		t.Errorf("not rolled back: %s %s", b, w.Front())
	}
}

func TestMicrocache(t *testing.T) {
	w := &Web{FrontFile: filepath.Join(t.TempDir(), "front")}
	site := func(user string, cached ...string) Site {
		s := Site{Username: user}
		for _, n := range cached {
			s.Vhosts = append(s.Vhosts, Vhost{Name: n, Web: WebOptions{Microcache: true}})
		}
		s.Vhosts = append(s.Vhosts, Vhost{Name: user + ".example"})
		return s
	}
	if err := w.setMicrocache(site("alice", "a.example", "*.w.example")); err != nil {
		t.Fatal(err)
	}
	if err := w.setMicrocache(site("bob", "b.example")); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(w.microcacheNames(), " "); got != "*.w.example a.example b.example www.a.example www.b.example" {
		t.Errorf("names: %s", got)
	}
	if err := w.setMicrocache(site("bob")); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(w.microcacheNames(), " "); got != "*.w.example a.example www.a.example" {
		t.Errorf("after bob turned it off: %s", got)
	}

	conf := renderNginx([]string{"192.0.2.10"}, nil, []string{"a.example"}, "/p.crt", "/p.key")
	for _, want := range []string{
		"proxy_cache_path " + microcachePath + " ",
		"map $host $xcp_micro_site {\n    hostnames;\n    default 0;\n    a.example 1;\n}\n",
		"map $http_cookie$http_authorization $xcp_micro_anon {\n    '' 1;\n",
		"map $xcp_micro_site$xcp_micro_anon $xcp_micro_skip {\n    11 0;\n    default 1;\n}\n",
		"        proxy_no_cache $xcp_micro_skip;\n",
	} {
		if !strings.Contains(conf, want) {
			t.Errorf("missing %q in\n%s", want, conf)
		}
	}
	if n := strings.Count(conf, "proxy_cache xcp_micro;"); n != 2 {
		t.Errorf("the cache is in %d locations, want both", n)
	}
	if strings.Contains(renderNginx([]string{"192.0.2.10"}, nil, nil, "/p.crt", "/p.key"), "proxy_cache") {
		t.Error("no site cached, but the cache is set up")
	}
}
