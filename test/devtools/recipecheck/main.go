// Command recipecheck downloads the archive each built-in app recipe pins and compares its SHA-256, so a vendor that replaced or removed a file is found
// before a customer's install fails. It only reads and hashes (nothing is unpacked or run), and prints one line per recipe:
//
//	go run ./test/devtools/recipecheck [-only id,id] [-drop-in /etc/xcp/recipes.d]
//
// The exit status is 1 when any recipe's download fails or differs.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/appinstall"
)

func main() {
	only := flag.String("only", "", "comma-separated recipe ids (default: all)")
	dropIn := flag.String("drop-in", "", "also check the recipes in this folder")
	flag.Parse()
	rs, err := appinstall.LoadRecipes()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if *dropIn != "" {
		var bad []error
		rs, bad = appinstall.AddDropIns(rs, *dropIn)
		for _, e := range bad {
			fmt.Fprintln(os.Stderr, "skipped:", e)
		}
	}
	want := map[string]bool{}
	for _, id := range strings.Split(*only, ",") {
		if id != "" {
			want[id] = true
		}
	}
	failed := 0
	for _, r := range rs {
		if len(want) > 0 && !want[r.ID] {
			continue
		}
		got, size, err := hash(r.Archive.URL)
		switch {
		case err != nil:
			failed++
			fmt.Printf("FAIL %-12s %s: %v\n", r.ID, r.Version, err)
		case got != r.Archive.SHA256:
			failed++
			fmt.Printf("DIFF %-12s %s: the download is %s (%d bytes), the recipe pins %s\n", r.ID, r.Version, got, size, r.Archive.SHA256)
		default:
			fmt.Printf("ok   %-12s %s (%d MB)\n", r.ID, r.Version, size>>20)
		}
	}
	if failed > 0 {
		os.Exit(1)
	}
}

// hash streams the download through SHA-256 and never keeps it.
func hash(url string) (string, int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("User-Agent", "XCP app installer")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("%s", res.Status)
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(res.Body, 1<<30))
	return hex.EncodeToString(h.Sum(nil)), n, err
}
