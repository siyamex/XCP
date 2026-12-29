package agent

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCheckRecipe(t *testing.T) {
	good := RecipeArchive{URL: "https://wordpress.org/wordpress-7.1.5.tar.gz", SHA256: strings.Repeat("a", 64), Strip: 1}
	if err := CheckRecipeArchive(good); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"https://x.example/a.zip", "https://x.example/a.tar.bz2", "https://x.example/a.tgz"} {
		if err := CheckRecipeArchive(RecipeArchive{URL: u, SHA256: good.SHA256}); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}
	for name, a := range map[string]RecipeArchive{
		"http":      {URL: "http://wordpress.org/w.tar.gz", SHA256: good.SHA256},
		"rar":       {URL: "https://wordpress.org/w.rar", SHA256: good.SHA256},
		"short sum": {URL: good.URL, SHA256: "abc"},
		"userinfo":  {URL: "https://u:p@example.com/w.tar.gz", SHA256: good.SHA256},
		"strip":     {URL: good.URL, SHA256: good.SHA256, Strip: 9},
	} {
		if CheckRecipeArchive(a) == nil {
			t.Errorf("%s accepted", name)
		}
	}
	ok := []RecipeStep{{Argv: []string{"wp", "core", "install", "--title=My site"}, Stdin: "secret"}}
	if err := CheckRecipeSteps(ok); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string][]RecipeStep{
		"shell":   {{Argv: []string{"sh", "-c", "id"}}},
		"path":    {{Argv: []string{"/usr/bin/wp"}}},
		"newline": {{Argv: []string{"wp", "a\nb"}}},
		"empty":   {{}},
	} {
		if CheckRecipeSteps(s) == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if checkRecipeFolder("") == nil || checkRecipeFolder("../x") == nil || checkRecipeFolder("public_html/blog") != nil {
		t.Error("folder checks")
	}
}

func TestFetchArchive(t *testing.T) {
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write([]byte("pretend this is a tarball"))
	_ = zw.Close()
	body := gz.Bytes()
	sum := sha256.Sum256(body)
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Encoding", "gzip") // as builds.matomo.org does; the file must stay packed
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	a := &Accounts{RecipeCacheDir: t.TempDir(), HTTPClient: srv.Client()}
	ctx := context.Background()
	ar := RecipeArchive{URL: srv.URL + "/app.tar.gz", SHA256: hex.EncodeToString(sum[:])}
	p, err := a.fetchArchive(ctx, ar)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); string(got) != string(body) {
		t.Fatalf("cached %q", got)
	}
	if _, err := a.fetchArchive(ctx, ar); err != nil || hits.Load() != 1 {
		t.Fatalf("the cache was not used: %v, %d downloads", err, hits.Load())
	}
	bad := ar
	bad.SHA256 = strings.Repeat("0", 64)
	if _, err := a.fetchArchive(ctx, bad); err == nil || !strings.Contains(err.Error(), "the recipe pins") {
		t.Fatalf("a wrong archive was accepted: %v", err)
	}
	if left, _ := os.ReadDir(a.RecipeCacheDir); len(left) != 1 {
		t.Fatalf("the cache keeps a bad download: %v", left)
	}
}

func TestRecipeFileSteps(t *testing.T) {
	ok := RecipeStep{WritePath: "config/db.php", WriteContent: "<?php", WriteMode: 0o600}
	if err := CheckRecipeSteps([]RecipeStep{ok}); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]RecipeStep{
		"out of the folder": {WritePath: "../x.php", WriteContent: "x", WriteMode: 0o600},
		"absolute":          {WritePath: "/etc/passwd", WriteContent: "x", WriteMode: 0o600},
		"world writable":    {WritePath: "a.php", WriteContent: "x", WriteMode: 0o666},
		"with a command":    {WritePath: "a.php", Argv: []string{"php"}, WriteMode: 0o600},
		"with stdin":        {WritePath: "a.php", Stdin: "x", WriteMode: 0o600},
		"too big":           {WritePath: "a.php", WriteContent: strings.Repeat("x", RecipeMaxFile+1), WriteMode: 0o600},
		"a NUL":             {WritePath: "a.php", WriteContent: "a\x00b", WriteMode: 0o600},
	} {
		if CheckRecipeSteps([]RecipeStep{s}) == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
