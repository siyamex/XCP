package httpapi

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/siyamex/XCP/internal/accounts"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
)

// A reseller follows the jobs of its own customers' accounts, not anyone else's.
func TestResellerSeesOnlyItsCustomersJobs(t *testing.T) {
	h := newHarness(t)
	admin := h.browser()
	admin.login("root", rootPW)
	if _, err := h.auth.CreateLogin(context.Background(), auth.Client{}, nil, auth.NewLogin{Username: "rs1", Password: rootPW, Role: store.RoleReseller}); err != nil {
		t.Fatal(err)
	}
	rs := h.browser()
	rs.login("rs1", rootPW)

	var pkgs struct{ Items []plans.Package }
	json.NewDecoder(admin.do("GET", "/packages", nil).Body).Decode(&pkgs)
	var other accounts.Account
	json.NewDecoder(admin.do("POST", "/accounts", map[string]any{
		"username": "alice", "domain": "alice.example", "package_id": pkgs.Items[0].ID, "password": rootPW,
	}).Body).Decode(&other)

	var lists struct{ Items []plans.FeatureList }
	json.NewDecoder(rs.do("GET", "/feature-lists", nil).Body).Decode(&lists)
	var pk plans.Package
	resp := rs.do("POST", "/packages", map[string]any{"name": "Small", "feature_list_id": lists.Items[0].ID})
	json.NewDecoder(resp.Body).Decode(&pk)
	if resp.StatusCode != 201 {
		t.Fatalf("package = %d %+v", resp.StatusCode, pk)
	}
	var mine accounts.Account
	resp = rs.do("POST", "/accounts", map[string]any{
		"username": "cust1", "domain": "cust1.example", "package_id": pk.ID, "password": rootPW,
	})
	json.NewDecoder(resp.Body).Decode(&mine)
	if resp.StatusCode != 202 {
		t.Fatalf("create = %d %+v", resp.StatusCode, mine)
	}
	if j := rs.waitJob(t, mine.JobID); j.Status != "succeeded" {
		t.Fatalf("own job = %+v", j)
	}
	admin.waitJob(t, other.JobID)
	wantProblem(t, rs.do("GET", "/jobs/"+other.JobID, nil), 404, "not_found")
}
