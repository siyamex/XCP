package plans

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

func reseller(id string) *auth.Principal {
	return &auth.Principal{Login: &store.Login{ID: id, Role: store.RoleReseller}, Session: &store.Session{}}
}

func rowFor(r ImportResult, kind, name string) ImportRow {
	for _, x := range r.Rows {
		if x.Kind == kind && x.Name == name {
			return x
		}
	}
	return ImportRow{}
}

func goodBundle() Bundle {
	return Bundle{
		Format: BundleFormat, Version: BundleVersion,
		FeatureLists: []BundleList{{Name: "Web only", Features: []string{"domains", "mysql"}}},
		Packages: []BundlePackage{
			{Name: "Small", FeatureList: "Web only", Limits: Limits{DiskMB: i64(1000), Shell: ShellNone}},
			{Name: "Big", FeatureList: "Web only", Limits: Limits{DiskMB: i64(50000), Shell: ShellNone}},
		},
	}
}

func TestExportThenImportElsewhere(t *testing.T) {
	a, _ := newService(t)
	if res, err := a.Import(ctx, client, admin, goodBundle(), ImportOptions{}); err != nil || !res.Applied || res.Errors != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	doc, err := a.Export(ctx, admin)
	if err != nil || doc.Format != BundleFormat || len(doc.Packages) != 2 || len(doc.FeatureLists) != 1 {
		t.Fatalf("%+v %v", doc, err)
	}
	// Through JSON, as a file, into a server that has none of it.
	raw, _ := json.Marshal(doc)
	var back Bundle
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	b, _ := newService(t)
	res, err := b.Import(ctx, client, admin, back, ImportOptions{})
	if err != nil || !res.Applied || res.Errors != 0 || rowFor(res, "package", "Big").Action != "create" {
		t.Fatalf("%+v %v", res, err)
	}
	pkgs, _ := b.ListPackages(ctx, admin)
	lists, _ := b.ListFeatureLists(ctx, admin)
	if len(pkgs) != 2 || len(lists) != 1 || pkgs[0].FeatureListID != lists[0].ID {
		t.Fatalf("%+v %+v", pkgs, lists)
	}
	var big Package
	for _, p := range pkgs {
		if p.Name == "Big" {
			big = p
		}
	}
	if big.Limits.DiskMB == nil || *big.Limits.DiskMB != 50000 {
		t.Errorf("limits: %+v", big.Limits)
	}
	// The same file again changes nothing.
	res, err = b.Import(ctx, client, admin, back, ImportOptions{})
	if err != nil || !res.Applied || rowFor(res, "package", "Big").Action != "unchanged" || rowFor(res, "feature_list", "Web only").Action != "unchanged" {
		t.Errorf("repeat: %+v %v", res, err)
	}
}

func TestImportIsAllOrNothing(t *testing.T) {
	s, _ := newService(t)
	doc := goodBundle()
	doc.Packages = append(doc.Packages,
		BundlePackage{Name: "Bad limits", FeatureList: "Web only", Limits: Limits{DiskMB: i64(-5)}},
		BundlePackage{Name: "No list", FeatureList: "Nowhere"},
		BundlePackage{Name: "Small", FeatureList: "Web only"},
		BundlePackage{Name: "bad/name", FeatureList: "Web only"})
	doc.FeatureLists = append(doc.FeatureLists, BundleList{Name: "Odd", Features: []string{"teleport"}})
	res, err := s.Import(ctx, client, admin, doc, ImportOptions{})
	if err != nil || res.Applied || res.Errors != 5 {
		t.Fatalf("%+v %v", res, err)
	}
	for _, n := range []string{"Bad limits", "No list", "bad/name"} {
		if r := rowFor(res, "package", n); r.Action != "error" {
			t.Errorf("%s: %+v", n, r)
		}
	}
	if r := rowFor(res, "feature_list", "Odd"); r.Action != "error" || !strings.Contains(r.Error, "teleport") {
		t.Errorf("%+v", r)
	}
	if pk, _ := s.ListPackages(ctx, admin); len(pk) != 0 {
		t.Errorf("a document with mistakes made %d packages", len(pk))
	}
	if lists, _ := s.ListFeatureLists(ctx, admin); len(lists) != 0 {
		t.Errorf("and %d feature lists", len(lists))
	}
}

