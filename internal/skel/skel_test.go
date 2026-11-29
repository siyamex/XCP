package skel

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"strings"
	"testing"
)

type file struct {
	name, body string
	mode       int64
	link       bool
}

func tgz(t *testing.T, files ...file) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		h := &tar.Header{Name: f.name, Mode: f.mode, Size: int64(len(f.body)), Typeflag: tar.TypeReg}
		switch {
		case f.link:
			h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, "/etc/shadow", 0
		case strings.HasSuffix(f.name, "/"):
			h.Typeflag, h.Size = tar.TypeDir, 0
		}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			_, _ = tw.Write([]byte(f.body))
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestNormalize(t *testing.T) {
	packed, es, err := Normalize(tgz(t,
		file{name: "public_html/index.html", body: "<h1>hi</h1>"},
		file{name: "bin/run.sh", body: "#!/bin/sh\n", mode: 0o755},
		file{name: "evil", link: true},
		file{name: "docs/"},
	))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		names = append(names, e.Path)
	}
	if strings.Join(names, " ") != "bin bin/run.sh docs public_html public_html/index.html" {
		t.Fatalf("entries: %v", names)
	}
	got, err := Read(packed)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range got {
		if e.Path == "bin/run.sh" && (!e.Exec || string(e.Data()) != "#!/bin/sh\n") {
			t.Errorf("run.sh: %+v", e)
		}
		if e.Path == "public_html/index.html" && (e.Exec || string(e.Data()) != "<h1>hi</h1>") {
			t.Errorf("index.html: %+v", e)
		}
	}
	// The same input packs to the same bytes.
	again, _, _ := Normalize(tgz(t, file{name: "docs/"}, file{name: "public_html/index.html", body: "<h1>hi</h1>"}, file{name: "bin/run.sh", body: "#!/bin/sh\n", mode: 0o755}))
	if !bytes.Equal(packed, again) {
		t.Error("not canonical")
	}
}

func TestNormalizeZip(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create(`public_html\robots.txt`)
	_, _ = w.Write([]byte("User-agent: *\n"))
	zw.Close()
	_, es, err := Normalize(buf.Bytes())
	if err != nil || len(es) != 2 || es[1].Path != "public_html/robots.txt" || es[1].Size != 14 {
		t.Fatalf("%+v %v", es, err)
	}
}

func TestNormalizeRefuses(t *testing.T) {
	big := strings.Repeat("x", MaxBytes/2+1)
	for name, data := range map[string][]byte{
		"traversal":  tgz(t, file{name: "../outside", body: "x"}),
		"reserved":   tgz(t, file{name: "tmp/x", body: "x"}),
		"panel dir":  tgz(t, file{name: ".xcp/x", body: "x"}),
		"twice":      tgz(t, file{name: "a", body: "x"}, file{name: "a", body: "y"}),
		"file+dir":   tgz(t, file{name: "a", body: "x"}, file{name: "a/b", body: "y"}),
		"empty":      tgz(t),
		"only links": tgz(t, file{name: "l", link: true}),
		"too big":    tgz(t, file{name: "a", body: big}, file{name: "b", body: big}),
		"garbage":    []byte("this is not an archive at all"),
	} {
		if _, _, err := Normalize(data); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	var many []file
	for i := range MaxEntries + 1 {
		many = append(many, file{name: "f" + strings.Repeat("x", i%5) + string(rune('a'+i%26)) + string(rune('a'+i/26%26)), body: "x"})
	}
	if _, _, err := Normalize(tgz(t, many...)); !errors.Is(err, ErrInvalid) {
		t.Errorf("too many: %v", err)
	}
}
