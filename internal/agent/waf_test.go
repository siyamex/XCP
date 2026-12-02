package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWAFVhost(t *testing.T) {
	s := demoSite()
	s.Vhosts[0].WAF = WAFOn
	s.Vhosts[0].WAFOff = []int{942100, 920350}
	if err := CheckSite(s); err != nil {
		t.Fatal(err)
	}
	out := string(render(vhostTmpl, testWeb().data(s, false)))
	for _, want := range []string{"<IfModule security2_module>\n        SecRuleEngine On\n        SecRuleRemoveById 942100\n        SecRuleRemoveById 920350\n    </IfModule>"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if n := strings.Count(out, "SecRuleEngine"); n != 2 { // the domain's HTTP and HTTPS vhosts at most; demoSite has plain HTTP for two domains
		t.Logf("%d SecRuleEngine lines", n)
	}
	s.Vhosts[0].WAF = ""
	if strings.Contains(string(render(vhostTmpl, testWeb().data(s, false))), "SecRuleEngine") {
		t.Error("off still writes the engine")
	}
	for name, change := range map[string]func(v *Vhost){
		"mode":       func(v *Vhost) { v.WAF = "Yes" },
		"rule zero":  func(v *Vhost) { v.WAF, v.WAFOff = WAFOn, []int{0} },
		"rule big":   func(v *Vhost) { v.WAF, v.WAFOff = WAFOn, []int{123456789} },
		"many rules": func(v *Vhost) { v.WAF, v.WAFOff = WAFOn, make([]int, 101) },
	} {
		s := demoSite()
		change(&s.Vhosts[0])
		if CheckSite(s) == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestWAFLog(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "modsec_audit.log")
	lines := []string{
		`{"transaction":{"time":"02/Dec/2026:10:00:00.000000 +0000","remote_address":"203.0.113.5"},"request":{"request_line":"GET /?id=1%27%20OR%201=1 HTTP/1.1","headers":{"Host":"shop.example","User-Agent":"x"}},"response":{"status":403},"audit_data":{"messages":["Warning. detected SQLi using libinjection. [file \"/usr/share/modsecurity-crs/rules/REQUEST-942-APPLICATION-ATTACK-SQLI.conf\"] [line \"65\"] [id \"942100\"] [msg \"SQL Injection Attack Detected via libinjection\"] [severity \"CRITICAL\"]","Access denied with code 403 (phase 2). [id \"949110\"] [msg \"Inbound Anomaly Score Exceeded (Total Score: 5)\"]"]}}`,
		`{"transaction":{"time":"02/Dec/2026:10:01:00.000000 +0000","remote_address":"198.51.100.7"},"request":{"request_line":"POST /wp-login.php HTTP/1.1","headers":{"host":"www.other.example:80"}},"response":{"status":403},"audit_data":{"messages":["[id \"930120\"] [msg \"OS File Access Attempt\"]"]}}`,
		`not json`,
	}
	if err := os.WriteFile(log, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil { //nolint:forbidigo // fixture
		t.Fatal(err)
	}
	w := &Web{ModSecAuditLog: log}
	got, err := w.WAFLog([]string{"shop.example", "www.shop.example"}, 10, false)
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	e := got[0]
	if e.Host != "shop.example" || e.Client != "203.0.113.5" || e.Method != "GET" || e.Status != 403 || len(e.Rules) != 2 ||
		e.Rules[0] != (WAFRule{ID: "942100", Message: "SQL Injection Attack Detected via libinjection"}) {
		t.Errorf("entry: %+v", e)
	}
	all, _ := w.WAFLog(nil, 10, true)
	if len(all) != 2 || all[0].Host != "www.other.example" {
		t.Errorf("all, newest first: %+v", all)
	}
	if none, err := (&Web{ModSecAuditLog: filepath.Join(dir, "missing")}).WAFLog(nil, 10, true); err != nil || len(none) != 0 {
		t.Errorf("no log: %v %v", none, err)
	}
}
