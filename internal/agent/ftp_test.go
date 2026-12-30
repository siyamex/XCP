package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/fsx"
	"github.com/siyamex/XCP/internal/pwhash"
)

func TestCheckFTPAccount(t *testing.T) {
	h := pwhash.Hash("pw")
	ok := FTPAccount{Username: "alice", Logins: []FTPLogin{
		{Login: "web@alice.example", PasswordHash: h, Dir: "public_html", QuotaMB: 10},
		{Login: "a.b-c_d@xn--bcher-kva.example", PasswordHash: h, Dir: "."},
	}}
	if err := CheckFTPAccount(ok); err != nil {
		t.Fatal(err)
	}
	for name, l := range map[string]FTPLogin{
		"no domain":      {Login: "web", PasswordHash: h, Dir: "."},
		"upper case":     {Login: "Web@alice.example", PasswordHash: h, Dir: "."},
		"wildcard":       {Login: "web@*.alice.example", PasswordHash: h, Dir: "."},
		"leading dot":    {Login: ".web@alice.example", PasswordHash: h, Dir: "."},
		"double dot":     {Login: "w..b@alice.example", PasswordHash: h, Dir: "."},
		"plain password": {Login: "web@alice.example", PasswordHash: "pw", Dir: "."},
		"leaves home":    {Login: "web@alice.example", PasswordHash: h, Dir: "../bob"},
		"absolute":       {Login: "web@alice.example", PasswordHash: h, Dir: "/etc"},
		"unclean":        {Login: "web@alice.example", PasswordHash: h, Dir: "a//b/"},
		"empty folder":   {Login: "web@alice.example", PasswordHash: h, Dir: ""},
		"negative quota": {Login: "web@alice.example", PasswordHash: h, Dir: ".", QuotaMB: -1},
	} {
		a := FTPAccount{Username: "alice", Logins: []FTPLogin{l}}
		if err := CheckFTPAccount(a); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	twice := FTPAccount{Username: "alice", Logins: []FTPLogin{ok.Logins[0], ok.Logins[0]}}
	if err := CheckFTPAccount(twice); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("a login twice: %v", err)
	}
}

func TestFTPConfig(t *testing.T) {
	if !strings.Contains(FTPConfig("c", "k", true), "NoAnonymous no\n") {
		t.Error("anonymous on")
	}
	c := FTPConfig("/etc/xcp/ssl/hostname.crt", "/etc/xcp/ssl/hostname.key", false)
	for _, want := range []string{
		"ExtAuth " + FTPAuthSocket + "\n", "ChrootEveryone yes\n", "NoAnonymous yes\n", "MinUID 10000\n",
		"PassivePortRange 30000 30999\n", "TLS 1\n", `CertFileAndKey "/etc/xcp/ssl/hostname.crt" "/etc/xcp/ssl/hostname.key"` + "\n",
	} {
		if !strings.Contains(c, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, bad := range []string{"PAMAuthentication", "UnixAuthentication", "PureDB"} {
		if strings.Contains(c, bad) {
			t.Errorf("%s: system logins must stay off", bad)
		}
	}
}

func TestFTPFoldersAreMadeInsideTheHome(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("ownership needs Linux")
	}
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc", filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	root, err := fsx.OpenRoot(home)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, dir := range []string{"public_html/shop/new", "."} {
		if err := folder(root, dir, os.Getuid(), os.Getgid()); err != nil {
			t.Fatal(err)
		}
	}
	if fi, err := os.Stat(filepath.Join(home, "public_html/shop/new")); err != nil || !fi.IsDir() {
		t.Fatalf("folder not made: %v", err)
	}
	for _, dir := range []string{"file", "file/sub", "link", "link/sub"} {
		if err := folder(root, dir, os.Getuid(), os.Getgid()); err == nil {
			t.Errorf("%s: made through a file or symlink", dir)
		}
	}
	if _, err := os.Stat("/etc/sub"); err == nil {
		t.Fatal("a folder was made outside the home")
	}
}

func TestFTPAnonymousLinks(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("needs Linux and root: the settings file belongs to root")
	}
	dir := t.TempDir()
	frag, vhost, homes := filepath.Join(dir, "frag"), filepath.Join(dir, "vhost"), filepath.Join(dir, "home")
	for _, d := range []string{frag, vhost, homes} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	svc := &fakeServices{}
	f := &FTP{FragmentDir: frag, VhostDir: vhost, HomesRoot: homes, ConfFile: filepath.Join(dir, "xcp.conf"), PanelCert: "c", PanelKey: "k", Services: svc}
	put := func(a FTPAccount) {
		b, _ := json.Marshal(a)
		if err := os.WriteFile(filepath.Join(frag, a.Username+".json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(FTPAccount{Username: "alice", AnonymousIPs: []string{"192.0.2.5", "2001:db8::5"}})
	put(FTPAccount{Username: "bob"})
	_ = os.Symlink("/elsewhere", filepath.Join(vhost, "192.0.2.9"))      // stale: removed
	_ = os.WriteFile(filepath.Join(vhost, "README"), []byte("x"), 0o644) // not XCP's: kept
	if changed, err := f.syncAnonymous(context.Background()); err != nil || !changed {
		t.Fatal(changed, err)
	}
	for ip, want := range map[string]string{"192.0.2.5": filepath.Join(homes, "alice", "public_ftp"), "2001:db8::5": filepath.Join(homes, "alice", "public_ftp")} {
		if got, err := os.Readlink(filepath.Join(vhost, ip)); err != nil || got != want {
			t.Errorf("%s -> %q %v", ip, got, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(vhost, "192.0.2.9")); err == nil {
		t.Error("stale link kept")
	}
	if _, err := os.Stat(filepath.Join(vhost, "README")); err != nil {
		t.Error("someone else's file removed")
	}
	conf, _ := os.ReadFile(f.ConfFile)
	if !strings.Contains(string(conf), "NoAnonymous no\n") || len(svc.did) != 1 {
		t.Errorf("anonymous on: %v %s", svc.did, conf)
	}
	if changed, _ := f.syncAnonymous(context.Background()); changed {
		t.Error("nothing to change")
	}
	put(FTPAccount{Username: "alice"})
	if _, err := f.syncAnonymous(context.Background()); err != nil {
		t.Fatal(err)
	}
	conf, _ = os.ReadFile(f.ConfFile)
	if FTPAnonymousOn(vhost) || !strings.Contains(string(conf), "NoAnonymous yes\n") {
		t.Errorf("anonymous off: %s", conf)
	}
	a := FTPAccount{Username: "alice", AnonymousIPs: []string{"192.0.2.5", "192.0.2.5"}}
	for _, bad := range [][]string{{"192.0.2.5", "192.0.2.5"}, {"192.0.2.05"}, {"fe80::1%eth0"}, {"example.com"}} {
		a.AnonymousIPs = bad
		if err := CheckFTPAccount(a); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%v: %v", bad, err)
		}
	}
}
