package accounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Converting an addon domain into an account of its own (ADM-ACC-17, ADR-0096).

// JobConvert copies a converted domain's files and mail into its new account.
const JobConvert = "account.convert"

// ConvertInput is the new account's details.
type ConvertInput struct {
	Username  string `json:"username"`
	PackageID string `json:"package_id"`
	Email     string `json:"email"`
	Password  string `json:"password"`
	// RemoveOriginals deletes the domain's folders and mail from the old account
	// once they have been copied; otherwise they stay there for the owner to remove.
	RemoveOriginals bool `json:"remove_originals"`
}

// treeMove is one folder to copy from the old account's home to the new one's.
type treeMove struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type convertPayload struct {
	FromID          string     `json:"from_id"`
	ToID            string     `json:"to_id"`
	Moves           []treeMove `json:"moves"`
	RemoveOriginals bool       `json:"remove_originals"`
}

// within reports whether p is root or below it.
func within(p, root string) bool { return p == root || strings.HasPrefix(p, root+"/") }

// planConvert decides where the converted domain's folders go in the new home
// and refuses a layout in which that would take what belongs to something else.
func planConvert(family, others []store.Domain, d store.Domain) (docroots map[string]string, moves []treeMove, err error) {
	docroots = map[string]string{}
	clash := func(root string) error {
		for _, o := range others {
			if o.DocRoot != "" && within(o.DocRoot, root) {
				return apperr.NewConflict("shared_folder", "the folder "+root+" is also used by "+o.Name+": give the domain a folder of its own first")
			}
		}
		return nil
	}
	if d.DocRoot == "" || strings.HasPrefix(d.DocRoot, ".") || within(d.DocRoot, "mail") {
		return nil, nil, apperr.NewConflict("shared_folder", "the domain's folder cannot be copied")
	}
	if err := clash(d.DocRoot); err != nil {
		return nil, nil, err
	}
	docroots[d.ID] = "public_html"
	moves = append(moves, treeMove{From: d.DocRoot, To: "public_html"})
	for _, c := range family {
		if c.ID == d.ID || c.DocRoot == "" {
			continue
		}
		if within(c.DocRoot, d.DocRoot) {
			docroots[c.ID] = "public_html" + strings.TrimPrefix(c.DocRoot, d.DocRoot)
			continue
		}
		if strings.HasPrefix(c.DocRoot, ".") || within(c.DocRoot, "mail") {
			return nil, nil, apperr.NewConflict("shared_folder", "the folder of "+c.Name+" cannot be copied")
		}
		if err := clash(c.DocRoot); err != nil {
			return nil, nil, err
		}
		docroots[c.ID] = c.DocRoot
		moves = append(moves, treeMove{From: c.DocRoot, To: c.DocRoot})
	}
	for _, c := range family {
		if !strings.HasPrefix(c.Name, "*.") {
			moves = append(moves, treeMove{From: "mail/" + c.Name, To: "mail/" + c.Name})
		}
	}
	return docroots, moves, nil
}

