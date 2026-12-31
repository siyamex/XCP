package importer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/accounts"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/cronjobs"
	"github.com/siyamex/XCP/internal/databases"
	"github.com/siyamex/XCP/internal/domains"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/mail"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
)

// stubs records what an import asks for; accounts and domains are real rows.
type stubs struct {
	db    *store.DB
	calls []string
}

func (s *stubs) Create(ctx context.Context, _ auth.Client, _ *auth.Principal, in accounts.CreateInput) (accounts.Account, error) {
	a := &store.Account{ID: ids.New(), Username: in.Username, UID: 10100, PackageID: in.PackageID, PrimaryDomain: in.Domain, Status: store.AccountActive}
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		return errors.Join(store.InsertAccount(ctx, tx, a), store.InsertDomain(ctx, tx, &store.Domain{ID: ids.New(), AccountID: a.ID, Name: in.Domain, Kind: store.DomainPrimary, DocRoot: "public_html"}))
	})
	s.calls = append(s.calls, "account "+in.Username+" "+in.Domain+" "+in.Email)
	return accounts.Account{ID: a.ID, Username: a.Username}, err
}

func (s *stubs) Add(ctx context.Context, _ auth.Client, _ *auth.Principal, accountID string, in domains.AddInput) (domains.Domain, error) {
	name := in.Name
	if in.Kind == "sub" {
		p, err := s.db.DomainByID(ctx, in.ParentID)
		if err != nil {
			return domains.Domain{}, err
		}
		name += "." + p.Name
	}
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		return store.InsertDomain(ctx, tx, &store.Domain{ID: ids.New(), AccountID: accountID, Name: name, Kind: in.Kind, ParentID: in.ParentID, DocRoot: in.DocRoot})
	})
	s.calls = append(s.calls, fmt.Sprintf("domain %s %s %s", in.Kind, name, in.DocRoot))
	return domains.Domain{}, err
}

func (s *stubs) Update(_ context.Context, _ auth.Client, _ *auth.Principal, _ string, in domains.UpdateInput) (domains.Domain, error) {
	s.calls = append(s.calls, "docroot "+in.DocRoot)
	return domains.Domain{}, nil
}

func (s *stubs) CreateDatabase(_ context.Context, _ auth.Client, _ *auth.Principal, _, _, name string) (databases.Database, error) {
	s.calls = append(s.calls, "database "+name)
	return databases.Database{ID: "DB-" + name, Name: name}, nil
}

func (s *stubs) CreateUser(_ context.Context, _ auth.Client, _ *auth.Principal, _, _, name, _ string) (databases.User, error) {
	s.calls = append(s.calls, "dbuser new "+name)
	return databases.User{ID: "U-" + name, Name: name}, nil
}

func (s *stubs) ImportUser(_ context.Context, _ auth.Client, _ *auth.Principal, _, name, hash string) (databases.User, error) {
	s.calls = append(s.calls, "dbuser "+name+" "+hash)
	return databases.User{ID: "U-" + name, Name: name}, nil
}

func (s *stubs) SetGrant(_ context.Context, _ auth.Client, _ *auth.Principal, userID, dbID string, in databases.GrantInput) (string, error) {
	s.calls = append(s.calls, "grant "+userID+" "+dbID+" "+strings.Join(in.Privileges, ","))
	return "", nil
}

func (s *stubs) CreateMailbox(_ context.Context, _ auth.Client, _ *auth.Principal, _ string, in mail.MailboxInput) (mail.Mailbox, error) {
	if in.QuotaMB > 100 {
		return mail.Mailbox{}, apperr.NewConflict("quota", "too big")
	}
	s.calls = append(s.calls, fmt.Sprintf("mailbox %s hash=%v quota=%d", in.Local, strings.HasPrefix(in.PasswordHash, "{SHA512-CRYPT}$6$"), in.QuotaMB))
	return mail.Mailbox{}, nil
}

func (s *stubs) CreateForwarder(_ context.Context, _ auth.Client, _ *auth.Principal, _ string, in mail.ForwarderInput) (mail.Forwarder, error) {
	s.calls = append(s.calls, "forwarder "+in.Local+" "+strings.Join(in.To, ","))
	return mail.Forwarder{}, nil
}

