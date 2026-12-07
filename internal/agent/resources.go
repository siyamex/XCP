package agent

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/siyamex/XCP/internal/validate"
)

// Resource use of the accounts (ADM-SVC-06, USR-DASH-09, ADR-0073): the
// counters the kernel keeps for each account's slice, read as they stand.
// The panel samples them every few minutes and works out what was used in
// between.

// The cgroup folders. Ubuntu 24.04 has one tree (cgroup v2); a host with the
// older layout keeps CPU time in the unified tree and memory and process
// counts in trees of their own, which are read as well.
const (
	CgroupRoot   = "/sys/fs/cgroup"
	accountSlice = "xcp.slice/xcp-u.slice"
)

// Unmeasured is the value of a counter that this host does not keep.
const Unmeasured = -1

// ResourceSample is the counters of one account's slice. Counters count
// from when the slice was made; Unmeasured says the host has none.
type ResourceSample struct {
	Username       string
	CPUUsec        int64 // CPU time used
	ThrottledUsec  int64 // CPU time wanted but held back by the CPU limit
	MemBytes       int64 // memory in use now
	MemHits        int64 // times the memory limit was reached
	OOMKills       int64 // processes killed for want of memory
	Pids           int64 // processes and threads now
	PidHits        int64 // times a process could not start for the limit on them
	ReadBytes      int64
	WriteBytes     int64
	MemLimitBytes  int64 // Unmeasured: none
	PidLimit       int64
	CPUQuotaMicros int64 // microseconds of CPU per 100 ms period; Unmeasured: none
}

// Resources reads the counters of the account slices.
type Resources struct {
	// Root is the cgroup file system; empty: CgroupRoot. Tests point it at
	// a folder of fixtures.
	Root string
}

func (r *Resources) root() string {
	if r.Root != "" {
		return r.Root
	}
	return CgroupRoot
}

// layout says where each kind of counter is.
type layout struct {
	cpu, mem, pids string // the tree that has them
	v2             bool   // memory and process files are cgroup v2's
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func (r *Resources) layout() (layout, bool) {
	root := r.root()
	switch {
	case exists(filepath.Join(root, "cgroup.controllers")):
		return layout{cpu: root, mem: root, pids: root, v2: true}, true
	case exists(filepath.Join(root, "unified", "cgroup.controllers")):
		return layout{cpu: filepath.Join(root, "unified"), mem: filepath.Join(root, "memory"), pids: filepath.Join(root, "pids")}, true
	}
	return layout{}, false
}

// parseKeyed reads "key value" lines, as cpu.stat and memory.events have.
func parseKeyed(text string) map[string]int64 {
	out := map[string]int64{}
	for line := range strings.SplitSeq(text, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			out[k] = n
		}
	}
	return out
}

// parseIOStat adds up the rbytes and wbytes of every device in io.stat
// ("8:0 rbytes=1 wbytes=2 rios=3 ...").
func parseIOStat(text string) (read, write int64) {
	for line := range strings.SplitSeq(text, "\n") {
		for _, f := range strings.Fields(line) {
			k, v, ok := strings.Cut(f, "=")
			if !ok {
				continue
			}
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				continue
			}
			switch k {
			case "rbytes":
				read += n
			case "wbytes":
				write += n
			}
		}
	}
	return read, write
}

