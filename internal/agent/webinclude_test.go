package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWebIncludeCheck(t *testing.T) {
	for _, ok := range []string{"", "Header set X-Test \"1\"\r\n<Location /x>\n\tRequire all denied\n</Location>\n", "# ünïcode comment"} {
		if err := CheckWebInclude(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for name, bad := range map[string]string{
		"close vhost": "</VirtualHost>\n<VirtualHost *:80>",
		"open vhost":  "< virtualhost *:443>",
		"nul":         "Header set A b\x00",
		"escape":      "Header set A \x1b[31m",
		"big":         strings.Repeat("# x\n", MaxWebInclude),
		"not utf8":    "Header set A \xff",
	} {
		if err := CheckWebInclude(bad); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := indentInclude("  Header set A 1\r\n\n<Location /x>\n  Require all denied\n</Location>  \n"); got != "    # Custom directives (ADM-WEB-03)\n    Header set A 1\n\n    <Location /x>\n      Require all denied\n    </Location>" {
		t.Errorf("indent: %q", got)
	}
	if indentInclude(" \n ") != "" {
		t.Error("blank directives render something")
	}
}

func TestSiteIncludes(t *testing.T) {
	w := testWeb()
	s := demoSite()
	s.Include = "Header set X-Account demo1"
	s.Vhosts[1].Include = "Header set X-Domain shop"
	if err := CheckSite(s); err != nil {
		t.Fatal(err)
	}
	got := string(render(vhostTmpl, w.data(s, false)))
	primary, shop, _ := strings.Cut(got, "ServerName shop.example")
	inc := "    IncludeOptional /etc/apache2/xcp/include.conf\n    # Custom directives (ADM-WEB-03)\n    Header set X-Account demo1\n"
	if !strings.Contains(primary, inc+"    ErrorLog") || strings.Contains(primary, "X-Domain") {
		t.Errorf("primary:\n%s", primary)
	}
	if !strings.Contains(shop, inc+"    # Custom directives (ADM-WEB-03)\n    Header set X-Domain shop\n    ErrorLog") {
		t.Errorf("shop:\n%s", shop)
	}
	// A suspended site runs none of them.
	s.Suspended = true
	if got := string(render(vhostTmpl, w.data(s, false))); strings.Contains(got, "Custom directives") || strings.Contains(got, "include.conf") {
		t.Errorf("suspended:\n%s", got)
	}
	s.Suspended = false
	s.Vhosts[0].Include = "</VirtualHost>"
	if err := CheckSite(s); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("a vhost tag: %v", err)
	}
}

func TestSetWebInclude(t *testing.T) {
	dir := t.TempDir()
	vhosts := filepath.Join(dir, "vhosts")
	if err := os.Mkdir(vhosts, 0o755); err != nil {
		t.Fatal(err)
	}
	svc := &fakeServices{}
	fail := false
	w := &Web{VhostDir: vhosts, Services: svc, versions: func() []string { return nil }, Check: func(context.Context, []string) error {
		if fail {
			return errors.New("apachectl -t: Invalid command 'Bogus'")
		}
		return nil
	}}
	if changed, err := w.SetWebInclude(context.Background(), "Header set X-Global 1\r\n"); err != nil || !changed {
		t.Fatalf("set: %v %v", changed, err)
	}
	file := filepath.Join(dir, WebIncludeConf)
	if b, _ := os.ReadFile(file); !strings.HasSuffix(string(b), "\nHeader set X-Global 1\n") {
		t.Errorf("file:\n%s", b)
	}
	fail = true
	if _, err := w.SetWebInclude(context.Background(), "Bogus"); err == nil {
		t.Fatal("a refused include was kept")
	}
	if b, _ := os.ReadFile(file); !strings.Contains(string(b), "X-Global") {
		t.Errorf("not put back:\n%s", b)
	}
	fail = false
	if _, err := w.SetWebInclude(context.Background(), "  "); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("an empty include leaves its file")
	}
}
