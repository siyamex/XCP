package install

import (
	"strings"
	"testing"
)

func TestRenderIsolation(t *testing.T) {
	got := renderIsolation(33)
	for _, want := range []string{
		"delete table inet xcp_isolation\n", `oifname != "lo" accept`,
		"meta skuid { 10000-59999, 100000-4294967294 } tcp dport { 953, 5232, 6379, 8001, 8024, 8081, 11332-11335, 880, 881, 2444 } reject",
		"meta skuid 33 tcp dport { 953, 5232, 6379, 8001, 8024, 8081, 11332-11335 } reject",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(renderIsolation(0), "skuid 0 ") {
		t.Error("without a web server, root was held back")
	}
}

// The password is made once, and Redis and Rspamd get the same one.
func TestRedisPassword(t *testing.T) {
	e := newEnv(t)
	e.run(t, false)
	pw := strings.TrimSpace(string(e.read(t, RedisPasswordFile)))
	if len(pw) != 64 {
		t.Fatalf("password %q", pw)
	}
	e.run(t, false)
	if strings.TrimSpace(string(e.read(t, RedisPasswordFile))) != pw {
		t.Error("the password changed on a second run")
	}
	if c := string(e.read(t, RedisConf)); !strings.Contains(c, "\nrequirepass "+pw+"\n") {
		t.Errorf("Redis:\n%s", c)
	}
	if c := string(e.read(t, rspamdLocal+"/redis.conf")); !strings.Contains(c, `password = "`+pw+`";`) {
		t.Errorf("Rspamd:\n%s", c)
	}
	if c := string(e.read(t, RspamdController)); strings.Contains(c, "11334") || !strings.Contains(c, "mode=0600") {
		t.Errorf("controller:\n%s", c)
	}
}
