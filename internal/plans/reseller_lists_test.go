package plans

import (
	"errors"
	"slices"
	"testing"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/store"
)

func TestResellerFeatureLists(t *testing.T) {
	s, _ := newService(t)
	for _, id := range []string{"R1", "R2"} {
		if err := store.CreateLogin(ctx, s.db.W, &store.Login{ID: id, Username: "r" + id, Role: store.RoleReseller, PasswordHash: "x", Status: "active"}); err != nil {
			t.Fatal(err)
		}
	}
	r1, r2 := reseller("R1"), reseller("R2")
	adminList, err := s.SaveFeatureList(ctx, client, admin, "", FeatureListInput{Name: "Standard", Features: []string{"domains", "email", "mysql"}})
	if err != nil {
		t.Fatal(err)
	}

	// A reseller sees the admin's lists, and makes their own from the features those offer.
	mine, err := s.SaveFeatureList(ctx, client, r1, "", FeatureListInput{Name: "Mail only", Features: []string{"email", "domains"}})
	if err != nil || !slices.Equal(mine.Features, []string{"domains", "email"}) {
		t.Fatalf("%+v %v", mine, err)
	}
	if got, _ := s.ListFeatureLists(ctx, r1); len(got) != 2 {
		t.Errorf("r1 sees %d lists", len(got))
	}
	if got, _ := s.ListFeatureLists(ctx, r2); len(got) != 1 || got[0].ID != adminList.ID {
		t.Errorf("r2 sees %+v", got)
	}
	if got, _ := s.ListFeatureLists(ctx, admin); len(got) != 1 {
		t.Errorf("the admin sees a reseller's list: %d", len(got))
	}
	// The same name as the admin's is fine: names are per owner.
	if _, err := s.SaveFeatureList(ctx, client, r1, "", FeatureListInput{Name: "Standard", Features: []string{"email"}}); err != nil {
		t.Errorf("the admin's name: %v", err)
	}

	// Not features the admin's lists do not offer.
	if _, err := s.SaveFeatureList(ctx, client, r1, "", FeatureListInput{Name: "Shell", Features: []string{"ssh"}}); err == nil {
		t.Error("a feature the server does not offer")
	} else {
		wantField(t, err, "features")
	}
	// Only their own lists can be changed or deleted; another's are not theirs.
	if _, err := s.SaveFeatureList(ctx, client, r1, adminList.ID, FeatureListInput{Name: "Standard", Features: []string{"email"}}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("changing the admin's list: %v", err)
	}
	if err := s.DeleteFeatureList(ctx, client, r1, adminList.ID); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("deleting the admin's list: %v", err)
	}
	if _, err := s.SaveFeatureList(ctx, client, r2, mine.ID, FeatureListInput{Name: "x", Features: []string{"email"}}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("changing another reseller's list: %v", err)
	}
	if err := s.DeleteFeatureList(ctx, client, r2, mine.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleting another reseller's list: %v", err)
	}
	if _, err := s.SaveFeatureList(ctx, client, admin, mine.ID, FeatureListInput{Name: "x", Features: []string{"email"}}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the admin changing a reseller's list: %v", err)
	}
	if _, err := s.GetFeatureList(ctx, r2, mine.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("reading another's list: %v", err)
	}
	if _, err := s.SaveFeatureList(ctx, client, user, "", FeatureListInput{Name: "x", Features: []string{"email"}}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer: %v", err)
	}

	// Edit, use in a package, and delete only when unused.
	mine, err = s.SaveFeatureList(ctx, client, r1, mine.ID, FeatureListInput{Name: "Mail only", Features: []string{"email"}})
	if err != nil || !slices.Equal(mine.Features, []string{"email"}) {
		t.Fatalf("%+v %v", mine, err)
	}
	pk, err := s.SavePackage(ctx, client, r1, "", PackageInput{Name: "Small", FeatureListID: mine.ID})
	if err != nil {
		t.Fatalf("a package with their own list: %v", err)
	}
	if _, err := s.SavePackage(ctx, client, r2, "", PackageInput{Name: "Other", FeatureListID: mine.ID}); err == nil {
		t.Error("another reseller's package used the list")
	}
	if _, feats, err := s.Entitlements(ctx, pk.ID); err != nil || !slices.Equal(feats, []string{"email"}) {
		t.Errorf("entitlements: %v %v", feats, err)
	}
	if err := s.DeleteFeatureList(ctx, client, r1, mine.ID); err == nil {
		t.Error("a list in use was deleted")
	}
	if err := s.DeletePackage(ctx, client, r1, pk.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteFeatureList(ctx, client, r1, mine.ID); err != nil {
		t.Errorf("delete: %v", err)
	}
}
