package importer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/accounts"
	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/cronjobs"
	"github.com/siyamex/XCP/internal/databases"
	"github.com/siyamex/XCP/internal/domains"
	"github.com/siyamex/XCP/internal/jobs"
	mailsvc "github.com/siyamex/XCP/internal/mail"
	"github.com/siyamex/XCP/internal/store"
)

// run is one import in progress: it records what it does.
type run struct {
	s   *Service
	ctx context.Context
	i   *store.Import
	r   jobs.Reporter
	p   *auth.Principal
	c   auth.Client
}

func (x *run) log(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	x.i.Log = append(x.i.Log, line)
	x.r.Logf("%s", line)
	_ = store.SaveImport(x.ctx, x.s.db.W, x.i)
}

func (x *run) warn(format string, args ...any) {
	x.i.Warnings = append(x.i.Warnings, fmt.Sprintf(format, args...))
	_ = store.SaveImport(x.ctx, x.s.db.W, x.i)
}

// waitAccount waits until the account has no job left to run.
func (x *run) waitAccount(accountID string) error {
	deadline := time.Now().Add(x.s.Wait)
	for {
		n, err := store.PendingAccountJobs(x.ctx, x.s.db.R, accountID)
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("the account's jobs did not finish in time")
		}
		select {
		case <-x.ctx.Done():
			return x.ctx.Err()
		case <-time.After(x.s.Poll):
		}
	}
}

// renamer gives names of the backup the new account's prefix.
type renamer struct{ from, to string }

func (n renamer) name(s string) (string, bool) {
	if rest, ok := strings.CutPrefix(s, n.from+"_"); ok {
		return n.to + "_" + rest, true
	}
	return n.to + "_" + s, false
}

func (s *Service) importJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p importPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.ImportID == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	i, err := store.ImportByID(ctx, s.db.R, p.ImportID)
	if err != nil {
		return nil, jobs.Permanent(err)
	}
	x := &run{s: s, ctx: ctx, i: i, r: r}
	err = x.do(j, p)
	if err != nil {
		x.i.Status = "failed"
		x.log("failed: %v", err)
		return nil, jobs.Permanent(err)
	}
	x.i.Status = "ok"
	x.log("done")
	return map[string]any{"account_id": x.i.AccountID, "username": x.i.Username, "warnings": len(x.i.Warnings)}, nil
}

