package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/dnsrr"
)

type bindEnv struct {
	b       *Bind
	dir     string
	conf    string
	calls   []string
	failChk error
	failCnf error
}

func newBindEnv(t *testing.T) *bindEnv {
	t.Helper()
	e := &bindEnv{dir: filepath.Join(t.TempDir(), "zones")}
	e.conf = filepath.Join(t.TempDir(), "xcp-zones.conf")
	if err := os.MkdirAll(e.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.conf, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	e.b = &Bind{ZoneDir: e.dir, Conf: e.conf, Now: func() time.Time { return now }}
	e.b.tool = func(_ context.Context, path string, args ...string) ([]byte, error) {
		e.calls = append(e.calls, filepath.Base(path)+" "+strings.Join(args[:min(len(args), 2)], " "))
		switch filepath.Base(path) {
		case "named-checkzone":
			return []byte("bad zone"), e.failChk
		case "named-checkconf":
			return []byte("bad conf"), e.failCnf
		}
		return nil, nil
	}
	return e
}

func (e *bindEnv) calledWith(prefix string) int {
	n := 0
	for _, c := range e.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func bindZoneOf(name string, recs ...dnsrr.Record) Zone {
	return Zone{Name: name, Nameservers: []string{"ns1." + name, "ns2." + name}, Hostmaster: "hostmaster." + name, Records: recs}
}

func rec(name, typ, content string) dnsrr.Record {
	return dnsrr.Record{Name: name, Type: typ, TTL: 300, Content: content}
}

func TestBindApplyNewAndUnchanged(t *testing.T) {
	e := newBindEnv(t)
	ctx := context.Background()
	z := bindZoneOf("example.com", rec("example.com", "A", "192.0.2.1"), rec("www.example.com", "CNAME", "example.com."), rec("example.com", "MX", "10 mail.example.com."))
	changed, err := e.b.Apply(ctx, z)
	if err != nil || !changed {
		t.Fatalf("%v %v", changed, err)
	}
	raw, err := os.ReadFile(filepath.Join(e.dir, "db.example.com"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"; xcp-zone secondaries=\n",
		"example.com. 3600 IN SOA ns1.example.com. hostmaster.example.com. 2026121400 10800 3600 604800 3600\n",
		"example.com. 300 IN A 192.0.2.1\n",
		"example.com. 3600 IN NS ns1.example.com.\n",
		"example.com. 300 IN MX 10 mail.example.com.\n",
		"www.example.com. 300 IN CNAME example.com.\n",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the zone file lacks %q:\n%s", want, raw)
		}
	}
	conf, _ := os.ReadFile(e.conf)
	if !strings.Contains(string(conf), fmt.Sprintf(`zone "example.com" { type primary; file %q; notify no; allow-transfer { none; }; };`, filepath.Join(e.dir, "db.example.com"))) {
		t.Errorf("conf:\n%s", conf)
	}
	if e.calledWith("named-checkzone -q example.com") != 1 || e.calledWith("named-checkconf") != 1 || e.calledWith("rndc reconfig") != 1 || e.calledWith("rndc reload") != 0 {
		t.Errorf("a new zone: %v", e.calls)
	}
	if ents, _ := os.ReadDir(e.dir); len(ents) != 1 {
		t.Errorf("leftovers in the zone folder: %v", ents)
	}
	// The same zone again: nothing changes, BIND is not touched.
	e.calls = nil
	if changed, err := e.b.Apply(ctx, z); err != nil || changed || len(e.calls) != 0 {
		t.Errorf("unchanged: %v %v %v", changed, err, e.calls)
	}
	if changed, err := e.b.Differs(ctx, z); err != nil || changed {
		t.Errorf("differs: %v %v", changed, err)
	}
}

func TestBindChangeBumpsSerialAndReloads(t *testing.T) {
	e := newBindEnv(t)
	ctx := context.Background()
	z := bindZoneOf("example.com", rec("example.com", "A", "192.0.2.1"))
	if _, err := e.b.Apply(ctx, z); err != nil {
		t.Fatal(err)
	}
	z2 := bindZoneOf("example.com", rec("example.com", "A", "192.0.2.2"))
	if changed, err := e.b.Differs(ctx, z2); err != nil || !changed {
		t.Fatalf("differs: %v %v", changed, err)
	}
	if raw, _ := os.ReadFile(filepath.Join(e.dir, "db.example.com")); !strings.Contains(string(raw), "192.0.2.1") {
		t.Fatal("Differs changed the file")
	}
	e.calls = nil
	if changed, err := e.b.Apply(ctx, z2); err != nil || !changed {
		t.Fatal(changed, err)
	}
	raw, _ := os.ReadFile(filepath.Join(e.dir, "db.example.com"))
	if !strings.Contains(string(raw), " 2026121401 ") || !strings.Contains(string(raw), "192.0.2.2") || strings.Contains(string(raw), "192.0.2.1") {
		t.Errorf("serial or records:\n%s", raw)
	}
	if e.calledWith("rndc reload example.com") != 1 || e.calledWith("rndc reconfig") != 0 {
		t.Errorf("an existing zone is reloaded, not reconfigured: %v", e.calls)
	}
	// A later day starts a new serial.
	e.b.Now = func() time.Time { return time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC) }
	if _, err := e.b.Apply(ctx, bindZoneOf("example.com", rec("example.com", "A", "192.0.2.3"))); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(filepath.Join(e.dir, "db.example.com")); !strings.Contains(string(raw), " 2026121500 ") {
		t.Errorf("next day:\n%s", raw)
	}
}

func TestBindSecondaries(t *testing.T) {
	e := newBindEnv(t)
	ctx := context.Background()
	z := bindZoneOf("example.com", rec("example.com", "A", "192.0.2.1"))
	z.Secondaries = []string{"198.51.100.7", "2001:db8::7"}
	if _, err := e.b.Apply(ctx, z); err != nil {
		t.Fatal(err)
	}
	conf, _ := os.ReadFile(e.conf)
	if !strings.Contains(string(conf), "notify explicit; also-notify { 198.51.100.7; 2001:db8::7; }; allow-transfer { 198.51.100.7; 2001:db8::7; };") {
		t.Errorf("conf:\n%s", conf)
	}
	e.calls = nil
	z.Secondaries = []string{"198.51.100.8"}
	if changed, err := e.b.Apply(ctx, z); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if e.calledWith("rndc reconfig") != 1 {
		t.Errorf("a changed secondary list is reconfigured: %v", e.calls)
	}
	z.Secondaries = []string{"not an address"}
	if _, err := e.b.Apply(ctx, z); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("a bad secondary: %v", err)
	}
}

