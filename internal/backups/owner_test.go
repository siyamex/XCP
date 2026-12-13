package backups_test

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/accounts"
	agentv1 "github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/backups"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/store"
)

// A package whose feature list has the backups and backup_remote features.
func (e *env) remotePackage(t *testing.T) string {
	t.Helper()
	l, err := e.plans.SaveFeatureList(ctx, client, e.admin, "", plans.FeatureListInput{Name: "remote", Features: []string{"backups", "backup_remote"}})
	if err != nil {
		t.Fatal(err)
	}
	pk, err := e.plans.SavePackage(ctx, client, e.admin, "", plans.PackageInput{Name: "Remote", FeatureListID: l.ID})
	if err != nil {
		t.Fatal(err)
	}
	return pk.ID
}

func (e *env) accountOn(t *testing.T, user, pkg string) (accounts.Account, *auth.Principal) {
	t.Helper()
	a, err := e.accts.Create(ctx, client, e.admin, accounts.CreateInput{Username: user, Domain: user + ".example", PackageID: pkg, Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, a.JobID)
	l, err := e.db.AccountLogin(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	return a, &auth.Principal{Login: l, Session: &store.Session{}}
}

func (e *env) resellerWithCustomer(t *testing.T) (*auth.Principal, accounts.Account) {
	t.Helper()
	l, err := e.auth.CreateLogin(ctx, client, e.admin, auth.NewLogin{Username: "rsl", Password: pw, Role: store.RoleReseller, OwnerID: e.admin.Login.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetResellerLimits(ctx, e.db.W, store.ResellerLimits{LoginID: l.ID}, e.admin.Session.CreatedAt); err != nil {
		t.Fatal(err)
	}
	r := &auth.Principal{Login: l, Session: &store.Session{}}
	lists, err := e.plans.ListFeatureLists(ctx, r)
	if err != nil || len(lists) == 0 {
		t.Fatal(lists, err)
	}
	pk, err := e.plans.SavePackage(ctx, client, r, "", plans.PackageInput{Name: "Mine", FeatureListID: lists[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	a, err := e.accts.Create(ctx, client, r, accounts.CreateInput{Username: "rcust", Domain: "rcust.example", PackageID: pk.ID, Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	e.waitJob(t, a.JobID)
	return r, a
}

func publicResolver(_ context.Context, host string) ([]net.IP, error) {
	switch host {
	case "backup.example.com", "minio.example.com":
		return []net.IP{net.ParseIP("203.0.113.9")}, nil
	case "inside.example.com":
		return []net.IP{net.ParseIP("10.0.0.5")}, nil
	case "both.example.com":
		return []net.IP{net.ParseIP("203.0.113.9"), net.ParseIP("127.0.0.1")}, nil
	}
	return nil, errors.New("no such host")
}

func (e *env) scheduledBackups(t *testing.T, p *auth.Principal, accountID string) []backups.Backup {
	t.Helper()
	o, err := e.svc.Overview(ctx, p, accountID)
	if err != nil {
		t.Fatal(err)
	}
	var out []backups.Backup
	for _, b := range o.Backups {
		if b.Kind == store.BackupScheduled {
			out = append(out, b)
		}
	}
	return out
}

// quiet waits until no job is queued or running.
func (e *env) quiet(t *testing.T) {
	t.Helper()
	waitFor(t, func() bool {
		for _, st := range []jobs.Status{jobs.StatusQueued, jobs.StatusRunning} {
			if js, err := e.q.List(ctx, jobs.ListFilter{Status: st}); err != nil || len(js) > 0 {
				return false
			}
		}
		return true
	})
}

// setNow changes the clock once no job is queued or running, since a job reads it.
func (e *env) setNow(t *testing.T, f func() time.Time) {
	t.Helper()
	e.quiet(t)
	e.svc.Now = f
}

func (e *env) runSchedule(t *testing.T, day int) {
	t.Helper()
	e.setNow(t, func() time.Time { return time.Date(2026, 11, day, 2, 5, 0, 0, time.UTC) })
	id, _ := e.q.Enqueue(ctx, backups.JobSchedule, struct{}{}, jobs.EnqueueOptions{})
	e.waitJob(t, id)
}

func (e *env) idle(t *testing.T) {
	t.Helper()
	waitFor(t, func() bool {
		as, _ := e.db.ListAccounts(ctx, store.AccountFilter{OwnerID: "*"})
		for _, a := range as {
			bs, _ := store.AccountBackups(ctx, e.db.R, a.ID)
			for _, b := range bs {
				if b.Status == store.BackupRunning {
					return false
				}
				if rs, _ := e.db.BackupRemotes(ctx, []string{b.ID}); len(rs[b.ID]) > 0 && rs[b.ID][0].Status == store.RemoteRunning {
					return false
				}
			}
		}
		return true
	})
	e.quiet(t) // the pruning that follows a backup is a job of its own
}

func s3Input(name, bucket string) backups.DestinationInput {
	return backups.DestinationInput{Name: name, Kind: "s3", Bucket: bucket, Region: "eu-west-1", AccessKey: "AKIATEST", SecretKey: "s3 secret", Path: "xcp"}
}

func TestOwnDestinationsAreScopedAndSafe(t *testing.T) {
	e := newEnv(t)
	e.useBox(t)
	e.svc.SetResolver(publicResolver)
	_, plain := e.account(t, "carol") // the Default package: no backup_remote
	pkg := e.remotePackage(t)
	_, dave := e.accountOn(t, "dave", pkg)
	_, erin := e.accountOn(t, "erin", pkg)

	// A customer needs the feature.
	if _, err := e.svc.Destinations(ctx, plain); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer without the feature lists: %v", err)
	}
	if _, err := e.svc.OwnerSchedule(ctx, plain); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("or reads a schedule: %v", err)
	}
	if _, err := e.svc.CreateDestination(ctx, client, plain, s3Input("x", "x-bk")); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("or adds one: %v", err)
	}
	// The admin has no own schedule here.
	if _, err := e.svc.OwnerSchedule(ctx, e.admin); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("an admin reads an own schedule: %v", err)
	}

	// What an owner may not point at.
	for name, in := range map[string]backups.DestinationInput{
		"a folder":            {Name: "F", Kind: "folder", Path: "/mnt/backup"},
		"loopback sftp":       {Name: "L", Kind: "sftp", Host: "127.0.0.1", User: "x", Password: "p"},
		"private sftp":        {Name: "P", Kind: "sftp", Host: "10.1.2.3", User: "x", Password: "p"},
		"a name that is in":   {Name: "I", Kind: "sftp", Host: "inside.example.com", User: "x", Password: "p"},
		"one private of two":  {Name: "B", Kind: "sftp", Host: "both.example.com", User: "x", Password: "p"},
		"no such host":        {Name: "N", Kind: "sftp", Host: "nowhere.example.com", User: "x", Password: "p"},
		"a loopback endpoint": {Name: "E", Kind: "s3", Endpoint: "127.0.0.1:9000", Bucket: "bk", AccessKey: "abc", SecretKey: "s"},
		"a link-local one":    {Name: "M", Kind: "s3", Endpoint: "169.254.169.254", Bucket: "bk", AccessKey: "abc", SecretKey: "s"},
		"localhost":           {Name: "H", Kind: "ftp", Host: "::1", User: "x", Password: "p"},
	} {
		if _, err := e.svc.CreateDestination(ctx, client, dave, in); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// A public one works; the admin may use a folder.
	d1, err := e.svc.CreateDestination(ctx, client, dave, backups.DestinationInput{Name: "Offsite", Kind: "sftp", Host: "backup.example.com", User: "xcp", Password: "pw one", Path: "xcp"})
	if err != nil || d1.Name != "Offsite" {
		t.Fatalf("a public sftp: %+v %v", d1, err)
	}
	if _, err := e.svc.CreateDestination(ctx, client, dave, backups.DestinationInput{Name: "Minio", Kind: "s3", Endpoint: "minio.example.com:9000", Bucket: "dave-bk", AccessKey: "abc", SecretKey: "s", Path: "xcp"}); err != nil {
		t.Errorf("a public endpoint: %v", err)
	}
	// Names are per owner.
	if _, err := e.svc.CreateDestination(ctx, client, e.admin, backups.DestinationInput{Name: "Offsite", Kind: "folder", Path: "/mnt/backup"}); err != nil {
		t.Errorf("the admin's own Offsite: %v", err)
	}
	if _, err := e.svc.CreateDestination(ctx, client, erin, backups.DestinationInput{Name: "Offsite", Kind: "sftp", Host: "backup.example.com", User: "xcp", Password: "pw two", Path: "other"}); err != nil {
		t.Errorf("erin's own Offsite: %v", err)
	}
	if _, err := e.svc.CreateDestination(ctx, client, dave, backups.DestinationInput{Name: "Offsite", Kind: "sftp", Host: "backup.example.com", User: "xcp", Password: "pw", Path: "again"}); !conflict(err, "name_taken") {
		t.Errorf("dave's second Offsite: %v", err)
	}

	// Each sees only its own.
	for who, c := range map[string]struct {
		p    *auth.Principal
		want int
	}{"dave": {dave, 2}, "erin": {erin, 1}, "admin": {e.admin, 1}} {
		got, err := e.svc.Destinations(ctx, c.p)
		if err != nil || len(got) != c.want {
			t.Errorf("%s sees %d destinations, want %d (%v)", who, len(got), c.want, err)
		}
		for _, d := range got {
			if strings.Contains(d.Name, "/") {
				t.Errorf("%s: the owner prefix shows in %q", who, d.Name)
			}
		}
	}
	// And cannot touch another's, by id.
	if _, err := e.svc.UpdateDestination(ctx, client, erin, d1.ID, s3Input("Offsite", "x-bk")); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("erin changes dave's: %v", err)
	}
	if err := e.svc.TestDestination(ctx, erin, d1.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("erin tests dave's: %v", err)
	}
	if err := e.svc.DeleteDestination(ctx, client, e.admin, d1.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the admin deletes dave's: %v", err)
	}
	if _, err := e.svc.DestinationFiles(ctx, e.admin, d1.ID, ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the admin lists dave's files: %v", err)
	}
	if _, err := e.svc.FetchFromDestination(ctx, client, e.admin, d1.ID, "dave", "dave-20261102T020500Z.tar.zst"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the admin fetches from dave's: %v", err)
	}
	// Nothing of it can be fetched or listed by the owner either: it is for copies only.
	if _, err := e.svc.FetchFromDestination(ctx, client, dave, d1.ID, "dave", "dave-20261102T020500Z.tar.zst"); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("dave fetches: %v", err)
	}
	if _, err := e.svc.DestinationFiles(ctx, dave, d1.ID, ""); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("dave lists the files: %v", err)
	}
	// The limit.
	for i := range backups.MaxOwnDestinations {
		in := s3Input("S"+string(rune('a'+i)), "bk-"+string(rune('a'+i)))
		if _, err := e.svc.CreateDestination(ctx, client, erin, in); err != nil && i < backups.MaxOwnDestinations-1 {
			t.Fatalf("destination %d: %v", i, err)
		} else if err != nil && !conflict(err, "limit_reached") {
			t.Errorf("over the limit: %v", err)
		}
	}
	// Removing the account's destination that its schedule uses is refused.
	if _, err := e.svc.SetOwnerSchedule(ctx, client, dave, backups.Schedule{Enabled: true, Frequency: "daily", Hour: 2, Day: 1, Keep: 2, DestinationID: d1.ID}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeleteDestination(ctx, client, dave, d1.ID); !conflict(err, "in_use") {
		t.Errorf("deleting the destination of the own schedule: %v", err)
	}
}

func TestOwnScheduleRunsApartFromTheServers(t *testing.T) {
	e := newEnv(t)
	e.useBox(t)
	e.svc.SetResolver(publicResolver)
	pkg := e.remotePackage(t)
	da, dave := e.accountOn(t, "dave", pkg)
	ea, erin := e.accountOn(t, "erin", pkg)
	dd, err := e.svc.CreateDestination(ctx, client, dave, s3Input("Bucket", "dave-bk"))
	if err != nil {
		t.Fatal(err)
	}
	ed, err := e.svc.CreateDestination(ctx, client, erin, s3Input("Bucket", "erin-bk"))
	if err != nil {
		t.Fatal(err)
	}
	daveSpec := &agentv1.RemoteSpec{Kind: "s3", Bucket: "dave-bk", Path: "xcp"}

	// A schedule may use only its own destination, and keeps a bounded number.
	good := backups.Schedule{Enabled: true, Frequency: "daily", Hour: 2, Day: 1, Keep: 2, DestinationID: dd.ID}
	for name, bad := range map[string]backups.Schedule{
		"another's destination": {Enabled: true, Frequency: "daily", Hour: 2, Day: 1, Keep: 2, DestinationID: ed.ID},
		"keeping 15":            {Enabled: true, Frequency: "daily", Hour: 2, Day: 1, Keep: 15, DestinationID: dd.ID},
		"hourly":                {Enabled: true, Frequency: "hourly", Hour: 2, Day: 1, Keep: 2},
		"an unknown one":        {Enabled: true, Frequency: "daily", Hour: 2, Day: 1, Keep: 2, DestinationID: "nope"},
	} {
		if _, err := e.svc.SetOwnerSchedule(ctx, client, dave, bad); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := e.svc.SetOwnerSchedule(ctx, client, dave, good); err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.OwnerSchedule(ctx, dave); err != nil || got != good {
		t.Errorf("read back: %+v %v", got, err)
	}
	if got, _ := e.svc.OwnerSchedule(ctx, erin); got.Enabled {
		t.Errorf("erin has dave's schedule: %+v", got)
	}

	// Three days: dave's account is backed up by its own schedule and keeps the newest 2;
	// erin has none; the admin's is off, so nothing else runs.
	for day := 2; day <= 4; day++ {
		e.runSchedule(t, day)
		e.idle(t)
	}
	mine := e.scheduledBackups(t, dave, da.ID)
	if len(mine) != 2 {
		t.Fatalf("dave's scheduled backups: %d, want the newest 2", len(mine))
	}
	if n := len(e.scheduledBackups(t, erin, ea.ID)); n != 0 {
		t.Errorf("erin has %d scheduled backups", n)
	}
	waitFor(t, func() bool { return len(e.fake.RemoteFiles(daveSpec)) == 2 })
	e.idle(t)
	// Dave sees the copies, at his own destination only; the admin none (they are not the admin's).
	waitFor(t, func() bool {
		mine = e.scheduledBackups(t, dave, da.ID)
		for _, b := range mine {
			if len(b.Remote) != 1 || b.Remote[0].Status != store.RemoteOK {
				return false
			}
		}
		return true
	})
	for _, b := range mine {
		if b.Remote[0].Destination != "Bucket" {
			t.Errorf("dave's view of the copies: %+v", b.Remote)
		}
	}
	for _, b := range e.scheduledBackups(t, e.admin, da.ID) {
		if len(b.Remote) != 0 {
			t.Errorf("the admin sees dave's copies: %+v", b.Remote)
		}
	}
	// A manual backup is not pruned by it, and the server's schedule still prunes only its own.
	if _, err := e.svc.Create(ctx, client, dave, da.ID); err != nil {
		t.Fatal(err)
	}
	e.idle(t)
	e.runSchedule(t, 5)
	e.idle(t)
	o, _ := e.svc.Overview(ctx, dave, da.ID)
	manual, sched := 0, 0
	for _, b := range o.Backups {
		switch b.Kind {
		case store.BackupManual:
			manual++
		case store.BackupScheduled:
			sched++
		}
	}
	if manual != 1 || sched != 2 {
		t.Errorf("manual %d scheduled %d, want 1 and 2", manual, sched)
	}
	// Switching it off stops it, and the same hour does not start twice.
	n := len(e.scheduledBackups(t, dave, da.ID))
	e.runSchedule(t, 5)
	e.idle(t)
	if len(e.scheduledBackups(t, dave, da.ID)) != n {
		t.Error("the schedule started twice in one hour")
	}
	off := good
	off.Enabled = false
	if _, err := e.svc.SetOwnerSchedule(ctx, client, dave, off); err != nil {
		t.Fatal(err)
	}
	var latest string
	if bs := e.scheduledBackups(t, dave, da.ID); len(bs) > 0 {
		latest = bs[0].ID
	}
	e.runSchedule(t, 6)
	e.idle(t)
	if bs := e.scheduledBackups(t, dave, da.ID); len(bs) == 0 || bs[0].ID != latest {
		t.Error("a switched-off schedule made a backup")
	}
}

func TestResellerBackupsOfItsCustomers(t *testing.T) {
	e := newEnv(t)
	e.useBox(t)
	e.svc.SetResolver(publicResolver)
	r, cust := e.resellerWithCustomer(t)
	other, _ := e.account(t, "outsider") // a direct customer of the admin

	// The reseller backs up and sees its own customers' accounts, and no one else's.
	b, err := e.svc.Create(ctx, client, r, cust.ID)
	if err != nil {
		t.Fatalf("reseller creates a backup of its customer: %v", err)
	}
	e.idle(t)
	if o, err := e.svc.Overview(ctx, r, cust.ID); err != nil || len(o.Backups) != 1 {
		t.Errorf("overview: %+v %v", o, err)
	}
	if _, err := e.svc.Overview(ctx, r, other.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a reseller sees an outsider's backups: %v", err)
	}
	if _, err := e.svc.Create(ctx, client, r, other.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a reseller backs up an outsider: %v", err)
	}
	// The admin's own view of a reseller's customer is unchanged: not theirs.
	if _, err := e.svc.Overview(ctx, e.admin, cust.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the admin sees the reseller's customer's backups: %v", err)
	}

	// Its own destination and schedule over all its customers.
	d, err := e.svc.CreateDestination(ctx, client, r, s3Input("Reseller bucket", "rsl-bk"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetOwnerSchedule(ctx, client, r, backups.Schedule{Enabled: true, Frequency: "daily", Hour: 2, Day: 1, Keep: 3, DestinationID: d.ID}); err != nil {
		t.Fatal(err)
	}
	e.runSchedule(t, 3)
	e.idle(t)
	if n := len(e.scheduledBackups(t, r, cust.ID)); n != 1 {
		t.Errorf("the reseller's schedule made %d backups of its customer", n)
	}
	if bs, _ := store.AccountBackups(ctx, e.db.R, other.ID); len(bs) != 0 {
		t.Errorf("it backed up an outsider: %d", len(bs))
	}
	waitFor(t, func() bool {
		return len(e.fake.RemoteFiles(&agentv1.RemoteSpec{Kind: "s3", Bucket: "rsl-bk", Path: "xcp"})) == 1
	})
	// The reseller sends a manual backup there too, but not to someone else's destination.
	rb := e.scheduledBackups(t, r, cust.ID)[0]
	if _, err := e.svc.SendToDestination(ctx, client, r, b.ID, d.ID); err != nil {
		t.Errorf("send a customer's backup to its own destination: %v", err)
	}
	adminDest, err := e.svc.CreateDestination(ctx, client, e.admin, backups.DestinationInput{Name: "Disk", Kind: "folder", Path: "/mnt/backup"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SendToDestination(ctx, client, r, rb.ID, adminDest.ID); !field(err, "destination_id") {
		t.Errorf("a reseller sends to the admin's destination: %v", err)
	}
	if _, err := e.svc.SendToDestination(ctx, client, r, "nope", d.ID); err == nil {
		t.Error("a reseller sent a backup that does not exist")
	}
	e.idle(t)
	// A reseller does not reach the whole-server things.
	if _, err := e.svc.Orphans(ctx, r); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a reseller lists removed accounts' backups: %v", err)
	}
	if _, err := e.svc.GetSchedule(ctx, r); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a reseller reads the server's schedule: %v", err)
	}
}