func (x *run) do(j *jobs.Job, p importPayload) error {
	s := x.s
	login, err := s.db.LoginByID(x.ctx, j.CreatedBy)
	if err != nil || login.Role != store.RoleAdmin {
		return errors.New("the admin who started the import is gone")
	}
	x.p = &auth.Principal{Login: login, Session: &store.Session{}}
	pass, err := s.box.Open(p.PassEnc, passAD(x.i.ID))
	if err != nil {
		return err
	}
	x.log("reading %s", x.i.File)
	m, err := s.agent.ImportInspect(x.ctx, &agentv1.ImportFileRequest{File: x.i.File})
	if err != nil {
		return err
	}
	for _, w := range m.GetWarnings() {
		x.warn("%s", w)
	}
	x.i.OldUser = m.GetUser()
	if m.GetSource() != "" {
		x.i.Source = m.GetSource()
	}
	if x.i.Username == "" {
		x.i.Username = m.GetUser()
	}
	email := p.Email
	if email == "" {
		if a, err := mail.ParseAddress(m.GetEmail()); err == nil && a.Address == m.GetEmail() {
			email = m.GetEmail()
		}
	}

	// 1. The account.
	x.log("making account %s for %s", x.i.Username, m.GetMainDomain())
	acct, err := s.svc.Accounts.Create(x.ctx, x.c, x.p, accounts.CreateInput{
		Username: x.i.Username, Domain: m.GetMainDomain(), PackageID: p.PackageID, Email: email, Password: string(pass),
	})
	if err != nil {
		return fmt.Errorf("make the account: %w", err)
	}
	x.i.AccountID = acct.ID
	if err := x.waitAccount(acct.ID); err != nil {
		return err
	}
	if a, err := s.db.AccountByID(x.ctx, acct.ID); err != nil || a.Status != store.AccountActive {
		return errNoAccount
	}
	rn := renamer{from: m.GetUser(), to: x.i.Username}
	if root := m.GetMainDocRoot(); root != "" {
		ds, _ := s.db.ListDomains(x.ctx, acct.ID)
		for _, d := range ds {
			if d.Kind == store.DomainPrimary {
				if _, err := s.svc.Domains.Update(x.ctx, x.c, x.p, d.ID, domains.UpdateInput{DocRoot: root, Canonical: d.Canonical}); err != nil {
					x.warn("the main site's folder stays public_html (%s could not be used: %v)", root, err)
				} else {
					x.log("the main site's folder is ~/%s", root)
				}
			}
		}
	}

	// 2. Domains.
	byName := map[string]string{}
	refresh := func() {
		ds, _ := s.db.ListDomains(x.ctx, acct.ID)
		for _, d := range ds {
			byName[d.Name] = d.ID
		}
	}
	refresh()
	for _, d := range m.GetDomains() {
		in := domains.AddInput{Kind: d.GetKind(), Name: d.GetName(), DocRoot: d.GetDocRoot()}
		switch d.GetKind() {
		case "sub":
			in.ParentID = byName[d.GetParent()]
			in.Name = strings.TrimSuffix(d.GetName(), "."+d.GetParent())
		case "alias":
			in.ParentID, in.DocRoot = byName[d.GetParent()], ""
		}
		if _, err := s.svc.Domains.Add(x.ctx, x.c, x.p, acct.ID, in); err != nil {
			x.warn("domain %s (%s) not made: %v", d.GetName(), d.GetKind(), err)
			continue
		}
		x.log("domain %s (%s)", d.GetName(), d.GetKind())
		refresh()
	}

	// 3. Databases, users, grants.
	dbIDs := map[string]string{} // backup name -> ID
	dbNames := map[string]string{}
	for _, db := range m.GetDatabases() {
		name, kept := rn.name(db)
		if !kept {
			x.warn("database %s had no %s_ prefix: it is %s here", db, rn.from, name)
		}
		v, err := s.svc.Databases.CreateDatabase(x.ctx, x.c, x.p, acct.ID, "", name)
		if err != nil {
			x.warn("database %s not made: %v", db, err)
			continue
		}
		dbIDs[db], dbNames[db] = v.ID, v.Name
		x.log("database %s", v.Name)
	}
	privs := agent.MySQLPrivileges()
	for _, u := range m.GetDbUsers() {
		name, _ := rn.name(u.GetName())
		var v databases.User
		if u.GetHash() != "" {
			v, err = s.svc.Databases.ImportUser(x.ctx, x.c, x.p, acct.ID, name, u.GetHash())
		} else {
			v, err = s.svc.Databases.CreateUser(x.ctx, x.c, x.p, acct.ID, "", name, randomPassword())
			if err == nil {
				x.warn("database user %s got a new password: set one in Databases", v.Name)
			}
		}
		if err != nil {
			x.warn("database user %s not made: %v", u.GetName(), err)
			continue
		}
		x.log("database user %s", v.Name)
		for _, g := range u.GetGrants() {
			id, ok := dbIDs[g.GetDatabase()]
			if !ok {
				x.warn("grant of %s on %s: no such database", u.GetName(), g.GetDatabase())
				continue
			}
			var keep []string
			for _, pr := range g.GetPrivileges() {
				if pr == agent.PrivilegeAll || slices.Contains(privs, pr) {
					keep = append(keep, pr)
				} else {
					x.warn("privilege %s of %s on %s is not one XCP gives", pr, u.GetName(), g.GetDatabase())
				}
			}
			if len(keep) == 0 {
				continue
			}
			if _, err := s.svc.Databases.SetGrant(x.ctx, x.c, x.p, v.ID, id, databases.GrantInput{Privileges: keep}); err != nil {
				x.warn("grant of %s on %s not made: %v", v.Name, dbNames[g.GetDatabase()], err)
			}
		}
	}

	// 4. Mail.
	for _, b := range m.GetMailboxes() {
		domID, ok := byName[b.GetDomain()]
		if !ok {
			x.warn("mailbox %s@%s: the domain is not on this account", b.GetLocal(), b.GetDomain())
			continue
		}
		in := mailsvc.MailboxInput{DomainID: domID, Local: b.GetLocal(), QuotaMB: b.GetQuotaMb()}
		if h := b.GetHash(); h != "" {
			in.PasswordHash = cryptScheme(h) + h
		} else {
			in.Password = randomPassword()
		}
		_, err := s.svc.Mail.CreateMailbox(x.ctx, x.c, x.p, acct.ID, in)
		if err != nil && in.QuotaMB != 0 {
			in.QuotaMB = 0 // over the package's limit: its largest
			_, err = s.svc.Mail.CreateMailbox(x.ctx, x.c, x.p, acct.ID, in)
		}
		if err != nil {
			x.warn("mailbox %s@%s not made: %v", b.GetLocal(), b.GetDomain(), err)
			continue
		}
		if in.Password != "" {
			x.warn("mailbox %s@%s got a new password: set one in Email", b.GetLocal(), b.GetDomain())
		}
		x.log("mailbox %s@%s", b.GetLocal(), b.GetDomain())
	}
	for _, f := range m.GetForwarders() {
		domID, ok := byName[f.GetDomain()]
		if !ok {
			x.warn("forwarder %s@%s: the domain is not on this account", f.GetLocal(), f.GetDomain())
			continue
		}
		if _, err := s.svc.Mail.CreateForwarder(x.ctx, x.c, x.p, acct.ID, mailsvc.ForwarderInput{DomainID: domID, Local: f.GetLocal(), To: f.GetTo()}); err != nil {
			x.warn("forwarder %s@%s not made: %v", f.GetLocal(), f.GetDomain(), err)
			continue
		}
		x.log("forwarder %s@%s", f.GetLocal(), f.GetDomain())
	}

	// 5. Cron.
	for _, line := range m.GetCron() {
		schedule, command := splitCron(line)
		command = strings.ReplaceAll(command, "/home/"+rn.from+"/", "/home/"+rn.to+"/")
		if _, err := s.svc.Cron.Create(x.ctx, x.c, x.p, acct.ID, cronjobs.Input{Schedule: schedule, Command: command}); err != nil {
			x.warn("cron job %q not made: %v", line, err)
			continue
		}
		x.log("cron job %s", schedule)
	}

	// 6. Files and data: a job under the account's lock, so that none of
	// the account's own jobs (a site job making a document root) runs
	// while the home is unpacked.
	rp := restorePayload{ImportID: x.i.ID}
	for _, db := range m.GetDatabases() {
		if to, ok := dbNames[db]; ok {
			rp.Databases = append(rp.Databases, [2]string{db, to})
		}
	}
	id, err := s.jobs.Enqueue(x.ctx, JobRestore, rp, jobs.EnqueueOptions{
		AccountID: acct.ID, LockKey: "account:" + acct.ID, MaxAttempts: 1, CreatedBy: j.CreatedBy,
	})
	if err != nil {
		return err
	}
	if err := x.waitJob(id); err != nil {
		return err
	}
	if i, err := store.ImportByID(x.ctx, s.db.R, x.i.ID); err == nil {
		x.i.Log, x.i.Warnings = i.Log, i.Warnings // what the restore job recorded
	}
	return nil
}