func (s *stubs) CreateCron(_ context.Context, _ auth.Client, _ *auth.Principal, _ string, in cronjobs.Input) (cronjobs.Job, error) {
	s.calls = append(s.calls, "cron "+in.Schedule+" | "+in.Command)
	return cronjobs.Job{}, nil
}

type cronStub struct{ *stubs }

func (c cronStub) Create(ctx context.Context, cl auth.Client, p *auth.Principal, id string, in cronjobs.Input) (cronjobs.Job, error) {
	return c.CreateCron(ctx, cl, p, id, in)
}

func TestImport(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	adminLogin := &store.Login{ID: "LA", Username: "root", Role: store.RoleAdmin, PasswordHash: "x"}
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: "F", Name: "F", Features: []string{"mysql"}}, true); err != nil {
			return err
		}
		if err := store.SavePackage(ctx, tx, &store.Package{ID: "P", Name: "P", FeatureListID: "F", Limits: []byte("{}")}, true); err != nil {
			return err
		}
		return store.CreateLogin(ctx, tx, adminLogin)
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := audit.NewRecorder(db)
	q := jobs.NewQueue(db)
	box, _ := secretbox.New(make([]byte, secretbox.KeySize))
	fake := agentrpc.NewFake()
	fake.AddImport("user.admin.daold.tar.zst", &agentv1.CPManifest{
		Source: "directadmin", User: "daold", MainDomain: "da.example", MainDocRoot: "domains/da.example/public_html",
	})
	fake.AddImport("cpmove-olduser.tar.gz", &agentv1.CPManifest{
		Source: "cpanel", User: "olduser", MainDomain: "old.example", Email: "o@example.com",
		Domains: []*agentv1.CPDomainMsg{
			{Name: "addon.example", Kind: "addon", DocRoot: "addon"},
			{Name: "blog.old.example", Kind: "sub", DocRoot: "public_html/blog", Parent: "old.example"},
			{Name: "parked.example", Kind: "alias", Parent: "old.example"},
		},
		Databases: []string{"olduser_shop", "legacy"},
		DbUsers: []*agentv1.CPDBUserMsg{
			{Name: "olduser_app", Hash: "*94BDCEBE19083CE2A1F959FD02F964C7AF4CFC29", Grants: []*agentv1.CPGrantMsg{
				{Database: "olduser_shop", Privileges: []string{"ALL"}},
				{Database: "legacy", Privileges: []string{"SELECT", "SUPER"}},
			}},
			{Name: "olduser_nopw"},
		},
		Mailboxes: []*agentv1.CPMailboxMsg{
			{Domain: "old.example", Local: "info", Hash: "$6$saltsalt$abcdefghijklmnop", QuotaMb: 500},
			{Domain: "addon.example", Local: "nohash"},
			{Domain: "gone.example", Local: "x"},
		},
		Forwarders: []*agentv1.CPForwarderMsg{{Domain: "old.example", Local: "sales", To: []string{"info@old.example"}}},
		Cron:       []string{"*/5\t*  * * * php /home/olduser/cron.php --x", "@daily /bin/true"},
		Warnings:   []string{"DNS zone old.example is not imported: XCP makes its own"},
	})
	st := &stubs{db: db}
	s := NewService(db, rec, q, fake, box, Services{Accounts: st, Domains: st, Databases: st, Mail: st, Cron: cronStub{st}})
	s.Poll = 10 * time.Millisecond
	w := jobs.NewWorker(q, "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	w.Poll = 10 * time.Millisecond
	s.RegisterJobs(w)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx); close(done) }()
	defer func() { stop(); <-done }()
	wait := func(id string) *jobs.Job {
		for range 6000 {
			if j, _ := q.Get(ctx, id); j != nil && (j.Status == jobs.StatusSucceeded || j.Status == jobs.StatusFailed) {
				return j
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("job %s did not finish", id)
		return nil
	}
	p := &auth.Principal{Login: adminLogin, Session: &store.Session{}}
	c := auth.Client{}
	user := &auth.Principal{Login: &store.Login{ID: "LU", Role: store.RoleUser}, Session: &store.Session{}}
	if _, err := s.Files(ctx, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Error("a customer listed the import folder")
	}
	files, err := s.Files(ctx, p)
	if err != nil || len(files) != 2 {
		t.Fatalf("%v %v", files, err)
	}
	job, err := s.Inspect(ctx, p, "cpmove-olduser.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	if j := wait(job); j.Status != jobs.StatusSucceeded || !strings.Contains(string(j.Result), `"main_domain":"old.example"`) {
		t.Fatalf("inspect: %+v", j)
	}
	if _, err := s.Start(ctx, c, p, StartInput{File: "../x.tar.gz", PackageID: "P", Password: "a long password"}); err == nil {
		t.Error("a path outside the folder")
	}
	imp, err := s.Start(ctx, c, p, StartInput{File: "cpmove-olduser.tar.gz", Username: "newuser", PackageID: "P", Password: "a long password"})
	if err != nil {
		t.Fatal(err)
	}
	j, _ := q.Get(ctx, imp.JobID)
	if strings.Contains(string(j.Payload), "a long password") {
		t.Error("the job holds the password in the clear")
	}
	if j := wait(imp.JobID); j.Status != jobs.StatusSucceeded {
		t.Fatalf("import: %+v", j)
	}
	want := []string{
		"account newuser old.example o@example.com",
		"domain addon addon.example addon",
		"domain sub blog.old.example public_html/blog",
		"domain alias parked.example ",
		"database newuser_shop",
		"database newuser_legacy",
		"dbuser newuser_app *94BDCEBE19083CE2A1F959FD02F964C7AF4CFC29",
		"grant U-newuser_app DB-newuser_shop ALL",
		"grant U-newuser_app DB-newuser_legacy SELECT",
		"dbuser new newuser_nopw",
		"mailbox info hash=true quota=0",
		"mailbox nohash hash=false quota=0",
		"forwarder sales info@old.example",
		"cron */5 * * * * | php /home/newuser/cron.php --x",
		"cron @daily | /bin/true",
	}
	if !slices.Equal(st.calls, want) {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(st.calls, "\n"), strings.Join(want, "\n"))
	}
	got, err := s.Get(ctx, p, imp.ID)
	if err != nil || got.Status != "ok" || got.OldUser != "olduser" || got.AccountID == "" {
		t.Fatalf("import: %+v %v", got, err)
	}
	ws := strings.Join(got.Warnings, "\n")
	for _, w := range []string{"DNS zone", "legacy had no olduser_ prefix", "SUPER", "newuser_nopw got a new password", "nohash@addon.example got a new password", "gone.example"} {
		if !strings.Contains(ws, w) {
			t.Errorf("no warning about %s:\n%s", w, ws)
		}
	}
	calls := strings.Join(fake.Calls(), "\n")
	if !strings.Contains(calls, "ImportRestoreHome cpmove-olduser.tar.gz newuser cpanel") || !strings.Contains(calls, "ImportRestoreDatabase cpmove-olduser.tar.gz olduser_shop -> newuser_shop") {
		t.Errorf("agent calls:\n%s", calls)
	}
}

