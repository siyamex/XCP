package languages_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/languages"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
)

var ctx = context.Background()

func setup(t *testing.T) (*languages.Service, *auth.Principal, *auth.Principal) {
	t.Helper()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	pr := func(role string) *auth.Principal {
		return &auth.Principal{Login: &store.Login{ID: "lg_" + role, Role: role}, Session: &store.Session{}}
	}
	return languages.NewService(db, audit.NewRecorder(db)), pr(store.RoleAdmin), pr(store.RoleUser)
}

func TestLanguageLifecycle(t *testing.T) {
	svc, adm, user := setup(t)
	c := auth.Client{IP: "192.0.2.1"}

	// Nothing is public before one is added and switched on.
	if got, err := svc.Enabled(ctx); err != nil || len(got) != 0 {
		t.Fatalf("enabled = %v, %v", got, err)
	}
	in := languages.Language{Code: "de", Name: "Deutsch", Strings: map[string]string{"common.save": "Speichern", "a.b-c_d": "x\ny"}}
	if _, err := svc.Put(ctx, c, adm, in); err != nil {
		t.Fatal(err)
	}
	// Off by default: the strings are not public.
	if _, err := svc.Strings(ctx, "de"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("switched-off language served: %v", err)
	}
	in.Enabled = true
	if _, err := svc.Put(ctx, c, adm, in); err != nil {
		t.Fatal(err)
	}
	pub, _ := svc.Enabled(ctx)
	if len(pub) != 1 || pub[0].Code != "de" || pub[0].Name != "Deutsch" {
		t.Fatalf("public = %v", pub)
	}
	m, err := svc.Strings(ctx, "de")
	if err != nil || m["common.save"] != "Speichern" || m["a.b-c_d"] != "x\ny" {
		t.Fatalf("strings = %v, %v", m, err)
	}
	items, _ := svc.List(ctx, adm)
	if len(items) != 1 || items[0].Keys != 2 || !items[0].Enabled {
		t.Fatalf("list = %+v", items)
	}
	// Export and import: what Get gives, Put takes back.
	got, err := svc.Get(ctx, adm, "de")
	if err != nil || got.Strings["common.save"] != "Speichern" {
		t.Fatalf("get = %+v, %v", got, err)
	}
	got.Code = "pt-BR"
	if _, err := svc.Put(ctx, c, adm, got); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, c, adm, "de"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, c, adm, "de"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second delete = %v", err)
	}
	if _, err := svc.Get(ctx, adm, "de"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("get removed = %v", err)
	}

	// Only admins manage them.
	for name, f := range map[string]func() error{
		"list":   func() error { _, e := svc.List(ctx, user); return e },
		"get":    func() error { _, e := svc.Get(ctx, user, "pt-BR"); return e },
		"put":    func() error { _, e := svc.Put(ctx, c, user, in); return e },
		"delete": func() error { return svc.Delete(ctx, c, user, "pt-BR") },
	} {
		if err := f(); !errors.Is(err, apperr.ErrForbidden) {
			t.Errorf("%s by a customer = %v", name, err)
		}
	}
}

func TestLanguageValidation(t *testing.T) {
	svc, adm, _ := setup(t)
	c := auth.Client{}
	ok := map[string]string{"k": "v"}
	big := map[string]string{"k": strings.Repeat("x", languages.MaxTextLen+1)}
	many := map[string]string{}
	for i := 0; i <= languages.MaxKeys; i++ {
		many[strings.Repeat("k", 1)+string(rune('a'+i%26))+strings.Repeat("0", i%7)+itoa(i)] = "v"
	}
	for name, in := range map[string]languages.Language{
		"english":      {Code: "en", Name: "English", Strings: ok},
		"english case": {Code: "EN", Name: "English", Strings: ok},
		"bad code":     {Code: "de_DE", Name: "x", Strings: ok},
		"path code":    {Code: "../x", Name: "x", Strings: ok},
		"no name":      {Code: "de", Name: " ", Strings: ok},
		"long name":    {Code: "de", Name: strings.Repeat("n", 61), Strings: ok},
		"name lines":   {Code: "de", Name: "a\nb", Strings: ok},
		"bad key":      {Code: "de", Name: "x", Strings: map[string]string{"a b": "v"}},
		"empty key":    {Code: "de", Name: "x", Strings: map[string]string{"": "v"}},
		"proto key":    {Code: "de", Name: "x", Strings: map[string]string{".x": "v"}},
		"long text":    {Code: "de", Name: "x", Strings: big},
		"control":      {Code: "de", Name: "x", Strings: map[string]string{"k": "a\x00b"}},
		"too many":     {Code: "de", Name: "x", Strings: many},
	} {
		if _, err := svc.Put(ctx, c, adm, in); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// A region code and a three-letter code are fine.
	for _, code := range []string{"pt-BR", "zh-Hans", "fil"} {
		if _, err := svc.Put(ctx, c, adm, languages.Language{Code: code, Name: code}); err != nil {
			t.Errorf("%s: %v", code, err)
		}
	}
}

func TestLanguageLimit(t *testing.T) {
	svc, adm, _ := setup(t)
	for i := range languages.MaxLanguages {
		code := "x" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		if _, err := svc.Put(ctx, auth.Client{}, adm, languages.Language{Code: code, Name: code}); err != nil {
			t.Fatal(code, err)
		}
	}
	if _, err := svc.Put(ctx, auth.Client{}, adm, languages.Language{Code: "yy", Name: "y"}); err == nil {
		t.Fatal("one more than the limit was accepted")
	}
	// Changing one that exists is still fine.
	if _, err := svc.Put(ctx, auth.Client{}, adm, languages.Language{Code: "xaa", Name: "renamed"}); err != nil {
		t.Fatal(err)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for ; i > 0; i /= 10 {
		b = append([]byte{byte('0' + i%10)}, b...)
	}
	return string(b)
}