type restorePayload struct {
	ImportID  string      `json:"import_id"`
	Databases [][2]string `json:"databases"` // from, to
}

// waitJob waits for a job and reports its failure.
func (x *run) waitJob(id string) error {
	deadline := time.Now().Add(x.s.Wait * 4)
	for {
		j, err := x.s.jobs.Get(x.ctx, id)
		if err != nil {
			return err
		}
		switch j.Status {
		case jobs.StatusSucceeded:
			return nil
		case jobs.StatusFailed, jobs.StatusCanceled:
			return errors.New(j.Error)
		}
		if time.Now().After(deadline) {
			return errors.New("unpacking took too long")
		}
		select {
		case <-x.ctx.Done():
			return x.ctx.Err()
		case <-time.After(x.s.Poll):
		}
	}
}

func (s *Service) restoreJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p restorePayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.ImportID == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	i, err := store.ImportByID(ctx, s.db.R, p.ImportID)
	if err != nil {
		return nil, jobs.Permanent(err)
	}
	x := &run{s: s, ctx: ctx, i: i, r: r}
	x.log("unpacking the home folder")
	if _, err := s.agent.ImportRestoreHome(ctx, &agentv1.ImportHomeRequest{File: i.File, Username: i.Username, Source: i.Source}); err != nil {
		return nil, jobs.Permanent(fmt.Errorf("unpack the home folder: %w", err))
	}
	dbServer := ""
	if a, err := s.db.AccountByUsername(ctx, i.Username); err == nil {
		dbServer = a.DBServerID // the databases are on the account's server
	}
	for _, d := range p.Databases {
		if _, err := s.agent.ImportRestoreDatabase(ctx, &agentv1.ImportDatabaseRequest{File: i.File, Username: i.Username, From: d[0], To: d[1], Source: i.Source, MysqlServer: dbServer}); err != nil {
			x.warn("the data of %s could not be loaded: %v", d[1], err)
			continue
		}
		x.log("loaded %s", d[1])
	}
	return map[string]any{"databases": len(p.Databases)}, nil
}

// cryptScheme is the Dovecot scheme of a crypt hash.
func cryptScheme(h string) string {
	switch {
	case strings.HasPrefix(h, "$6$"):
		return "{SHA512-CRYPT}"
	case strings.HasPrefix(h, "$5$"):
		return "{SHA256-CRYPT}"
	case strings.HasPrefix(h, "$1$"):
		return "{MD5-CRYPT}"
	}
	return "{BLF-CRYPT}"
}

// splitCron splits a crontab line into its schedule and command.
func splitCron(line string) (schedule, command string) {
	f := strings.Fields(line)
	if len(f) > 1 && strings.HasPrefix(f[0], "@") {
		return f[0], strings.TrimSpace(strings.TrimPrefix(line, f[0]))
	}
	if len(f) < 6 {
		return line, ""
	}
	rest := line
	for range 5 {
		rest = strings.TrimLeft(rest, " 	")
		if i := strings.IndexAny(rest, " 	"); i >= 0 {
			rest = rest[i:]
		}
	}
	return strings.Join(f[:5], " "), strings.TrimSpace(rest)
}
