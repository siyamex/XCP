package serverinfo

import (
	"strings"
	"testing"
)

func TestExpositionEscapes(t *testing.T) {
	var e exposition
	e.add("m", "gauge", "A \\ help\nwith a new line.", 1, "mount", "/mnt/a\"b\\c\nd")
	e.add("m", "gauge", "ignored", 2, "mount", "/")
	e.add("n_total", "counter", "Other.", 3)
	want := "# HELP m A \\\\ help\\nwith a new line.\n# TYPE m gauge\n" +
		"m{mount=\"/mnt/a\\\"b\\\\c\\nd\"} 1\nm{mount=\"/\"} 2\n" +
		"# HELP n_total Other.\n# TYPE n_total counter\nn_total 3\n"
	if got := e.String(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if strings.Count(e.String(), "# TYPE m ") != 1 {
		t.Error("a family has more than one TYPE line")
	}
}
