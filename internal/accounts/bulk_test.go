package accounts

import (
	"errors"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

func byID(rs []BulkResult) map[string]BulkResult {
	m := map[string]BulkResult{}
	for _, r := range rs {
		m[r.AccountID] = r
	}
	return m
}

func TestBulkActions(t *testing.T) {
	e := newEnv(t)
	r1 := e.reseller(t, "reseller1", store.ResellerLimits{})
	r2 := e.reseller(t, "reseller2", store.ResellerLimits{})
	small := e.resellerPackage(t, r1, "Small", i64(100))
	big := e.resellerPackage(t, r1, "Big", i64(500))
	mk := func(user string) Account {
		a, err := e.svc.Create(ctx, client, r1, CreateInput{Username: user, Domain: user + ".example", PackageID: small, Password: pw})
		if err != nil {
			t.Fatal(err)
		}
		e.waitStatus(t, a.ID, store.AccountActive)
		return a
	}
	a, b, c := mk("bulka"), mk("bulkb"), mk("bulkc")
	other, err := e.svc.Create(ctx, client, r2, CreateInput{Username: "other", Domain: "other.example", PackageID: e.resellerPackage(t, r2, "Theirs", i64(100)), Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	e.waitStatus(t, other.ID, store.AccountActive)

	// Suspend two, with another reseller's account and one that does not exist among them, and one named twice.
	res, err := e.svc.Bulk(ctx, client, r1, BulkInput{Action: BulkSuspend, AccountIDs: []string{a.ID, b.ID, other.ID, "nope", a.ID}, Reason: "unpaid"})
	if err != nil || len(res) != 4 {
		t.Fatalf("%+v %v", res, err)
	}
	m := byID(res)
	if !m[a.ID].OK || !m[b.ID].OK || m[a.ID].JobID == "" || m[a.ID].Username != "bulka" {
		t.Errorf("own accounts: %+v %+v", m[a.ID], m[b.ID])
	}
	if m[other.ID].OK || m[other.ID].Error != "no such account" || m["nope"].OK {
		t.Errorf("not theirs: %+v %+v", m[other.ID], m["nope"])
	}
	e.waitStatus(t, a.ID, store.AccountSuspended)
	e.waitStatus(t, b.ID, store.AccountSuspended)
	if got, _ := e.svc.Get(ctx, e.admin, other.ID); got.Status != store.AccountActive {
		t.Errorf("another reseller's account was %s", got.Status)
	}
	if got, _ := e.svc.Get(ctx, r1, a.ID); got.StatusDetail != "unpaid" {
		t.Errorf("reason: %q", got.StatusDetail)
	}

	// Suspending again is an error for the suspended one, and fine for the active one.
	res, _ = e.svc.Bulk(ctx, client, r1, BulkInput{Action: BulkSuspend, AccountIDs: []string{a.ID, c.ID}})
	m = byID(res)
	if m[a.ID].OK || !strings.Contains(m[a.ID].Error, "suspended") || !m[c.ID].OK {
		t.Errorf("%+v", res)
	}
	e.waitStatus(t, c.ID, store.AccountSuspended)

	// Unsuspend all three.
	res, err = e.svc.Bulk(ctx, client, r1, BulkInput{Action: BulkUnsuspend, AccountIDs: []string{a.ID, b.ID, c.ID}})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if !r.OK {
			t.Errorf("unsuspend: %+v", r)
		}
	}
	for _, x := range []string{a.ID, b.ID, c.ID} {
		e.waitStatus(t, x, store.AccountActive)
	}

	// Change the package of two; one already there is fine and untouched.
	res, err = e.svc.Bulk(ctx, client, r1, BulkInput{Action: BulkChangePackage, AccountIDs: []string{a.ID, b.ID}, PackageID: big})
	if err != nil || !res[0].OK || !res[1].OK {
		t.Fatalf("%+v %v", res, err)
	}
	e.waitStatus(t, a.ID, store.AccountActive)
	if got, _ := e.svc.Get(ctx, r1, a.ID); got.PackageID != big {
		t.Errorf("package %s", got.PackageID)
	}
	res, _ = e.svc.Bulk(ctx, client, r1, BulkInput{Action: BulkChangePackage, AccountIDs: []string{a.ID}, PackageID: big})
	if !res[0].OK || res[0].JobID != "" {
		t.Errorf("already there: %+v", res)
	}
	var ve *validate.Error
	if _, err := e.svc.Bulk(ctx, client, r1, BulkInput{Action: BulkChangePackage, AccountIDs: []string{a.ID}, PackageID: e.pkgID}); !errors.As(err, &ve) {
		t.Errorf("a package of the admin's: %v", err)
	}

	// Refused as a whole.
	for name, in := range map[string]BulkInput{
		"no action":  {AccountIDs: []string{a.ID}},
		"bad action": {Action: "terminate", AccountIDs: []string{a.ID}},
		"none":       {Action: BulkSuspend},
		"too many":   {Action: BulkSuspend, AccountIDs: make([]string, MaxBulk+1)},
	} {
		if _, err := e.svc.Bulk(ctx, client, r1, in); !errors.As(err, &ve) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.svc.Bulk(ctx, client, nil, BulkInput{Action: BulkSuspend, AccountIDs: []string{a.ID}}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("nobody: %v", err)
	}
}

func TestBulkNeedsThePrivilege(t *testing.T) {
	e := newEnv(t)
	r := e.reseller(t, "limited", store.ResellerLimits{Privileges: []string{store.PrivCreate}})
	pk := e.resellerPackage(t, r, "P", i64(100))
	a, err := e.svc.Create(ctx, client, r, CreateInput{Username: "limcust", Domain: "limcust.example", PackageID: pk, Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	e.waitStatus(t, a.ID, store.AccountActive)
	for _, act := range []string{BulkSuspend, BulkUnsuspend, BulkChangePackage} {
		if _, err := e.svc.Bulk(ctx, client, r, BulkInput{Action: act, AccountIDs: []string{a.ID}, PackageID: pk}); !errors.Is(err, apperr.ErrForbidden) {
			t.Errorf("%s without the privilege: %v", act, err)
		}
	}
}
