package agent

import (
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/fsx"
)

func TestVisitorLines(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	line := func(host string, ago time.Duration, path string) string {
		return host + `:443 203.0.113.9 - - [` + now.Add(-ago).Format("02/Jan/2006:15:04:05 -0700") + `] "GET ` + path + ` HTTP/1.1" 200 12 "-" "UA"` + "\n"
	}
	write := func(name, body string, zip bool) {
		var b bytes.Buffer
		if zip {
			z := gzip.NewWriter(&b)
			_, _ = z.Write([]byte(body))
			_ = z.Close()
		} else {
			b.WriteString(body)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b.Bytes(), 0o600); err != nil { //nolint:forbidigo // test fixture
			t.Fatal(err)
		}
	}
	write("alice.access.log.3.gz", line("shop.example", 20*24*time.Hour, "/too-old")+line("shop.example", 5*24*time.Hour, "/three"), true)
	write("alice.access.log.2.gz", "not gzip at all", false)
	write("alice.access.log.1", line("shop.example", 2*24*time.Hour, "/one")+line("blog.example", 2*24*time.Hour, "/blog")+"garbage line\n", false)
	write("alice.access.log", line("shop.example", time.Hour, "/now")+line("shop.example.evil", time.Hour, "/other"), false)
	if err := os.Symlink(filepath.Join(dir, "alice.access.log"), filepath.Join(dir, "alice.access.log.4")); err != nil {
		t.Log("no symlinks here:", err)
	}
	root, err := fsx.OpenRoot(dir)
	if err != nil {
		t.Skipf("no fsx here: %v", err)
	}
	defer root.Close()

	var out bytes.Buffer
	if err := visitorLines(root, "alice.access.log", "shop.example", now.Add(-14*24*time.Hour), &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"/three", "/one", "/now"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in\n%s", want, got)
		}
	}
	for _, not := range []string{"/too-old", "/blog", "garbage", "/other"} {
		if strings.Contains(got, not) {
			t.Errorf("%s in\n%s", not, got)
		}
	}
	if strings.Index(got, "/three") > strings.Index(got, "/one") || strings.Index(got, "/one") > strings.Index(got, "/now") {
		t.Errorf("not oldest first:\n%s", got)
	}
	if strings.Count(got, "/now") != 1 {
		t.Errorf("a link was followed:\n%s", got)
	}
	out.Reset()
	if err := visitorLines(root, "alice.access.log", "", now.Add(-14*24*time.Hour), &out); err != nil || !strings.Contains(out.String(), "/blog") {
		t.Errorf("all domains: %v\n%s", err, out.String())
	}

	w := &Web{LogDir: dir}
	for name, c := range map[string]struct {
		domain string
		days   int
	}{"days": {"shop.example", 0}, "too many days": {"", 40}, "a bad domain": {"shop example", 7}, "a path": {"../x", 7}} {
		if _, err := w.VisitorReport(t.Context(), "alice", c.domain, c.days, now); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
