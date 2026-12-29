package billing

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// Files for all customers, for a package's, and for an add-on's (ADR-0234).
func TestDownloads(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx, c := context.Background(), auth.Client{}
	now := store.FormatTime(time.Now())
	if _, err := r.db.W.Exec(`INSERT INTO accounts (id, username, uid, package_id, primary_domain, email, php_version, status, status_detail, created_at, updated_at) VALUES
		('BIG', 'big', 30200, 'PBIG', 'big.example', '', '', 'active', '', ?, ?), ('FREE', 'free', 30201, 'PFREE', 'free.example', '', '', 'active', '', ?, ?)`, now, now, now, now); err != nil {
		t.Fatal(err)
	}
	add := func(in DownloadInput, body string) (Download, error) {
		return r.s.AddDownload(ctx, c, r.admin, in, strings.NewReader(body))
	}
	if _, err := add(DownloadInput{Title: "Empty", FileName: "e.txt"}, ""); err == nil {
		t.Error("an empty file was taken")
	}
	if _, err := add(DownloadInput{Title: "Big", FileName: "b.bin"}, strings.Repeat("x", MaxDownload+1)); err == nil {
		t.Error("a file over 25 MiB was taken")
	}
	if _, err := add(DownloadInput{Title: "Nope", FileName: "n.txt", PackageID: "PNONE"}, "x"); err == nil {
		t.Error("an unknown package was taken")
	}
	all, err := add(DownloadInput{Title: "Guide", Description: "How to start", FileName: `..\..\guide.pdf`}, "PDF")
	if err != nil || all.FileName != "guide.pdf" || all.Size != 3 {
		t.Fatalf("%+v %v", all, err)
	}
	big, err := add(DownloadInput{Title: "Big tools", FileName: "tools.zip", PackageID: "PBIG"}, "ZIP")
	if err != nil {
		t.Fatal(err)
	}
	ad, err := r.s.SaveAddon(ctx, c, r.admin, Addon{Name: "Licence", PriceMinor: 100, Currency: "usd", Cycle: "monthly", Fulfil: "manual", ForSale: true})
	if err != nil {
		t.Fatal(err)
	}
	lic, err := add(DownloadInput{Title: "Licensed app", FileName: "app.tar", AddonID: ad.ID}, "TAR")
	if err != nil {
		t.Fatal(err)
	}
	titles := func(acc string) string {
		t.Helper()
		l, err := r.s.MyDownloads(ctx, customer(acc))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, d := range l {
			out = append(out, d.Title)
		}
		return strings.Join(out, ",")
	}
	if got := titles("FREE"); got != "Guide" {
		t.Errorf("free: %s", got)
	}
	if got := titles("BIG"); got != "Big tools,Guide" {
		t.Errorf("big: %s", got)
	}
	if _, _, err := r.s.MyDownload(ctx, customer("FREE"), big.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another package's file: %v", err)
	}
	if _, err := r.db.W.Exec(`INSERT INTO account_addons (id, account_id, addon_id, name, limits, amount_minor, currency, cycle, paid_until, created_at) VALUES ('AA', 'FREE', ?, 'Licence', '{}', 100, 'usd', 'monthly', ?, ?)`, ad.ID, now, now); err != nil {
		t.Fatal(err)
	}
	name, data, err := r.s.MyDownload(ctx, customer("FREE"), lic.ID)
	if err != nil || name != "app.tar" || !bytes.Equal(data, []byte("TAR")) {
		t.Fatalf("the add-on's file: %q %q %v", name, data, err)
	}
	if _, err := r.s.MyDownloads(ctx, r.admin); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("staff through the customer's list: %v", err)
	}
	if err := r.s.DeleteDownload(ctx, c, customer("FREE"), all.ID); err == nil {
		t.Error("a customer removed a file")
	}
	if err := r.s.DeleteDownload(ctx, c, r.admin, all.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := r.s.Downloads(ctx, r.admin); len(l) != 2 {
		t.Errorf("after removing one: %+v", l)
	}
}
