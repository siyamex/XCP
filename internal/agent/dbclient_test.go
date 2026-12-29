package agent

import (
	"slices"
	"strings"
	"testing"
)

func TestDumpClientsNeverRunAsRoot(t *testing.T) {
	args := asAccount("alice", 10001, 10001, append([]string{MariaDBClientPath}, mariadbDumpFlags...)...)
	i := slices.Index(args, SetprivPath)
	if i < 0 || slices.Index(args, MariaDBClientPath) < i {
		t.Fatalf("%v", args)
	}
	for _, want := range []string{"--scope", "--slice=xcp-u-alice.slice", "--reuid=10001", "--regid=10001", "--init-groups", "--no-new-privs", "--sandbox", "--skip-local-infile"} {
		if !slices.Contains(args, want) {
			t.Errorf("lacks %s: %v", want, args)
		}
	}
	env := clientEnv("MYSQL_PWD=secret")
	for _, want := range []string{"MYSQL_PWD=secret", "EDITOR=/bin/false", "VISUAL=/bin/false", "HOME=/nonexistent"} {
		if !slices.Contains(env, want) {
			t.Errorf("the environment lacks %s", want)
		}
	}
	if strings.Contains(strings.Join(args, " "), "secret") {
		t.Error("the password is on the command line")
	}
	// The shared environment must not have grown.
	if slices.Contains(clientEnv("X=1"), "MYSQL_PWD=secret") {
		t.Error("a password stayed in the environment")
	}
	// Nothing that is not an account of ours gets a client.
	for _, name := range []string{"root", "", "../x", "nobody"} {
		if _, _, err := accountIDs(name); err == nil {
			t.Errorf("%q was accepted", name)
		}
	}
}