func TestBindRefusals(t *testing.T) {
	e := newBindEnv(t)
	ctx := context.Background()
	z := bindZoneOf("example.com", rec("example.com", "A", "192.0.2.1"))
	if _, err := e.b.Apply(ctx, z); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(e.dir, "db.example.com"))
	// named-checkzone refuses: the old file stays, nothing is left behind.
	e.failChk = errors.New("exit 1")
	var vf *ValidationFailedError
	if _, err := e.b.Apply(ctx, bindZoneOf("example.com", rec("example.com", "A", "192.0.2.9"))); !errors.As(err, &vf) {
		t.Errorf("a zone BIND refuses: %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(e.dir, "db.example.com"))
	if string(before) != string(after) {
		t.Error("a refused zone replaced the old one")
	}
	if ents, _ := os.ReadDir(e.dir); len(ents) != 1 {
		t.Errorf("leftovers: %v", ents)
	}
	e.failChk = nil
	// named-checkconf refuses: the configuration goes back.
	oldConf, _ := os.ReadFile(e.conf)
	e.failCnf = errors.New("exit 1")
	if _, err := e.b.Apply(ctx, bindZoneOf("other.org", rec("other.org", "A", "192.0.2.5"))); !errors.As(err, &vf) {
		t.Errorf("a configuration BIND refuses: %v", err)
	}
	if conf, _ := os.ReadFile(e.conf); string(conf) != string(oldConf) {
		t.Errorf("the refused configuration stays:\n%s", conf)
	}
	e.failCnf = nil
	// DNSSEC is not offered.
	zs := bindZoneOf("signed.com", rec("signed.com", "A", "192.0.2.1"))
	zs.DNSSEC = true
	if _, err := e.b.Apply(ctx, zs); !errors.As(err, &vf) || !strings.Contains(err.Error(), "DNSSEC") {
		t.Errorf("DNSSEC: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "db.signed.com")); err == nil {
		t.Error("a refused zone was written")
	}
	// Bad zones and names never reach a file.
	bad := bindZoneOf("example.com", rec("example.com", "A", "not an address"))
	if _, err := e.b.Apply(ctx, bad); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("a bad record: %v", err)
	}
	for _, n := range []string{"../etc", "a/b", "Example.COM", "x y", ""} {
		if _, err := e.b.Delete(ctx, n); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("delete %q: %v", n, err)
		}
	}
}

func TestBindDeleteAndList(t *testing.T) {
	e := newBindEnv(t)
	ctx := context.Background()
	for _, n := range []string{"b.example", "a.example"} {
		if _, err := e.b.Apply(ctx, bindZoneOf(n, rec(n, "A", "192.0.2.1"))); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(e.dir, "db.notes"), []byte("something else"), 0o644)
	_ = os.WriteFile(filepath.Join(e.dir, "README"), []byte("x"), 0o644)
	if l, err := e.b.List(ctx); err != nil || strings.Join(l, ",") != "a.example,b.example" {
		t.Errorf("%v %v", l, err)
	}
	e.calls = nil
	if ok, err := e.b.Delete(ctx, "a.example"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if e.calledWith("rndc reconfig") != 1 {
		t.Errorf("a removed zone is reconfigured: %v", e.calls)
	}
	if conf, _ := os.ReadFile(e.conf); strings.Contains(string(conf), "a.example") || !strings.Contains(string(conf), "b.example") {
		t.Errorf("conf:\n%s", conf)
	}
	if ok, err := e.b.Delete(ctx, "a.example"); err != nil || ok {
		t.Errorf("deleting what is gone: %v %v", ok, err)
	}
	if k, err := e.b.DNSSECKeys(ctx, "b.example"); err != nil || len(k) != 0 {
		t.Errorf("keys: %v %v", k, err)
	}
}

func TestBindNotInstalled(t *testing.T) {
	b := &Bind{ZoneDir: t.TempDir(), Conf: filepath.Join(t.TempDir(), "missing.conf")}
	if _, err := b.List(context.Background()); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("list: %v", err)
	}
	if _, err := b.Apply(context.Background(), bindZoneOf("example.com")); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("apply: %v", err)
	}
}
