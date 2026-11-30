package serverinfo_test

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

func TestWebStatus(t *testing.T) {
	e := newEnv(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	e.svc.Now = func() time.Time { return now }
	err := e.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: "F", Name: "f"}, true); err != nil {
			return err
		}
		if err := store.SavePackage(ctx, tx, &store.Package{ID: "P", Name: "p", FeatureListID: "F", Limits: []byte("{}")}, true); err != nil {
			return err
		}
		for i, u := range []string{"alice", "bob"} {
			a := &store.Account{ID: u, Username: u, UID: 10001 + i, PackageID: "P", PrimaryDomain: u + ".example", Status: store.AccountActive}
			if err := store.InsertAccount(ctx, tx, a); err != nil {
				return err
			}
		}
		for _, x := range []struct {
			acct, domain, day string
			web, mail         int64
		}{
			{"alice", "alice.example", "2026-11-30", 100, 0},
			{"alice", "alice.example", "2026-11-25", 900, 0},
			{"alice", "blog.alice.example", "2026-11-30", 50, 0},
			{"bob", "bob.example", "2026-11-30", 300, 0},
			{"bob", "bob.example", "2026-10-01", 99999, 0},    // too old
			{"bob", "mail.bob.example", "2026-11-30", 0, 777}, // no web traffic
		} {
			if err := store.AddUsage(ctx, tx, x.acct, store.Usage{Domain: x.domain, Day: x.day, Web: x.web, Mail: x.mail}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.WebStatus(ctx, e.user, 1); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer: %v", err)
	}
	var ve *validate.Error
	if _, err := e.svc.WebStatus(ctx, e.admin, 0); !errors.As(err, &ve) {
		t.Errorf("0 days: %v", err)
	}
	st, err := e.svc.WebStatus(ctx, e.admin, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Apache.Available || st.Apache.BusyWorkers != 2 || st.Apache.TotalBytes != 4096*1024 || st.Apache.States["writing"] != 1 {
		t.Errorf("apache: %+v", st.Apache)
	}
	if len(st.TopSites) != 3 || st.TopSites[0].Domain != "bob.example" || st.TopSites[0].Bytes != 300 || st.TopSites[2].Domain != "blog.alice.example" {
		t.Errorf("today: %+v", st.TopSites)
	}
	st, _ = e.svc.WebStatus(ctx, e.admin, 7)
	if st.TopSites[0].Domain != "alice.example" || st.TopSites[0].Bytes != 1000 || st.TopSites[0].Username != "alice" {
		t.Errorf("a week: %+v", st.TopSites)
	}
}
