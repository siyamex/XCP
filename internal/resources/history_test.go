package resources_test

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

func TestDiskAndTrafficHistory(t *testing.T) {
	e := newEnv(t)
	day := func(back int) string { return e.now.AddDate(0, 0, -back).Format(time.DateOnly) }
	// The fake host reports alice at 5 GiB; two days of recording, the later one of the day wins.
	e.now = e.now.AddDate(0, 0, -2)
	if n, err := e.svc.RecordDisk(ctx); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	e.now = e.now.AddDate(0, 0, 2)
	for range 2 {
		if _, err := e.svc.RecordDisk(ctx); err != nil {
			t.Fatal(err)
		}
	}
	err := e.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.AddUsage(ctx, tx, "alice", store.Usage{Domain: "alice.example", Day: day(1), Web: 1000, Mail: 20, FTP: 3}); err != nil {
			return err
		}
		if err := store.AddUsage(ctx, tx, "alice", store.Usage{Domain: "other.example", Day: day(1), Web: 500}); err != nil {
			return err
		}
		return store.AddUsage(ctx, tx, "alice", store.Usage{Domain: "alice.example", Day: day(0), Web: 7})
	})
	if err != nil {
		t.Fatal(err)
	}

	h, err := e.svc.History(ctx, e.admin, "alice", 7)
	if err != nil || len(h.Items) != 7 || h.Username != "alice" || h.Days != 7 {
		t.Fatalf("%+v %v", h, err)
	}
	if h.Items[0].Day != day(6) || h.Items[6].Day != day(0) {
		t.Errorf("days: %s .. %s", h.Items[0].Day, h.Items[6].Day)
	}
	got := map[string]resourcesDay{}
	for _, it := range h.Items {
		got[it.Day] = resourcesDay{it.DiskBytes, it.Web, it.Mail, it.FTP}
	}
	if d := got[day(2)]; d.disk == nil || *d.disk != 5<<30 || d.web != 0 {
		t.Errorf("two days ago: %+v", d)
	}
	if d := got[day(1)]; d.disk != nil || d.web != 1500 || d.mail != 20 || d.ftp != 3 {
		t.Errorf("yesterday: %+v", d)
	}
	if d := got[day(0)]; d.disk == nil || d.web != 7 {
		t.Errorf("today: %+v", d)
	}
	if h.DiskMB != nil || h.BandwidthMB != nil {
		t.Errorf("the test package has no disk or traffic limit: %+v", h) // limits are shown when the package has them
	}
	// The default and the bounds.
	if h, err = e.svc.History(ctx, e.admin, "alice", 0); err != nil || len(h.Items) != 30 {
		t.Errorf("default: %d %v", len(h.Items), err)
	}
	var ve *validate.Error
	for _, d := range []int{-1, 367} {
		if _, err := e.svc.History(ctx, e.admin, "alice", d); !errors.As(err, &ve) {
			t.Errorf("%d days: %v", d, err)
		}
	}
}

type resourcesDay struct {
	disk           *int64
	web, mail, ftp int64
}

func TestHistoryAccess(t *testing.T) {
	e := newEnv(t)
	if err := store.CreateLogin(ctx, e.db.W, &store.Login{ID: "LR1", Username: "r1", Role: store.RoleReseller, PasswordHash: "x", Status: "active"}); err != nil {
		t.Fatal(err)
	}
	if err := e.db.Tx(ctx, func(tx *sql.Tx) error {
		return store.InsertAccount(ctx, tx, &store.Account{ID: "rcust", Username: "rcust", UID: 20001, OwnerID: "LR1", PackageID: "PFS", PrimaryDomain: "rcust.example", Status: store.AccountActive})
	}); err != nil {
		t.Fatal(err)
	}
	reseller := principal("R1", store.RoleReseller, "")
	other := principal("R2", store.RoleReseller, "")
	if _, err := e.svc.History(ctx, reseller, "rcust", 7); err != nil {
		t.Errorf("a reseller's own customer: %v", err)
	}
	if _, err := e.svc.History(ctx, reseller, "alice", 7); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the admin's customer: %v", err)
	}
	if _, err := e.svc.History(ctx, other, "rcust", 7); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another reseller's customer: %v", err)
	}
	if _, err := e.svc.History(ctx, e.alice, "alice", 7); err != nil {
		t.Errorf("a customer: %v", err)
	}
	if _, err := e.svc.History(ctx, e.carol, "alice", 7); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another customer: %v", err)
	}
	if _, err := e.svc.History(ctx, e.nostats, "dave", 7); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a package without statistics: %v", err)
	}
	if _, err := e.svc.History(ctx, nil, "alice", 7); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("nobody: %v", err)
	}
}
