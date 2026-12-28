package appinstall

import "testing"

func TestVersionFrom(t *testing.T) {
	for out, want := range map[string]string{
		"$ php -r echo 1;\n24.0.4\n":                        "24.0.4",
		"$ php -r echo $m[1] ?? \"\", \"\\n\";\n\n":         "", // printed nothing: not the end of the command line
		"$ php -r x\nWordPress 7.1.5\n":                     "7.1.5",
		"$ php -r x\n6.2.2-rc1":                             "6.2.2-rc1",
		"$ php -r x\nPHP Warning: no such file in line 1\n": "",
		"$ php -r x\n2026-07-14d\n":                         "2026-07-14d",
		"":                                                  "",
	} {
		if got := versionFrom(out); got != want {
			t.Errorf("versionFrom(%q) = %q, want %q", out, got, want)
		}
	}
}
