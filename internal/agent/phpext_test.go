package agent

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCheckPHPExtensions(t *testing.T) {
	for name, c := range map[string]struct {
		on, off []string
		ok      bool
	}{
		"none":          {nil, nil, true},
		"some":          {[]string{"imagick"}, []string{"calendar", "exif"}, true},
		"upper":         {[]string{"Imagick"}, nil, false},
		"a path":        {[]string{"../x"}, nil, false},
		"a dot":         {nil, []string{"a.b"}, false},
		"empty":         {[]string{""}, nil, false},
		"both ways":     {[]string{"gd"}, []string{"gd"}, false},
		"a digit first": {[]string{"7z"}, nil, false},
		"too long":      {[]string{strings.Repeat("a", 33)}, nil, false},
	} {
		if err := CheckPHPExtensions(c.on, c.off); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	many := make([]string, 61)
	for i := range many {
		many[i] = "e" + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	if CheckPHPExtensions(many, nil) == nil {
		t.Error("too many were accepted")
	}
	if err := CheckSite(Site{Username: "alice", UID: 10001, Vhosts: []Vhost{{Name: "a.example", DocRoot: "public_html"}}, PHPEnable: []string{"Bad"}}); err == nil {
		t.Error("a site with a bad extension name was accepted")
	}
}

// phpTree makes a PHP version's folders: conf.d (what is loaded) and mods-available.
func phpTree(t *testing.T) (*Web, string) {
	t.Helper()
	root := t.TempDir()
	for name, body := range map[string]string{
		"fpm/conf.d/10-opcache.ini":   "zend_extension=opcache.so\n",
		"fpm/conf.d/20-calendar.ini":  "extension=calendar.so\n",
		"fpm/conf.d/20-exif.ini":      "extension=exif.so\n",
		"fpm/conf.d/15-xml.ini":       "extension=xml.so\n",
		"mods-available/imagick.ini":  "; priority=25\nextension=imagick.so\n",
		"mods-available/redis.ini":    "extension=redis.so\n",
		"mods-available/calendar.ini": "extension=calendar.so\n",
	} {
		p := filepath.Join(root, "8.3", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w := &Web{PHPDir: root, FPMDir: filepath.Join(t.TempDir(), "fpm"), UnitDir: t.TempDir()}
	w.versions = func() []string { return []string{"8.3"} }
	return w, root
}

func TestPHPExtensionsOfAVersion(t *testing.T) {
	w, _ := phpTree(t)
	sets := w.PHPExtensions()
	if len(sets) != 1 || sets[0].Version != "8.3" {
		t.Fatalf("sets: %+v", sets)
	}
	if !slices.Equal(sets[0].Enabled, []string{"calendar", "exif", "opcache", "xml"}) {
		t.Errorf("loaded by default: %v", sets[0].Enabled)
	}
	if !slices.Equal(sets[0].Available, []string{"imagick", "redis"}) {
		t.Errorf("installed but not loaded: %v (calendar is loaded, so not listed)", sets[0].Available)
	}
}

func TestExtIniTurnsExtensionsOnAndOff(t *testing.T) {
	w, _ := phpTree(t)
	got, err := w.extIni("8.3", []string{"imagick", "redis", "calendar"}, []string{"exif", "nothere"})
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(got))
	for n := range got {
		names = append(names, n)
	}
	slices.Sort(names)
	want := []string{"10-opcache.ini", "15-xml.ini", "20-calendar.ini", "20-redis.ini", "25-imagick.ini"}
	if !slices.Equal(names, want) {
		t.Errorf("files %v, want %v (exif off, imagick with its priority, calendar already loaded)", names, want)
	}
	if string(got["25-imagick.ini"]) != "; priority=25\nextension=imagick.so\n" {
		t.Errorf("content %q", got["25-imagick.ini"])
	}
	if _, err := w.extIni("8.3", []string{"missing"}, nil); err == nil {
		t.Error("an extension that is not installed was accepted")
	}
}

func TestMasterFilesAreExactlyWhatIsWanted(t *testing.T) {
	dir := t.TempDir()
	changed, err := writeTree(dir, map[string][]byte{"a.ini": []byte("1"), "b.ini": []byte("2")}, "conf.d", 0o644)
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	if changed, _ := writeTree(dir, map[string][]byte{"a.ini": []byte("1"), "b.ini": []byte("2")}, "conf.d", 0o644); changed {
		t.Error("the same files were written again")
	}
	if changed, _ := writeTree(dir, map[string][]byte{"a.ini": []byte("1")}, "conf.d", 0o644); !changed {
		t.Error("a file that is no longer wanted stayed")
	}
	if _, err := os.Stat(filepath.Join(dir, "conf.d", "b.ini")); err == nil {
		t.Error("b.ini is still there")
	}
	// writeOne leaves the others alone.
	if _, err := writeOne(filepath.Join(dir, "conf.d"), "c.ini", []byte("3"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "conf.d", "a.ini")); err != nil {
		t.Error("writeOne removed another file")
	}
	u := string(masterUnit("alice", "8.3", "/etc/xcp/fpm/alice/8.3"))
	for _, want := range []string{"PHP_INI_SCAN_DIR=/etc/xcp/fpm/alice/8.3/conf.d", "--fpm-config /etc/xcp/fpm/alice/8.3/php-fpm.conf", "php-fpm8.3", "Type=notify"} {
		if !strings.Contains(u, want) {
			t.Errorf("unit lacks %q:\n%s", want, u)
		}
	}
}