func TestImportDirectAdmin(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	adminLogin := &store.Login{ID: "LA", Username: "root", Role: store.RoleAdmin, PasswordHash: "x"}
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: "F", Name: "F", Features: []string{"mysql"}}, true); err != nil {
			return err
		}
		if err := store.SavePackage(ctx, tx, &store.Package{ID: "P", Name: "P", FeatureListID: "F", Limits: []byte("{}")}, true); err != nil {
			return err
		}
		return store.CreateLogin(ctx, tx, adminLogin)
	})
	if err != nil {
		t.Fatal(err)
	}
	q := jobs.NewQueue(db)
	box, _ := secretbox.New(make([]byte, secretbox.KeySize))
	fake := agentrpc.NewFake()
	fake.AddImport("user.admin.daold.tar.zst", &agentv1.CPManifest{
		Source: "directadmin", User: "daold", MainDomain: "da.example", MainDocRoot: "domains/da.example/public_html",
		Databases: []string{"daold_shop"},
	})
	st := &stubs{db: db}
	s := NewService(db, audit.NewRecorder(db), q, fake, box, Services{Accounts: st, Domains: st, Databases: st, Mail: st, Cron: cronStub{st}})
	s.Poll = 10 * time.Millisecond
	w := jobs.NewWorker(q, "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	w.Poll = 10 * time.Millisecond
	s.RegisterJobs(w)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx); close(done) }()
	defer func() { stop(); <-done }()
	p := &auth.Principal{Login: adminLogin, Session: &store.Session{}}
	imp, err := s.Start(ctx, auth.Client{}, p, StartInput{File: "user.admin.daold.tar.zst", PackageID: "P", Password: "a long password"})
	if err != nil {
		t.Fatal(err)
	}
	for range 6000 {
		if j, _ := q.Get(ctx, imp.JobID); j != nil && (j.Status == jobs.StatusSucceeded || j.Status == jobs.StatusFailed) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	got, _ := s.Get(ctx, p, imp.ID)
	if got.Status != "ok" || got.Source != "directadmin" || got.Username != "daold" {
		t.Fatalf("import: %+v", got)
	}
	if !slices.Contains(st.calls, "docroot domains/da.example/public_html") || !slices.Contains(st.calls, "database daold_shop") {
		t.Errorf("calls: %v", st.calls)
	}
	calls := strings.Join(fake.Calls(), "\n")
	if !strings.Contains(calls, "ImportRestoreHome user.admin.daold.tar.zst daold directadmin") {
		t.Errorf("agent calls:\n%s", calls)
	}
}