// cgNumber reads a file with one number; "max" and a missing file are Unmeasured.
func cgNumber(path string) int64 {
	b, err := os.ReadFile(path) //nolint:gosec // G304: the kernel's own files
	if err != nil {
		return Unmeasured
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil || n < 0 || n > 1<<60 {
		return Unmeasured // "max", or a v1 limit that is "no limit" as a huge number
	}
	return n
}

func cgKeyed(path string) map[string]int64 {
	b, err := os.ReadFile(path) //nolint:gosec // G304: the kernel's own files
	if err != nil {
		return nil
	}
	return parseKeyed(string(b))
}

// Sample reads the counters of every account that has a slice with
// something running in it. ok is false on a host with no cgroup file system
// the panel can read.
func (r *Resources) Sample() (out []ResourceSample, ok bool) {
	l, ok := r.layout()
	if !ok {
		return nil, false
	}
	entries, err := os.ReadDir(filepath.Join(l.cpu, accountSlice))
	if err != nil {
		return nil, true // no account has run anything yet
	}
	for _, e := range entries {
		name := e.Name()
		user, found := strings.CutPrefix(name, "xcp-u-")
		if !found || !strings.HasSuffix(user, ".slice") || !e.IsDir() {
			continue
		}
		user = strings.TrimSuffix(user, ".slice")
		if validate.Username(user) != nil {
			continue
		}
		s := ResourceSample{
			Username: user, CPUUsec: Unmeasured, ThrottledUsec: Unmeasured, MemBytes: Unmeasured, MemHits: Unmeasured, OOMKills: Unmeasured,
			Pids: Unmeasured, PidHits: Unmeasured, ReadBytes: Unmeasured, WriteBytes: Unmeasured,
			MemLimitBytes: Unmeasured, PidLimit: Unmeasured, CPUQuotaMicros: Unmeasured,
		}
		dir := filepath.Join(accountSlice, name)
		if cpu := cgKeyed(filepath.Join(l.cpu, dir, "cpu.stat")); cpu != nil {
			if v, ok := cpu["usage_usec"]; ok {
				s.CPUUsec = v
			}
			if v, ok := cpu["throttled_usec"]; ok {
				s.ThrottledUsec = v
			}
		}
		if l.v2 {
			s.MemBytes = cgNumber(filepath.Join(l.mem, dir, "memory.current"))
			s.MemLimitBytes = cgNumber(filepath.Join(l.mem, dir, "memory.max"))
			if ev := cgKeyed(filepath.Join(l.mem, dir, "memory.events")); ev != nil {
				s.MemHits, s.OOMKills = ev["max"], ev["oom_kill"]
			}
			s.Pids = cgNumber(filepath.Join(l.pids, dir, "pids.current"))
			s.PidLimit = cgNumber(filepath.Join(l.pids, dir, "pids.max"))
			if ev := cgKeyed(filepath.Join(l.pids, dir, "pids.events")); ev != nil {
				s.PidHits = ev["max"]
			}
			if b, err := os.ReadFile(filepath.Join(l.cpu, dir, "io.stat")); err == nil { //nolint:gosec // G304: the kernel's own file
				s.ReadBytes, s.WriteBytes = parseIOStat(string(b))
			}
			if b, err := os.ReadFile(filepath.Join(l.cpu, dir, "cpu.max")); err == nil { //nolint:gosec // G304: the kernel's own file
				if q, _, ok := strings.Cut(strings.TrimSpace(string(b)), " "); ok && q != "max" {
					if n, err := strconv.ParseInt(q, 10, 64); err == nil {
						s.CPUQuotaMicros = n
					}
				}
			}
		} else {
			// The older layout: memory and processes in their own trees, no I/O by account.
			s.MemBytes = cgNumber(filepath.Join(l.mem, dir, "memory.usage_in_bytes"))
			s.MemLimitBytes = cgNumber(filepath.Join(l.mem, dir, "memory.limit_in_bytes"))
			s.MemHits = cgNumber(filepath.Join(l.mem, dir, "memory.failcnt"))
			if ev := cgKeyed(filepath.Join(l.mem, dir, "memory.oom_control")); ev != nil {
				if v, ok := ev["oom_kill"]; ok {
					s.OOMKills = v
				}
			}
			s.Pids = cgNumber(filepath.Join(l.pids, dir, "pids.current"))
			s.PidLimit = cgNumber(filepath.Join(l.pids, dir, "pids.max"))
		}
		out = append(out, s)
	}
	return out, true
}