// ConvertDomain makes an account of its own of an addon domain: the new account
// gets the domain (as its primary domain, with the subdomains and aliases under
// it), its DNS zone, its mailboxes and its settings, and a job copies the domain's
// files and mail into it. Databases, FTP and cron jobs stay with the old account.
func (s *Service) ConvertDomain(ctx context.Context, c auth.Client, p *auth.Principal, domainID string, in ConvertInput) (Account, error) {
	if err := s.allowed(ctx, p, store.PrivCreate); err != nil {
		return Account{}, err
	}
	own, err := scope(p)
	if err != nil {
		return Account{}, err
	}
	d, err := s.db.DomainByID(ctx, domainID)
	if err != nil {
		return Account{}, err
	}
	from, err := s.account(ctx, p, d.AccountID)
	if err != nil {
		return Account{}, err
	}
	if from.OwnerID != own {
		return Account{}, store.ErrNotFound
	}
	if d.Kind != store.DomainAddon {
		return Account{}, apperr.NewConflict("not_addon", "only an addon domain can become an account of its own")
	}
	if from.Status != store.AccountActive && from.Status != store.AccountSuspended {
		return Account{}, apperr.NewConflict("bad_status", "not possible while the account is "+from.Status)
	}
	username := strings.ToLower(strings.TrimSpace(in.Username))
	if err := fieldErr(validate.Username(username), "username"); err != nil {
		return Account{}, err
	}
	email := ""
	if strings.TrimSpace(in.Email) != "" {
		if email, err = validate.Email(in.Email); err != nil {
			return Account{}, fieldErr(err, "email")
		}
	}
	pk, err := s.plans.GetPackage(ctx, p, in.PackageID)
	if errors.Is(err, store.ErrNotFound) {
		return Account{}, &validate.Error{Field: "package_id", Code: validate.CodeFormat, Message: "no such package"}
	} else if err != nil {
		return Account{}, err
	}
	if err := s.checkQuota(ctx, own, in.PackageID, ""); err != nil {
		return Account{}, err
	}
	ds, err := s.db.ListDomains(ctx, from.ID)
	if err != nil {
		return Account{}, err
	}
	var family, others []store.Domain
	for _, x := range ds {
		if x.ID == d.ID || x.ParentID == d.ID {
			family = append(family, x)
		} else {
			others = append(others, x)
		}
	}
	for _, x := range family {
		// The files move, but an app's database, cron job and record would stay with this account (ADR-0188).
		if n, err := store.DomainAppInstalls(ctx, s.db.R, x.ID); err != nil {
			return Account{}, err
		} else if n > 0 {
			return Account{}, apperr.NewConflict("has_apps", "remove the apps installed on "+x.Name+" first (Installer page)")
		}
	}
	docroots, moves, err := planConvert(family, others, *d)
	if err != nil {
		return Account{}, err
	}
	if err := s.pre(ctx, c, p, "account.create", map[string]any{
		"username": username, "domain": d.Name, "email": email, "package_id": in.PackageID, "package": pk.Name, "owner_id": own, "converted_from": from.Username,
	}); err != nil {
		return Account{}, err
	}
	hash, err := s.auth.HashPassword(ctx, in.Password)
	if err != nil {
		return Account{}, err
	}
	a := &store.Account{
		ID: ids.New(), Username: username, OwnerID: own, PackageID: in.PackageID,
		PrimaryDomain: d.Name, Email: email, PHPVersion: from.PHPVersion, Status: store.AccountCreating, DBServerID: s.defaultDBServer(ctx),
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		taken, err := store.UsernameTaken(ctx, tx, username)
		if err != nil {
			return err
		}
		if taken {
			return apperr.NewConflict("username_taken", "this username is already used by an account or a login")
		}
		if a.UID, err = store.NextAccountUID(ctx, tx); err != nil {
			return err
		}
		if err := store.InsertAccount(ctx, tx, a); errors.Is(err, store.ErrConflict) {
			return apperr.NewConflict("domain_taken", "another account already uses this domain")
		} else if err != nil {
			return err
		}
		moved := make([]string, 0, len(family))
		for _, x := range family {
			kind, parent := x.Kind, x.ParentID
			if x.ID == d.ID {
				kind, parent = store.DomainPrimary, ""
			}
			if err := store.MoveDomain(ctx, tx, x.ID, a.ID, kind, parent, docroots[x.ID]); err != nil {
				return err
			}
			moved = append(moved, x.ID)
		}
		if err := store.MoveZones(ctx, tx, a.ID, moved); err != nil {
			return err
		}
		login := &store.Login{
			ID: ids.New(), Username: username, Role: store.RoleUser, PasswordHash: hash,
			Email: email, AccountID: a.ID, OwnerID: p.Login.ID,
		}
		if err := store.CreateLogin(ctx, tx, login); err != nil {
			return err
		}
		// In this order, one after the other under the old account's lock: the old account lets go of the
		// domain (its websites and mail), the new one takes it, then the files are copied. The mail
		// server refuses a domain that two accounts have.
		if _, err = s.enqueue(ctx, tx, p, JobApply, from.ID); err != nil {
			return err
		}
		lock := "account:" + from.ID
		if jobID, err = s.jobs.EnqueueTx(ctx, tx, JobApply, jobPayload{AccountID: a.ID},
			jobs.EnqueueOptions{AccountID: a.ID, LockKey: lock, MaxAttempts: 3, CreatedBy: p.Login.ID}); err != nil {
			return err
		}
		if _, err = s.jobs.EnqueueTx(ctx, tx, JobConvert, convertPayload{FromID: from.ID, ToID: a.ID, Moves: moves, RemoveOriginals: in.RemoveOriginals},
			jobs.EnqueueOptions{AccountID: a.ID, LockKey: lock, MaxAttempts: 5, CreatedBy: p.Login.ID}); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "account.convert", a.ID, map[string]any{
			"username": username, "domain": d.Name, "from": from.Username, "from_id": from.ID, "package_id": in.PackageID, "uid": a.UID,
			"domains": len(family), "remove_originals": in.RemoveOriginals,
		}))
	})
	if err != nil {
		return Account{}, err
	}
	s.post(ctx, p, "account.create", map[string]any{"id": a.ID, "username": username, "domain": d.Name, "email": email, "package_id": in.PackageID, "owner_id": own, "uid": a.UID, "converted_from": from.Username})
	v := s.view(ctx, a)
	v.JobID = jobID
	return v, nil
}

