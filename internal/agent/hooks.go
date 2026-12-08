package agent

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/execx"
)

// Admin hooks and pre-hooks (ADR-0094): programs the admin puts in
// /etc/xcp/hooks/<event>.<phase>.d/ run as root when something happens. A
// pre-hook that exits non-zero stops the action, with its first line of output
// as the reason; a post-hook cannot stop anything.

// HooksDir is where the admin's hooks live.
const HooksDir = "/etc/xcp/hooks"

// Hook phases.
const (
	HookPre  = "pre"
	HookPost = "post"
)

// HookEvents are the events that run hooks.
var HookEvents = []string{"account.create", "account.suspend", "account.unsuspend", "account.terminate"}

// Limits of a hook run.
const (
	hookPreTimeout  = 10 * time.Second
	hookPostTimeout = 60 * time.Second
	hookOutputMax   = 4096
	hookMessageMax  = 300
	hookPayloadMax  = 64 << 10
	hookMaxScripts  = 50
)

var hookEventRe = regexp.MustCompile(`^[a-z]{2,16}\.[a-z_]{2,24}$`)

// Hooks runs the admin's hooks.
type Hooks struct {
	// Root is the hooks folder; "" is HooksDir.
	Root string
	// Owner is the user ID the folders and programs must belong to (0: root).
	Owner int
	// PreTimeout and PostTimeout replace the limits (tests); 0 is the default.
	PreTimeout, PostTimeout time.Duration
	// SkipOwnerCheck turns the ownership check off (tests on files made by the test user).
	SkipOwnerCheck bool
}

// HookResult is what one program did.
type HookResult struct {
	Name     string
	ExitCode int
	TimedOut bool
	Output   string
}

// HookOutcome is the result of running the hooks of one event and phase.
type HookOutcome struct {
	Blocked   bool
	BlockedBy string
	Message   string
	Results   []HookResult
}

// HookScript is a program found in a hook folder, for the admin's list.
type HookScript struct {
	Event, Phase, Name string
	Problem            string // why it will not run: "" if it will
}

func (h *Hooks) root() string {
	if h.Root != "" {
		return h.Root
	}
	return HooksDir
}

// checkHookTarget reports why a folder or program cannot be trusted to run as root.
func (h *Hooks) checkTarget(info fs.FileInfo) string {
	if !h.SkipOwnerCheck {
		uid, _, ok := ownerOf(info)
		if !ok || uid != h.Owner {
			return "it is not owned by root"
		}
	}
	if info.Mode().Perm()&0o022 != 0 {
		return "it can be written by others (mode " + fmt.Sprintf("%04o", info.Mode().Perm()) + ")"
	}
	return ""
}

// scripts lists the programs of an event's folder in the order they run, and
// the ones that will not run, with why.
func (h *Hooks) scripts(event, phase string) (run []string, skipped []HookScript, dirProblem string, err error) {
	dir := filepath.Join(h.root(), event+"."+phase+".d")
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, "", nil
	}
	if err != nil {
		return nil, nil, "", err
	}
	if !info.IsDir() {
		return nil, nil, "it is not a folder", nil
	}
	if p := h.checkTarget(info); p != "" {
		return nil, nil, "the folder: " + p, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, "", err
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || strings.HasSuffix(name, "~") || strings.HasSuffix(name, ".dpkg-old") || strings.HasSuffix(name, ".dpkg-new") {
			continue
		}
		s := HookScript{Event: event, Phase: phase, Name: name}
		fi, err := os.Lstat(filepath.Join(dir, name))
		switch {
		case err != nil:
			s.Problem = err.Error()
		case !fi.Mode().IsRegular():
			s.Problem = "it is not a plain file"
		case fi.Mode().Perm()&0o111 == 0:
			continue // not executable: a note or a disabled hook
		default:
			s.Problem = h.checkTarget(fi)
		}
		if s.Problem != "" {
			skipped = append(skipped, s)
			continue
		}
		run = append(run, name)
	}
	slices.Sort(run)
	if len(run)+len(skipped) > hookMaxScripts {
		return nil, nil, fmt.Sprintf("more than %d programs", hookMaxScripts), nil
	}
	return run, skipped, "", nil
}

