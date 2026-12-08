package agent

import (
	"context"
	"testing"
)

func TestHooksRefuseUnknownEvents(t *testing.T) {
	h := &Hooks{Root: t.TempDir(), SkipOwnerCheck: true}
	for _, ev := range []string{"", "../etc.passwd", "account.create/../x", "account.delete", "ACCOUNT.CREATE", "account"} {
		if _, err := h.Run(context.Background(), ev, HookPre, nil); err == nil {
			t.Errorf("event %q was accepted", ev)
		}
	}
	if _, err := h.Run(context.Background(), "account.create", "during", nil); err == nil {
		t.Error("an unknown phase was accepted")
	}
	if _, err := h.Run(context.Background(), "account.create", HookPre, make([]byte, hookPayloadMax+1)); err == nil {
		t.Error("a huge payload was accepted")
	}
	// No folder: nothing runs and nothing is blocked.
	out, err := h.Run(context.Background(), "account.create", HookPre, []byte("{}"))
	if err != nil || out.Blocked || len(out.Results) != 0 {
		t.Errorf("no hooks: %+v %v", out, err)
	}
}

func TestFirstLine(t *testing.T) {
	long := ""
	for range 400 {
		long += "x"
	}
	for in, want := range map[string]string{
		"":                           "",
		"\n\n  \n":                   "",
		"\n  no credit left  \nmore": "no credit left",
		"bad\x1b[31m thing\x00":      "bad[31m thing",
	} {
		if got := firstLine(in); got != want {
			t.Errorf("firstLine(%q) = %q, want %q", in, got, want)
		}
	}
	if got := firstLine(long); len(got) > hookMessageMax+len("…") {
		t.Errorf("a long line is %d bytes", len(got))
	}
}
