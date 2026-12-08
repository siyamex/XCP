//go:build linux

package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func hookDir(t *testing.T, event, phase string) (*Hooks, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, event+"."+phase+".d")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return &Hooks{Root: root, SkipOwnerCheck: true, PreTimeout: 2 * time.Second, PostTimeout: 2 * time.Second}, dir
}

func script(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, name), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestPreHookBlocksAtTheFirstFailure(t *testing.T) {
	h, dir := hookDir(t, "account.create", HookPre)
	marker := filepath.Join(t.TempDir(), "ran")
	script(t, dir, "10-ok", `echo ok >> `+marker)
	script(t, dir, "20-billing", `echo "no credit left for this customer"; echo second line; exit 3`)
	script(t, dir, "30-never", `echo never >> `+marker)
	out, err := h.Run(context.Background(), "account.create", HookPre, []byte(`{"username":"alice"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !out.Blocked || out.BlockedBy != "20-billing" || out.Message != "no credit left for this customer" {
		t.Fatalf("outcome: %+v", out)
	}
	if len(out.Results) != 2 || out.Results[1].ExitCode != 3 {
		t.Errorf("results: %+v", out.Results)
	}
	b, _ := os.ReadFile(marker)
	if string(b) != "ok\n" {
		t.Errorf("the programs that ran: %q", b)
	}
}

func TestPreHookPassesAndReceivesThePayload(t *testing.T) {
	h, dir := hookDir(t, "account.suspend", HookPre)
	seen := filepath.Join(t.TempDir(), "seen")
	script(t, dir, "10-log", `cat > `+seen+`; echo "$XCP_EVENT $XCP_PHASE" >> `+seen+`; exit 0`)
	// Not run: hidden, not executable, an editor's backup.
	script(t, dir, ".hidden", `exit 1`)
	script(t, dir, "20-backup~", `exit 1`)
	if err := os.WriteFile(filepath.Join(dir, "30-notes"), []byte("#!/bin/sh\nexit 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := h.Run(context.Background(), "account.suspend", HookPre, []byte(`{"username":"alice"}`))
	if err != nil || out.Blocked || len(out.Results) != 1 {
		t.Fatalf("outcome: %+v %v", out, err)
	}
	b, _ := os.ReadFile(seen)
	if !strings.Contains(string(b), `{"username":"alice"}`) || !strings.Contains(string(b), "account.suspend pre") {
		t.Errorf("the program saw %q", b)
	}
}

func TestPreHookTimeoutAndSilentFailureBlock(t *testing.T) {
	h, dir := hookDir(t, "account.terminate", HookPre)
	script(t, dir, "10-slow", `sleep 20`)
	start := time.Now()
	out, err := h.Run(context.Background(), "account.terminate", HookPre, nil)
	if err != nil || !out.Blocked || !out.Results[0].TimedOut || !strings.Contains(out.Message, "10-slow") {
		t.Fatalf("outcome: %+v %v", out, err)
	}
	if time.Since(start) > 8*time.Second {
		t.Errorf("took %v", time.Since(start))
	}
	if err := os.Remove(filepath.Join(dir, "10-slow")); err != nil {
		t.Fatal(err)
	}
	script(t, dir, "10-silent", `exit 1`)
	out, _ = h.Run(context.Background(), "account.terminate", HookPre, nil)
	if !out.Blocked || out.Message != "10-silent refused it (exit 1)" {
		t.Errorf("a silent refusal: %+v", out)
	}
}

func TestPostHooksAllRunAndCannotBlock(t *testing.T) {
	h, dir := hookDir(t, "account.unsuspend", HookPost)
	marker := filepath.Join(t.TempDir(), "ran")
	script(t, dir, "10-fails", `echo a >> `+marker+`; exit 9`)
	script(t, dir, "20-runs", `echo b >> `+marker)
	out, err := h.Run(context.Background(), "account.unsuspend", HookPost, nil)
	if err != nil || out.Blocked || len(out.Results) != 2 || out.Results[0].ExitCode != 9 || out.Results[1].ExitCode != 0 {
		t.Fatalf("outcome: %+v %v", out, err)
	}
	if b, _ := os.ReadFile(marker); string(b) != "a\nb\n" {
		t.Errorf("ran: %q", b)
	}
}

func TestHooksAreNotTrustedWhenOthersCanWriteThem(t *testing.T) {
	h, dir := hookDir(t, "account.create", HookPre)
	script(t, dir, "10-ok", `exit 0`)
	if err := os.Chmod(filepath.Join(dir, "10-ok"), 0o777); err != nil {
		t.Fatal(err)
	}
	out, _ := h.Run(context.Background(), "account.create", HookPre, nil)
	if !out.Blocked || out.BlockedBy != "10-ok" || !strings.Contains(out.Message, "written by others") {
		t.Errorf("a writable program: %+v", out)
	}
	list, _ := h.List()
	found := false
	for _, s := range list {
		found = found || (s.Name == "10-ok" && s.Problem != "")
	}
	if !found {
		t.Errorf("the list does not say why it will not run: %+v", list)
	}
	if err := os.Chmod(filepath.Join(dir, "10-ok"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	out, _ = h.Run(context.Background(), "account.create", HookPre, nil)
	if !out.Blocked || !strings.Contains(out.Message, "folder") {
		t.Errorf("a writable folder: %+v", out)
	}
	// A post-hook of an untrusted program is skipped, not run.
	ph, pdir := hookDir(t, "account.create", HookPost)
	marker := filepath.Join(t.TempDir(), "ran")
	script(t, pdir, "10-x", `echo x > `+marker)
	if err := os.Chmod(filepath.Join(pdir, "10-x"), 0o775); err != nil {
		t.Fatal(err)
	}
	pout, _ := ph.Run(context.Background(), "account.create", HookPost, nil)
	if _, err := os.Stat(marker); err == nil || pout.Blocked {
		t.Errorf("an untrusted post-hook ran: %+v", pout)
	}
	// Ownership: a folder that is not the expected user's is not trusted.
	oh, odir := hookDir(t, "account.create", HookPre)
	script(t, odir, "10-ok", `exit 0`)
	oh.SkipOwnerCheck, oh.Owner = false, os.Getuid()+1
	out, _ = oh.Run(context.Background(), "account.create", HookPre, nil)
	if !out.Blocked || !strings.Contains(out.Message, "not owned by root") {
		t.Errorf("a folder of another owner: %+v", out)
	}
}

func TestHookChildrenAreKilledAndOutputIsBounded(t *testing.T) {
	h, dir := hookDir(t, "account.create", HookPost)
	pidFile := filepath.Join(t.TempDir(), "pid")
	script(t, dir, "10-bg", `sleep 30 & echo $! > `+pidFile+`; head -c 100000 /dev/zero | tr '\0' x`)
	start := time.Now()
	out, err := h.Run(context.Background(), "account.create", HookPost, nil)
	if err != nil || len(out.Results) != 1 {
		t.Fatalf("outcome: %+v %v", out, err)
	}
	if time.Since(start) > 9*time.Second {
		t.Errorf("waited for a background process: %v", time.Since(start))
	}
	if len(out.Results[0].Output) > hookOutputMax {
		t.Errorf("output of %d bytes", len(out.Results[0].Output))
	}
	b, _ := os.ReadFile(pidFile)
	pid := strings.TrimSpace(string(b))
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat("/proc/" + pid); err == nil {
		if st, _ := os.ReadFile("/proc/" + pid + "/stat"); !strings.Contains(string(st), ") Z ") {
			t.Errorf("the background process %s is still running", pid)
		}
	}
}
