package agent

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCompilerBinaries(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!"), 0o755); err != nil { //nolint:forbidigo // test fixture
			t.Fatal(err)
		}
	}
	write("x86_64-linux-gnu-gcc-13")
	write("x86_64-linux-gnu-as")
	write("python3")
	for link, target := range map[string]string{"gcc-13": "x86_64-linux-gnu-gcc-13", "gcc": "gcc-13", "as": "x86_64-linux-gnu-as"} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Skip("no symlinks here:", err)
		}
	}
	a := &Accounts{BinDir: dir}
	got := a.CompilerBinaries()
	want := []string{filepath.Join(dir, "x86_64-linux-gnu-as"), filepath.Join(dir, "x86_64-linux-gnu-gcc-13")}
	for i := range want {
		want[i], _ = filepath.EvalSymlinks(want[i])
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}

	group := filepath.Join(dir, "group")
	if err := os.WriteFile(group, []byte("root:x:0:\nxcp-compilers:x:998:alice,bob\nadm:x:4:syslog\n"), 0o644); err != nil { //nolint:forbidigo // test fixture
		t.Fatal(err)
	}
	a.GroupFile = group
	if m, ok := a.groupMembers(CompilerGroup); !ok || !slices.Equal(m, []string{"alice", "bob"}) {
		t.Errorf("members: %v %v", m, ok)
	}
	if _, ok := a.groupMembers("nope"); ok {
		t.Error("a missing group exists")
	}
	// Already as asked: nothing to run (a nil runner would panic).
	if err := a.SetCompilerMember(t.Context(), "alice", true); err != nil {
		t.Error(err)
	}
	if err := a.SetCompilerMember(t.Context(), "carol", false); err != nil {
		t.Error(err)
	}
}
