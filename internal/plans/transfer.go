package plans

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Import and export of packages as JSON (ADM-PKG-04, ADR-0074): a document
// that carries packages and the feature lists they use by name, so it moves
// between servers (and back up into the same one) without any ids.

// BundleFormat and BundleVersion identify the document.
const (
	BundleFormat  = "xcp-packages"
	BundleVersion = 1
	maxBundle     = 200 // of each kind
)

// BundleList is a feature list in a document.
type BundleList struct {
	Name     string   `json:"name"`
	Features []string `json:"features"`
}

// BundlePackage is a package in a document; its feature list is named.
type BundlePackage struct {
	Name        string `json:"name"`
	FeatureList string `json:"feature_list"`
	Limits      Limits `json:"limits"`
}

// Bundle is the document.
type Bundle struct {
	Format       string          `json:"format"`
	Version      int             `json:"version"`
	FeatureLists []BundleList    `json:"feature_lists"`
	Packages     []BundlePackage `json:"packages"`
}

// ImportRow is what an import does, or would do, with one entry.
type ImportRow struct {
	Kind   string `json:"kind"` // feature_list or package
	Name   string `json:"name"`
	Action string `json:"action"` // create, update, unchanged or error
	Error  string `json:"error,omitempty"`
}

// ImportResult says what an import did. Nothing is made when Errors > 0.
type ImportResult struct {
	Applied bool        `json:"applied"`
	DryRun  bool        `json:"dry_run"`
	Errors  int         `json:"errors"`
	Rows    []ImportRow `json:"rows"`
}

// ImportOptions steer an import.
type ImportOptions struct {
	DryRun    bool // check and report, change nothing
	Overwrite bool // an entry whose name exists with other settings replaces them
}

// Export returns the caller's packages with the feature lists they use (an
// admin's document has every feature list too).
func (s *Service) Export(ctx context.Context, p *auth.Principal) (Bundle, error) {
	own, err := owner(p)
	if err != nil {
		return Bundle{}, err
	}
	lists, err := s.db.FeatureLists(ctx, "")
	if err != nil {
		return Bundle{}, err
	}
	pkgs, err := s.ListPackages(ctx, p)
	if err != nil {
		return Bundle{}, err
	}
	nameOf := map[string]string{}
	for _, l := range lists {
		nameOf[l.ID] = l.Name
	}
	b := Bundle{Format: BundleFormat, Version: BundleVersion, FeatureLists: []BundleList{}, Packages: []BundlePackage{}}
	used := map[string]bool{}
	for _, pk := range pkgs {
		n, ok := nameOf[pk.FeatureListID]
		if !ok {
			continue
		}
		used[n] = true
		b.Packages = append(b.Packages, BundlePackage{Name: pk.Name, FeatureList: n, Limits: pk.Limits})
	}
	for _, l := range lists {
		if own == "" || used[l.Name] {
			b.FeatureLists = append(b.FeatureLists, BundleList{Name: l.Name, Features: l.Features})
		}
	}
	return b, nil
}