func TestImportDryRunAndOverwrite(t *testing.T) {
	s, rec := newService(t)
	_ = rec
	res, err := s.Import(ctx, client, admin, goodBundle(), ImportOptions{DryRun: true})
	if err != nil || res.Applied || !res.DryRun || res.Errors != 0 || rowFor(res, "package", "Small").Action != "create" {
		t.Fatalf("%+v %v", res, err)
	}
	if pk, _ := s.ListPackages(ctx, admin); len(pk) != 0 {
		t.Fatal("a dry run made packages")
	}
	if _, err := s.Import(ctx, client, admin, goodBundle(), ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	// Other settings under the same names: refused unless overwriting.
	changed := goodBundle()
	changed.Packages[0].Limits.DiskMB = i64(2000)
	changed.FeatureLists[0].Features = []string{"domains"}
	res, _ = s.Import(ctx, client, admin, changed, ImportOptions{})
	if res.Applied || res.Errors != 2 || !strings.Contains(rowFor(res, "package", "Small").Error, "overwrite") {
		t.Fatalf("%+v", res)
	}
	res, err = s.Import(ctx, client, admin, changed, ImportOptions{Overwrite: true})
	if err != nil || !res.Applied || rowFor(res, "package", "Small").Action != "update" || rowFor(res, "package", "Big").Action != "unchanged" {
		t.Fatalf("%+v %v", res, err)
	}
	pk, _ := s.ListPackages(ctx, admin)
	for _, p := range pk {
		if p.Name == "Small" && *p.Limits.DiskMB != 2000 {
			t.Errorf("not updated: %+v", p.Limits)
		}
	}
	lists, _ := s.ListFeatureLists(ctx, admin)
	if len(lists) != 1 || len(lists[0].Features) != 1 {
		t.Errorf("%+v", lists)
	}
}

func TestImportDocumentChecks(t *testing.T) {
	s, _ := newService(t)
	for name, mod := range map[string]func(*Bundle){
		"wrong format":  func(b *Bundle) { b.Format = "other" },
		"wrong version": func(b *Bundle) { b.Version = 2 },
		"empty":         func(b *Bundle) { b.Packages, b.FeatureLists = nil, nil },
		"too many":      func(b *Bundle) { b.Packages = make([]BundlePackage, maxBundle+1) },
	} {
		b := goodBundle()
		mod(&b)
		if _, err := s.Import(ctx, client, admin, b, ImportOptions{}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	dup := goodBundle()
	dup.Packages = append(dup.Packages, dup.Packages[0])
	if res, _ := s.Import(ctx, client, admin, dup, ImportOptions{}); res.Errors != 1 || res.Applied {
		t.Errorf("a name twice: %+v", res)
	}
}

func TestImportAccess(t *testing.T) {
	s, _ := newService(t)
	if _, err := s.Import(ctx, client, admin, goodBundle(), ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Import(ctx, client, user, goodBundle(), ImportOptions{}); err == nil {
		t.Error("a customer imported")
	}
	if _, err := s.Export(ctx, user); err == nil {
		t.Error("a customer exported")
	}
	// A reseller may bring packages that use the admin's lists, not make lists.
	rs := reseller("R1")
	if err := store.CreateLogin(ctx, s.db.W, &store.Login{ID: "R1", Username: "r1", Role: store.RoleReseller, PasswordHash: "x", Status: "active"}); err != nil {
		t.Fatal(err)
	}
	doc := Bundle{Format: BundleFormat, Version: BundleVersion, Packages: []BundlePackage{{Name: "Mine", FeatureList: "Web only", Limits: Limits{Shell: ShellNone}}}}
	res, err := s.Import(ctx, client, rs, doc, ImportOptions{})
	if err != nil || !res.Applied {
		t.Fatalf("%+v %v", res, err)
	}
	out, _ := s.Export(ctx, rs)
	if len(out.Packages) != 1 || out.Packages[0].Name != "Mine" || len(out.FeatureLists) != 1 {
		t.Errorf("a reseller's export: %+v", out)
	}
	if pk, _ := s.ListPackages(ctx, admin); len(pk) != 2 {
		t.Errorf("the admin's packages changed: %d", len(pk))
	}
	newList := Bundle{Format: BundleFormat, Version: BundleVersion, FeatureLists: []BundleList{{Name: "Mine", Features: []string{"email"}}}}
	if res, _ := s.Import(ctx, client, rs, newList, ImportOptions{}); res.Applied || res.Errors != 1 {
		t.Errorf("a reseller made a feature list: %+v", res)
	}
}
