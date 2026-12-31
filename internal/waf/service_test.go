package waf

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
	"github.com/siyamex/XCP/internal/validate"
)

type sites struct{ n int }

func (s *sites) EnqueueSite(context.Context, *sql.Tx, string, string) (string, error) {
	s.n++
	return "J", nil
}

func TestWAF(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		for _, fl := range []struct{ id, feature string }{{"FW", FeatureWAF}, {"FN", "ssh"}} {
			if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: fl.id, Name: fl.id, Features: []string{fl.feature}}, true); err != nil {
				return err
			}
			if err := store.SavePackage(ctx, tx, &store.Package{ID: "P" + fl.id, Name: fl.id, FeatureListID: fl.id, Limits: []byte("{}")}, true); err != nil {
				return err
			}
		}
		for i, u := range []struct{ id, pkg string }{{"alice", "PFW"}, {"bob", "PFN"}} {
			if err := store.InsertAccount(ctx, tx, &store.Account{ID: u.id, Username: u.id, UID: 10001 + i, PackageID: u.pkg, PrimaryDomain: u.id + ".example", Status: store.AccountActive}); err != nil {
				return err
			}
		}
		for _, d := range []store.Domain{
			{ID: "D1", AccountID: "alice", Name: "alice.example", Kind: store.DomainPrimary, DocRoot: "public_html"},
			{ID: "D2", AccountID: "alice", Name: "shop.example", Kind: store.DomainAddon, DocRoot: "shop"},
			{ID: "D3", AccountID: "alice", Name: "alias.example", Kind: store.DomainAlias, ParentID: "D1"},
			{ID: "D4", AccountID: "bob", Name: "bob.example", Kind: store.DomainPrimary, DocRoot: "public_html"},
		} {
			if err := store.InsertDomain(ctx, tx, &d); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	fake := agentrpc.NewFake()
	st := &sites{}
	def := "detect"
	s := NewService(db, audit.NewRecorder(db), plans.NewService(db, audit.NewRecorder(db)), fake, st, func(context.Context) string { return def })
	user := func(id string) *auth.Principal {
		return &auth.Principal{Login: &store.Login{ID: "L" + id, Role: store.RoleUser, AccountID: id}, Session: &store.Session{}}
	}
	alice, c := user("alice"), auth.Client{}

	o, err := s.Get(ctx, alice, "alice")
	if err != nil || !o.CanChange || o.Default != "detect" || len(o.Domains) != 2 || o.Domains[0].Effective != "detect" || !o.Installed {
		t.Fatalf("overview: %+v %v", o, err)
	}
	if o, _ := s.Get(ctx, user("bob"), "bob"); o.CanChange {
		t.Error("bob may change without the feature")
	}
	if _, err := s.Set(ctx, c, user("bob"), "D4", SetInput{Mode: ModeOff}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("without the feature: %v", err)
	}
	if _, err := s.Set(ctx, c, alice, "D4", SetInput{Mode: ModeOff}); err == nil {
		t.Error("alice changed bob's domain")
	}
	var ve *validate.Error
	for _, in := range []SetInput{{Mode: "block"}, {Mode: ModeOn, Disabled: []int{0}}, {Mode: ModeOn, Disabled: make([]int, 101)}} {
		if _, err := s.Set(ctx, c, alice, "D1", in); !errors.As(err, &ve) {
			t.Errorf("%+v: %v", in, err)
		}
	}
	if _, err := s.Set(ctx, c, alice, "D3", SetInput{Mode: ModeOn}); !errors.As(err, &ve) {
		t.Error("an alias has its own firewall")
	}
	if _, err := s.Set(ctx, c, alice, "D1", SetInput{Mode: ModeOn, Disabled: []int{942100, 920350, 942100}}); err != nil || st.n != 1 {
		t.Fatalf("set: %v %d", err, st.n)
	}
	vh, err := s.Vhosts(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if vh["D1"].Engine != agent.WAFOn || !slices.Equal(vh["D1"].Disabled, []int{920350, 942100}) || vh["D2"].Engine != agent.WAFDetect || vh["D3"].Engine != agent.WAFDetect {
		t.Fatalf("vhosts: %+v", vh)
	}
	def = "off"
	if vh, _ := s.Vhosts(ctx, "alice"); vh["D2"].Engine != "" || vh["D1"].Engine != agent.WAFOn {
		t.Errorf("following the default: %+v", vh)
	}

	fake.AddWAFEntry(&agentv1.WAFLogEntry{Host: "alice.example", Uri: "/?id=1", Status: 403, Rules: []*agentv1.WAFRuleHit{{Id: "942100", Message: "SQLi"}}})
	fake.AddWAFEntry(&agentv1.WAFLogEntry{Host: "www.shop.example", Uri: "/x"})
	fake.AddWAFEntry(&agentv1.WAFLogEntry{Host: "bob.example", Uri: "/y"})
	log, err := s.Log(ctx, alice, "alice", 50)
	if err != nil || len(log) != 2 || log[0].Rules[0].ID != "942100" {
		t.Fatalf("alice's log: %+v %v", log, err)
	}
	if _, err := s.Log(ctx, alice, "", 50); !errors.Is(err, apperr.ErrForbidden) {
		t.Error("a customer read the server's log")
	}
	adm := &auth.Principal{Login: &store.Login{ID: "LA", Role: store.RoleAdmin}, Session: &store.Session{}}
	if all, _ := s.Log(ctx, adm, "", 50); len(all) != 3 {
		t.Errorf("the server's log: %+v", all)
	}
}
