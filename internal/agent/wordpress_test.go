package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDetectWordPress(t *testing.T) {
	homes := t.TempDir()
	home := filepath.Join(homes, "alice")
	site := func(dir, version string) {
		p := filepath.Join(home, dir)
		if err := os.MkdirAll(filepath.Join(p, "wp-includes"), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(p, "wp-config.php"), []byte("<?php"), 0o600)                                              //nolint:forbidigo // fixture
		_ = os.WriteFile(filepath.Join(p, "wp-includes", "version.php"), []byte("<?php\n$wp_version = '"+version+"';\n"), 0o600) //nolint:forbidigo // fixture
	}
	site("public_html", "7.1.5")
	site("domains/shop.example/blog", "6.9")
	site("public_html/wp-content/backup", "1.0") // inside a site: not looked for
	site(".trash/old", "5.0")                    // dot folder
	site("a/b/c/d/e", "6.0")                     // too deep
	_ = os.MkdirAll(filepath.Join(home, "fake"), 0o755)
	_ = os.WriteFile(filepath.Join(home, "fake", "wp-config.php"), []byte("x"), 0o600) //nolint:forbidigo // fixture: no version.php
	a := &Accounts{HomesRoot: homes}
	got, err := a.DetectWordPress(context.Background(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Folder != "domains/shop.example/blog" || got[0].Version != "6.9" || got[1].Folder != "public_html" || got[1].Version != "7.1.5" {
		t.Fatalf("%+v", got)
	}
}

func TestWPArgv(t *testing.T) {
	calls, err := WPArgv(WPSearchReplace, []string{"http://old.example", "https://new.example"}, "")
	if err != nil || len(calls) != 1 || calls[0][1] != "http://old.example" || !strings.Contains(strings.Join(calls[0], " "), "--skip-columns=guid") {
		t.Fatalf("%v %v", calls, err)
	}
	calls, err = WPArgv(WPResetPassword, []string{"admin"}, "a new long password")
	if err != nil || strings.Contains(strings.Join(calls[0], " "), "a new long password") || !strings.Contains(strings.Join(calls[0], " "), "--prompt=user_pass") {
		t.Fatalf("%v %v", calls, err)
	}
	if calls, _ := WPArgv(WPPluginsUpdate, nil, ""); strings.Contains(strings.Join(calls[0], " "), "--skip-plugins") {
		t.Error("plugin updates must load the plugins")
	}
	if calls, _ := WPArgv(WPAutoCore, []string{"minor"}, ""); strings.Join(calls[0][:4], " ") != "config set WP_AUTO_UPDATE_CORE minor" {
		t.Errorf("%v", calls)
	}
	for name, c := range map[string]struct {
		action string
		params []string
		stdin  string
	}{
		"unknown":            {"eval", []string{"phpinfo();"}, ""},
		"option as url":      {WPSearchReplace, []string{"--require=/tmp/x.php", "https://a.example"}, ""},
		"no scheme":          {WPSearchReplace, []string{"old.example", "https://a.example"}, ""},
		"same":               {WPSearchReplace, []string{"https://a.example", "https://a.example"}, ""},
		"user option":        {WPResetPassword, []string{"--role=administrator"}, "a long password"},
		"short password":     {WPResetPassword, []string{"admin"}, "short"},
		"password newline":   {WPResetPassword, []string{"admin"}, "a long\npassword"},
		"stdin elsewhere":    {WPCoreUpdate, nil, "x"},
		"extra parameter":    {WPCoreUpdate, []string{"x"}, ""},
		"bad core auto":      {WPAutoCore, []string{"major"}, ""},
		"bad plugins toggle": {WPAutoPlugins, []string{"yes"}, ""},
	} {
		if _, err := WPArgv(c.action, c.params, c.stdin); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
