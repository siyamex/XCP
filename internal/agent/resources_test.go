package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func put(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil { //nolint:forbidigo,gosec // test fixture
		t.Fatal(err)
	}
}

func TestParseCounters(t *testing.T) {
	cpu := parseKeyed("usage_usec 1500000\nuser_usec 1000000\nsystem_usec 500000\nnr_periods 40\nnr_throttled 3\nthrottled_usec 120000\n\nbad line\nx notanumber\n")
	if cpu["usage_usec"] != 1500000 || cpu["throttled_usec"] != 120000 || cpu["nr_throttled"] != 3 || len(cpu) != 6 {
		t.Errorf("%v", cpu)
	}
	r, w := parseIOStat("8:0 rbytes=100 wbytes=200 rios=3 wios=4 dbytes=0 dios=0\n8:16 rbytes=1 wbytes=2 rios=1 wios=1\n")
	if r != 101 || w != 202 {
		t.Errorf("io %d %d", r, w)
	}
	if r, w := parseIOStat(""); r != 0 || w != 0 {
		t.Errorf("empty io %d %d", r, w)
	}
	dir := t.TempDir()
	put(t, dir, "a", "12345\n")
	put(t, dir, "max", "max\n")
	put(t, dir, "huge", "9223372036854771712\n") // a v1 "no limit"
	if cgNumber(filepath.Join(dir, "a")) != 12345 || cgNumber(filepath.Join(dir, "max")) != Unmeasured ||
		cgNumber(filepath.Join(dir, "huge")) != Unmeasured || cgNumber(filepath.Join(dir, "missing")) != Unmeasured {
		t.Error("number")
	}
}

func TestSampleCgroupV2(t *testing.T) {
	root := t.TempDir()
	put(t, root, "cgroup.controllers", "cpuset cpu io memory pids\n")
	s := "xcp.slice/xcp-u.slice/xcp-u-alice.slice/"
	put(t, root, s+"cpu.stat", "usage_usec 2000000\nuser_usec 1\nsystem_usec 1\nnr_throttled 2\nthrottled_usec 50000\n")
	put(t, root, s+"cpu.max", "50000 100000\n")
	put(t, root, s+"memory.current", "104857600\n")
	put(t, root, s+"memory.max", "536870912\n")
	put(t, root, s+"memory.events", "low 0\nhigh 0\nmax 4\noom 1\noom_kill 1\n")
	put(t, root, s+"pids.current", "17\n")
	put(t, root, s+"pids.max", "max\n")
	put(t, root, s+"pids.events", "max 2\n")
	put(t, root, s+"io.stat", "8:0 rbytes=1000 wbytes=3000 rios=1 wios=1\n")
	put(t, root, "xcp.slice/xcp-u.slice/xcp-u-bob.slice/cpu.stat", "usage_usec 5\n") // only CPU is known
	put(t, root, "xcp.slice/xcp-u.slice/xcp-u-Bad_Name.slice/cpu.stat", "usage_usec 5\n")
	put(t, root, "xcp.slice/xcp-u.slice/other.slice/cpu.stat", "usage_usec 5\n")
	put(t, root, "xcp.slice/xcp-u.slice/xcp-u-file.slice", "not a folder")

	got, ok := (&Resources{Root: root}).Sample()
	if !ok || len(got) != 2 {
		t.Fatalf("%v %+v", ok, got)
	}
	a, b := got[0], got[1]
	if a.Username != "alice" {
		a, b = b, a
	}
	want := ResourceSample{
		Username: "alice", CPUUsec: 2000000, ThrottledUsec: 50000, MemBytes: 104857600, MemHits: 4, OOMKills: 1, Pids: 17, PidHits: 2,
		ReadBytes: 1000, WriteBytes: 3000, MemLimitBytes: 536870912, PidLimit: Unmeasured, CPUQuotaMicros: 50000,
	}
	if a != want {
		t.Errorf("alice:\n got %+v\nwant %+v", a, want)
	}
	if b.Username != "bob" || b.CPUUsec != 5 || b.MemBytes != Unmeasured || b.Pids != Unmeasured || b.ReadBytes != Unmeasured || b.MemHits != Unmeasured {
		t.Errorf("bob: %+v", b)
	}
}

func TestSampleOlderLayout(t *testing.T) {
	root := t.TempDir()
	put(t, root, "unified/cgroup.controllers", "")
	s := "xcp.slice/xcp-u.slice/xcp-u-alice.slice/"
	put(t, root, "unified/"+s+"cpu.stat", "usage_usec 777\nuser_usec 1\nsystem_usec 1\n")
	put(t, root, "memory/"+s+"memory.usage_in_bytes", "2048\n")
	put(t, root, "memory/"+s+"memory.limit_in_bytes", "9223372036854771712\n")
	put(t, root, "memory/"+s+"memory.failcnt", "6\n")
	put(t, root, "memory/"+s+"memory.oom_control", "oom_kill_disable 0\nunder_oom 0\noom_kill 2\n")
	put(t, root, "pids/"+s+"pids.current", "9\n")
	put(t, root, "pids/"+s+"pids.max", "max\n")
	got, ok := (&Resources{Root: root}).Sample()
	if !ok || len(got) != 1 {
		t.Fatalf("%v %+v", ok, got)
	}
	g := got[0]
	if g.CPUUsec != 777 || g.MemBytes != 2048 || g.MemLimitBytes != Unmeasured || g.MemHits != 6 || g.OOMKills != 2 || g.Pids != 9 || g.ReadBytes != Unmeasured || g.ThrottledUsec != Unmeasured {
		t.Errorf("%+v", g)
	}
}

func TestSampleNoCgroups(t *testing.T) {
	if got, ok := (&Resources{Root: t.TempDir()}).Sample(); ok || len(got) != 0 {
		t.Errorf("a host with no cgroups: %v %v", ok, got)
	}
	root := t.TempDir()
	put(t, root, "cgroup.controllers", "cpu\n")
	if got, ok := (&Resources{Root: root}).Sample(); !ok || len(got) != 0 {
		t.Errorf("no account slices: %v %v", ok, got)
	}
}
