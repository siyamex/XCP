package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckGit(t *testing.T) {
	ok := GitRequest{Username: "alice", Name: "site", Action: GitClone, Remote: "https://github.com/example/site.git", Branch: "main", ID: "01ABC"}
	if err := CheckGit(ok); err != nil {
		t.Fatal(err)
	}
	for _, remote := range []string{"", "git@github.com:example/site.git", "ssh://git@gitlab.com:2222/x/y.git", "~/src/site.git"} {
		r := ok
		r.Remote = remote
		if err := CheckGit(r); err != nil {
			t.Errorf("%q: %v", remote, err)
		}
	}
	for name, change := range map[string]func(*GitRequest){
		"name":        func(r *GitRequest) { r.Name = "../etc" },
		"branch":      func(r *GitRequest) { r.Branch = "main; rm -rf ~" },
		"branch dots": func(r *GitRequest) { r.Branch = "a..b" },
		"action":      func(r *GitRequest) { r.Action = "push" },
		"file url":    func(r *GitRequest) { r.Remote = "file:///etc" },
		"ext":         func(r *GitRequest) { r.Remote = "ext::sh -c id" },
		"local up":    func(r *GitRequest) { r.Remote = "~/../bob/x" },
		"local quote": func(r *GitRequest) { r.Remote = "~/x'y" },
		"id":          func(r *GitRequest) { r.ID = "a/b" },
	} {
		r := ok
		change(&r)
		if err := CheckGit(r); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestGitScript(t *testing.T) {
	r := GitRequest{Username: "alice", Name: "site", Action: GitClone, Remote: "~/src/site.git", Branch: "main", ID: "R1"}
	s := gitScript(r, "/home/alice", "/home/alice/repositories/site", nil, true)
	for _, want := range []string{
		"set -e\n", "export GIT_SSH_COMMAND='ssh -i /home/alice/.ssh/xcp_deploy_R1 -o IdentitiesOnly=yes",
		"git clone -q --branch 'main' -- '/home/alice/src/site.git' '/home/alice/repositories/site'\n",
		"--format='XCP-COMMIT %h %s'",
	} {
		if !strings.Contains(filepath.ToSlash(s), want) {
			t.Errorf("clone: missing %q in\n%s", want, s)
		}
	}
	r.Remote, r.Action = "", GitClone
	if s := gitScript(r, "/home/alice", "/home/alice/repositories/site", nil, false); !strings.Contains(s, "git init -q -b 'main'") || !strings.Contains(s, "updateInstead") || strings.Contains(s, "GIT_SSH") {
		t.Errorf("init:\n%s", s)
	}
	r.Action, r.Remote = GitDeploy, "https://example.com/x.git"
	if s := gitScript(r, "/home/alice", "/home/alice/repositories/site", nil, false); !strings.Contains(s, "git fetch -q origin 'main'\ngit reset -q --hard FETCH_HEAD\n") {
		t.Errorf("deploy:\n%s", s)
	}
	r.Remote = ""
	s = gitScript(r, "/home/alice", "/home/alice/repositories/site", []string{"composer install", "echo it's done"}, false)
	if !strings.Contains(s, "echo '$ composer install'\ncomposer install\n") || !strings.Contains(s, `echo '$ echo it'\''s done'`) || strings.Contains(s, "fetch") {
		t.Errorf("tasks:\n%s", s)
	}
}

func TestDeployConfig(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "repositories", "site")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	a := &Accounts{}
	if tasks, err := a.readDeployConfig(home, "repositories/site"); err != nil || tasks != nil {
		t.Errorf("none: %v %v", tasks, err)
	}
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(dir, ".xcp.yml"), []byte(s), 0o644); err != nil { //nolint:forbidigo // test fixture
			t.Fatal(err)
		}
	}
	write("deploy:\n  - composer install --no-dev\n  - rsync -a --delete public/ ~/public_html/\n")
	tasks, err := a.readDeployConfig(home, "repositories/site")
	if err != nil || len(tasks) != 2 || tasks[1] != "rsync -a --delete public/ ~/public_html/" {
		t.Errorf("tasks: %v %v", tasks, err)
	}
	write("deploy: [\n")
	if _, err := a.readDeployConfig(home, "repositories/site"); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("bad YAML: %v", err)
	}
	write("deploy:\n  - \"a\\nb\"\n")
	if _, err := a.readDeployConfig(home, "repositories/site"); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("a command of two lines: %v", err)
	}
}
