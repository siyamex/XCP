package agent

import (
	"strings"
	"testing"
)

func TestCheckContainerApp(t *testing.T) {
	ok := App{ID: "A1", Kind: AppKindContainer, Mode: "8080", Root: "apps/web", Entry: "docker.io/library/nginx:1.27", Port: 20001}
	if err := CheckApp(ok); err != nil {
		t.Fatal(err)
	}
	for _, img := range []string{"ghcr.io/owner/app@sha256:" + strings.Repeat("a", 64), "localhost/mine", "registry.example:5000/team/app:v2"} {
		a := ok
		a.Entry = img
		if err := CheckApp(a); err != nil {
			t.Errorf("%s: %v", img, err)
		}
	}
	for _, img := range []string{"nginx", "library/nginx:1", "docker.io/library/nginx:1; rm -rf /", "docker.io/Library/nginx", "docker.io/x/y:-bad", "docker.io/x/y z"} {
		a := ok
		a.Entry = img
		if err := CheckApp(a); err == nil {
			t.Errorf("%q was accepted", img)
		}
	}
	for _, mode := range []string{"", "0", "65536", "08080", "80a"} {
		a := ok
		a.Mode = mode
		if err := CheckApp(a); err == nil {
			t.Errorf("port %q was accepted", mode)
		}
	}
}

func TestRenderContainerUnit(t *testing.T) {
	a := App{ID: "A1", Kind: AppKindContainer, Mode: "8080", Root: "apps/web", Entry: "docker.io/library/nginx:1.27", Port: 20001, Env: map[string]string{"B": "2", "A": "1"}}
	u := RenderAppUnit("alice", "/home/alice", "/etc/xcp/apps", a)
	for _, want := range []string{
		"User=alice\n",
		"WorkingDirectory=/home/alice\n",
		"ExecStartPre=/bin/mkdir -p /home/alice/apps/web\n",
		"Environment=HOME=/home/alice XDG_RUNTIME_DIR=/run/xcp-podman/alice\n",
		"RuntimeDirectory=xcp-podman/alice\nRuntimeDirectoryMode=0700\nRuntimeDirectoryPreserve=yes\n",
		"ExecStart=/usr/bin/podman --cgroup-manager=cgroupfs --events-backend=file run --rm --replace --pull=never --cgroups=disabled --name xcp-a1 -p 127.0.0.1:20001:8080 --env PORT=8080 --env A --env B --volume /home/alice/apps/web:/data docker.io/library/nginx:1.27\n",
		"EnvironmentFile=-/etc/xcp/apps/alice-a1.env\n",
	} {
		if !strings.Contains(u, want) {
			t.Errorf("missing %q in\n%s", want, u)
		}
	}
	if strings.Contains(u, "NoNewPrivileges=yes") {
		t.Error("newuidmap cannot run with NoNewPrivileges")
	}
}

func TestSubIDRange(t *testing.T) {
	if r, err := subIDRange(10004); err != nil || r != "655722144-655787679" {
		t.Errorf("%s %v", r, err)
	}
	if _, err := subIDRange(70000); err == nil {
		t.Error("a range past 2^32 was given")
	}
}