// List returns every program in the hook folders of the known events.
func (h *Hooks) List() ([]HookScript, error) {
	var out []HookScript
	for _, ev := range HookEvents {
		for _, ph := range []string{HookPre, HookPost} {
			run, skipped, dirProblem, err := h.scripts(ev, ph)
			if err != nil {
				return nil, err
			}
			if dirProblem != "" {
				out = append(out, HookScript{Event: ev, Phase: ph, Name: ".", Problem: dirProblem})
				continue
			}
			for _, n := range run {
				out = append(out, HookScript{Event: ev, Phase: ph, Name: n})
			}
			out = append(out, skipped...)
		}
	}
	return out, nil
}

// Run runs the hooks of an event and phase with the payload on their standard
// input. For a pre-hook it stops at the first program that fails, times out or
// cannot be trusted, and the action is blocked; a folder or program that is
// not trusted blocks too, so that a hook meant to stop something cannot be
// skipped by a bad permission. A post-hook runs every program, whatever the others did.
func (h *Hooks) Run(ctx context.Context, event, phase string, payload []byte) (HookOutcome, error) {
	var out HookOutcome
	if !hookEventRe.MatchString(event) || !slices.Contains(HookEvents, event) {
		return out, invalid("unknown event %q", event)
	}
	if phase != HookPre && phase != HookPost {
		return out, invalid("phase must be pre or post")
	}
	if len(payload) > hookPayloadMax {
		return out, invalid("the payload is too large")
	}
	run, skipped, dirProblem, err := h.scripts(event, phase)
	if err != nil {
		return out, err
	}
	if phase == HookPre {
		if dirProblem != "" {
			return HookOutcome{Blocked: true, BlockedBy: ".", Message: "the hook folder cannot be trusted: " + dirProblem}, nil
		}
		if len(skipped) > 0 {
			s := skipped[0]
			return HookOutcome{Blocked: true, BlockedBy: s.Name, Message: s.Name + " cannot be run: " + s.Problem}, nil
		}
	}
	timeout := cmp.Or(h.PostTimeout, hookPostTimeout)
	if phase == HookPre {
		timeout = cmp.Or(h.PreTimeout, hookPreTimeout)
	}
	dir := filepath.Join(h.root(), event+"."+phase+".d")
	for _, name := range run {
		res := h.runOne(ctx, filepath.Join(dir, name), name, event, phase, payload, timeout)
		out.Results = append(out.Results, res)
		if phase == HookPre && (res.ExitCode != 0 || res.TimedOut) {
			out.Blocked, out.BlockedBy = true, name
			out.Message = hookMessage(res)
			return out, nil
		}
	}
	return out, nil
}

func hookMessage(r HookResult) string {
	if r.TimedOut {
		return r.Name + " did not finish in time"
	}
	if m := firstLine(r.Output); m != "" {
		return m
	}
	return fmt.Sprintf("%s refused it (exit %d)", r.Name, r.ExitCode)
}

// firstLine is the first non-empty line, cut short, without control characters.
func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		l = strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f {
				return -1
			}
			return r
		}, l)
		if l = strings.TrimSpace(l); l != "" {
			if len(l) > hookMessageMax {
				l = strings.ToValidUTF8(l[:hookMessageMax], "") + "…"
			}
			return l
		}
	}
	return ""
}

func (h *Hooks) runOne(ctx context.Context, path, name, event, phase string, payload []byte, timeout time.Duration) HookResult {
	res := HookResult{Name: name}
	// A program of the admin's own, in a folder only root may write (checked by
	// the caller): the runner allows exactly this path.
	r, err := execx.NewRunner(path)
	if err != nil {
		res.ExitCode, res.Output = -1, err.Error()
		return res
	}
	out, err := r.Run(ctx, execx.Cmd{
		Path: path, Dir: "/", Stdin: bytes.NewReader(payload), Timeout: timeout, MaxOutput: hookOutputMax, Reap: true,
		Env: []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/", "LANG=C.UTF-8", "XCP_EVENT=" + event, "XCP_PHASE=" + phase},
	})
	res.Output = strings.ToValidUTF8(string(out.Stdout)+string(out.Stderr), "")
	res.ExitCode = out.ExitCode
	var ee *execx.ExitError
	switch {
	case err == nil:
	case errors.Is(err, context.DeadlineExceeded):
		res.TimedOut, res.ExitCode = true, -1
	case errors.As(err, &ee):
		res.ExitCode = ee.ExitCode
	default:
		res.ExitCode, res.Output = -1, err.Error()
	}
	if res.ExitCode == 0 && err != nil {
		res.ExitCode = -1
	}
	return res
}