func sameLimits(a, b Limits) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// Import checks a document against the same rules as the forms and, when
// every entry is fine and this is not a dry run, makes or updates all of
// them in one transaction. A feature list can be made only by an admin; a
// reseller's document may name the admin's lists. Names are matched exactly
// (after tidying spaces), never by id.
func (s *Service) Import(ctx context.Context, c auth.Client, p *auth.Principal, b Bundle, opt ImportOptions) (ImportResult, error) {
	own, err := owner(p)
	if err != nil {
		return ImportResult{}, err
	}
	admin := p.Login.Role == store.RoleAdmin
	res := ImportResult{DryRun: opt.DryRun, Rows: []ImportRow{}}
	if b.Format != BundleFormat || b.Version != BundleVersion {
		return res, &validate.Error{Field: "format", Code: validate.CodeFormat, Message: fmt.Sprintf("not an %s document of version %d", BundleFormat, BundleVersion)}
	}
	if len(b.FeatureLists) > maxBundle || len(b.Packages) > maxBundle {
		return res, &validate.Error{Field: "packages", Code: validate.CodeFormat, Message: fmt.Sprintf("at most %d feature lists and %d packages at once", maxBundle, maxBundle)}
	}
	if len(b.FeatureLists)+len(b.Packages) == 0 {
		return res, &validate.Error{Field: "packages", Code: validate.CodeRequired, Message: "the document has nothing in it"}
	}
	lists, err := s.db.FeatureLists(ctx, "")
	if err != nil {
		return res, err
	}
	existingList := map[string]*store.FeatureList{}
	for i := range lists {
		existingList[lists[i].Name] = &lists[i]
	}
	pkgs, err := s.db.Packages(ctx, own)
	if err != nil {
		return res, err
	}
	existingPkg := map[string]*store.Package{}
	for i := range pkgs {
		existingPkg[pkgs[i].Name] = &pkgs[i]
	}

	var writeLists []*store.FeatureList
	var writeListInsert []bool
	var writePkgs []*store.Package
	var writePkgInsert []bool
	listID := map[string]string{} // every name a package may use -> id
	for n, l := range existingList {
		listID[n] = l.ID
	}
	badList := map[string]bool{}
	fail := func(kind, name, msg string) {
		if kind == "feature_list" {
			badList[name] = true
		}
		res.Rows = append(res.Rows, ImportRow{Kind: kind, Name: name, Action: "error", Error: msg})
		res.Errors++
	}

	seen := map[string]bool{}
	for _, in := range b.FeatureLists {
		name, err := checkName(in.Name)
		if err != nil {
			fail("feature_list", in.Name, "use up to 64 letters, digits, spaces, dots, dashes or underscores")
			continue
		}
		if seen[name] {
			fail("feature_list", name, "listed twice")
			continue
		}
		seen[name] = true
		feats, err := checkFeatures(in.Features)
		if err != nil {
			fail("feature_list", name, err.Error())
			continue
		}
		cur := existingList[name]
		switch {
		case cur != nil && slices.Equal(cur.Features, feats):
			res.Rows = append(res.Rows, ImportRow{Kind: "feature_list", Name: name, Action: "unchanged"})
		case !admin:
			fail("feature_list", name, "only an admin can make or change feature lists")
		case cur != nil && !opt.Overwrite:
			fail("feature_list", name, "exists with other features; choose to overwrite")
		case cur != nil:
			writeLists = append(writeLists, &store.FeatureList{ID: cur.ID, OwnerID: "", Name: name, Features: feats})
			writeListInsert = append(writeListInsert, false)
			res.Rows = append(res.Rows, ImportRow{Kind: "feature_list", Name: name, Action: "update"})
		default:
			id := ids.New()
			listID[name] = id
			writeLists = append(writeLists, &store.FeatureList{ID: id, OwnerID: "", Name: name, Features: feats})
			writeListInsert = append(writeListInsert, true)
			res.Rows = append(res.Rows, ImportRow{Kind: "feature_list", Name: name, Action: "create"})
		}
	}

	seen = map[string]bool{}
	for _, in := range b.Packages {
		name, err := checkName(in.Name)
		if err != nil {
			fail("package", in.Name, "use up to 64 letters, digits, spaces, dots, dashes or underscores")
			continue
		}
		if seen[name] {
			fail("package", name, "listed twice")
			continue
		}
		seen[name] = true
		lim := in.Limits
		if err := lim.Normalize(); err != nil {
			fail("package", name, err.Error())
			continue
		}
		flName, err := checkName(in.FeatureList)
		fl, ok := listID[flName]
		if err != nil || !ok {
			if badList[flName] {
				fail("package", name, fmt.Sprintf("feature list %q has a mistake", flName))
			} else {
				fail("package", name, fmt.Sprintf("feature list %q is not in the document or on this server", in.FeatureList))
			}
			continue
		}
		cur := existingPkg[name]
		if cur != nil {
			old, err := toPackage(cur)
			if err == nil && old.FeatureListID == fl && sameLimits(old.Limits, lim) {
				res.Rows = append(res.Rows, ImportRow{Kind: "package", Name: name, Action: "unchanged"})
				continue
			}
			if !opt.Overwrite {
				fail("package", name, "exists with other settings; choose to overwrite")
				continue
			}
		}
		raw, err := json.Marshal(lim)
		if err != nil {
			return res, err
		}
		pk := &store.Package{OwnerID: own, Name: name, FeatureListID: fl, Limits: raw}
		if cur != nil {
			pk.ID = cur.ID
			writePkgInsert = append(writePkgInsert, false)
			res.Rows = append(res.Rows, ImportRow{Kind: "package", Name: name, Action: "update"})
		} else {
			pk.ID = ids.New()
			writePkgInsert = append(writePkgInsert, true)
			res.Rows = append(res.Rows, ImportRow{Kind: "package", Name: name, Action: "create"})
		}
		writePkgs = append(writePkgs, pk)
	}

	if res.Errors > 0 || opt.DryRun {
		return res, nil
	}
	var created, updated int
	for _, ins := range append(slices.Clone(writeListInsert), writePkgInsert...) {
		if ins {
			created++
		} else {
			updated++
		}
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		for i, f := range writeLists {
			if err := store.SaveFeatureList(ctx, tx, f, writeListInsert[i]); err != nil {
				return err
			}
		}
		for i, pk := range writePkgs {
			if err := store.SavePackage(ctx, tx, pk, writePkgInsert[i]); err != nil {
				return err
			}
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "package.import", "package", "", map[string]any{
			"feature_lists": len(writeLists), "packages": len(writePkgs), "created": created, "updated": updated, "overwrite": opt.Overwrite,
		}))
	})
	if err != nil {
		if apperrConflict(err) {
			return res, apperr.NewConflict("changed", "a name was taken while the import ran; nothing was made, try again")
		}
		return res, err
	}
	res.Applied = true
	return res, nil
}

func apperrConflict(err error) bool { return errors.Is(err, store.ErrConflict) }