func (s *Service) convertJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p convertPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.FromID == "" || p.ToID == "" {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	to, err := s.db.AccountByID(ctx, p.ToID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, jobs.Permanent(err)
	}
	if err != nil {
		return nil, err
	}
	from, err := s.db.AccountByID(ctx, p.FromID)
	if errors.Is(err, store.ErrNotFound) {
		return map[string]string{"skipped": "the old account is gone"}, nil
	}
	if err != nil {
		return nil, err
	}
	if to.Status != store.AccountActive {
		// Its apply job ran before this one (same lock) and did not succeed: there is nothing to copy into.
		return nil, jobs.Permanent(fmt.Errorf("the new account is %s, not ready for its files", to.Status))
	}
	var files, bytes int64
	for i, m := range p.Moves {
		res, err := s.agent.AccountTreeCopy(ctx, &agentv1.AccountTreeCopyRequest{
			FromUsername: from.Username, ToUsername: to.Username, ToUid: uint32(to.UID), //nolint:gosec // G115: UID is 10000..59999 by schema
			FromPath: m.From, ToPath: m.To,
		})
		if err != nil {
			return nil, permanentIfRefused(fmt.Errorf("copy %s: %w", m.From, err))
		}
		files += res.GetFiles()
		bytes += res.GetBytes()
		r.Logf("copied %s: %d files, %d bytes, %d links skipped", m.From, res.GetFiles(), res.GetBytes(), res.GetSkipped())
		r.Progress(10 + 80*(i+1)/len(p.Moves))
	}
	if p.RemoveOriginals {
		for _, m := range p.Moves {
			if _, err := s.agent.AccountTreeRemove(ctx, &agentv1.AccountTreeRemoveRequest{Username: from.Username, Path: m.From}); err != nil {
				return nil, permanentIfRefused(fmt.Errorf("remove %s: %w", m.From, err))
			}
		}
	}
	paths := make([]string, len(p.Moves))
	for i, m := range p.Moves {
		paths[i] = m.From
	}
	return map[string]any{"files": files, "bytes": bytes, "copied": paths, "removed_originals": p.RemoveOriginals}, nil
}