func TestUploadAndFetch(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	q := jobs.NewQueue(db)
	box, _ := secretbox.New(make([]byte, secretbox.KeySize))
	fake := agentrpc.NewFake()
	s := NewService(db, audit.NewRecorder(db), q, fake, box, Services{})
	w := jobs.NewWorker(q, "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	w.Poll = 10 * time.Millisecond
	s.RegisterJobs(w)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx); close(done) }()
	defer func() { stop(); <-done }()
	p := &auth.Principal{Login: &store.Login{ID: "LA", Role: store.RoleAdmin}, Session: &store.Session{}}
	user := &auth.Principal{Login: &store.Login{ID: "LU", Role: store.RoleUser}, Session: &store.Session{}}
	c := auth.Client{}
	if _, err := s.StartUpload(user); !errors.Is(err, apperr.ErrForbidden) {
		t.Error("a customer uploads")
	}
	id, err := s.StartUpload(p)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := s.WriteUpload(ctx, p, id, 0, []byte("first ")); err != nil || n != 6 {
		t.Fatal(n, err)
	}
	if _, err := s.WriteUpload(ctx, p, id, 0, []byte("again")); !errors.As(err, new(*apperr.Conflict)) {
		t.Errorf("a chunk at the wrong offset: %v", err)
	}
	if n, err := s.WriteUpload(ctx, p, id, 6, []byte("second")); err != nil || n != 12 {
		t.Fatal(n, err)
	}
	if _, err := s.FinishUpload(ctx, c, p, id, "../x.tar.gz"); err == nil {
		t.Error("a bad name")
	}
	if n, err := s.FinishUpload(ctx, c, p, id, "cpmove-up.tar.gz"); err != nil || n != 12 {
		t.Fatal(n, err)
	}
	if _, err := s.Fetch(ctx, c, p, "file:///etc/shadow", "x.tar.gz"); err == nil {
		t.Error("a file address")
	}
	job, err := s.Fetch(ctx, c, p, "https://old.example/backup.tar.gz?token=secret", "fetched.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	for range 6000 {
		if j, _ := q.Get(ctx, job); j != nil && j.Status == jobs.StatusSucceeded {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	files, _ := s.Files(ctx, p)
	if len(files) != 2 {
		t.Fatalf("files: %+v", files)
	}
	if err := s.DeleteFile(ctx, c, p, "cpmove-up.tar.gz"); err != nil {
		t.Fatal(err)
	}
	if files, _ := s.Files(ctx, p); len(files) != 1 || files[0].Name != "fetched.tar.gz" {
		t.Fatalf("after delete: %+v", files)
	}
	evs, _ := audit.NewRecorder(db).List(ctx, audit.Filter{Action: "import.fetch"})
	for _, e := range evs {
		if strings.Contains(fmt.Sprint(e.Details), "secret") {
			t.Error("the audit log keeps the address's token")
		}
	}
}
