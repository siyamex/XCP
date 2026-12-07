package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

// Repair of mailbox permissions (ADM-MAIL-10, ADR-0086).

// JobRepairPermissions repairs the permissions of the mail of one account, or of all.
const JobRepairPermissions = "mail.repair_permissions"

type repairPayload struct {
	AccountID string `json:"account_id"` // "": every account
}

// RepairPermissions queues a repair of the owner and modes of an account's mail
// files, or of every account's (accountID ""). Admins only. Mail written by
// restores, imports and file managers as the wrong user is the usual cause
// of "permission denied" in Dovecot's log.
func (s *Service) RepairPermissions(ctx context.Context, c auth.Client, p *auth.Principal, accountID string) (string, error) {
	if err := admin(p); err != nil {
		return "", err
	}
	opts := jobs.EnqueueOptions{MaxAttempts: 1, CreatedBy: p.Login.ID, LockKey: "mail:repair"}
	name := "all accounts"
	if accountID != "" {
		a, err := s.db.AccountByID(ctx, accountID)
		if err != nil {
			return "", err
		}
		name = a.Username
		opts.AccountID, opts.LockKey = a.ID, "account:"+a.ID
	}
	id, err := s.jobs.Enqueue(ctx, JobRepairPermissions, repairPayload{AccountID: accountID}, opts)
	if err != nil {
		return "", err
	}
	return id, s.audit.Record(ctx, audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: "mail.repair_permissions", Result: audit.ResultOK,
		TargetType: "mail", TargetID: id, AccountID: accountID, Details: map[string]any{"accounts": name},
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	})
}

// RepairResult is the result of the job.
type RepairResult struct {
	Accounts int64 `json:"accounts"`
	Checked  int64 `json:"checked"`
	Fixed    int64 `json:"fixed"`
	Skipped  int64 `json:"skipped"`
	Failed   int64 `json:"failed"` // accounts that could not be repaired
}

func (s *Service) repairJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	var p repairPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil {
		return nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	var list []store.Account
	if p.AccountID != "" {
		a, err := s.db.AccountByID(ctx, p.AccountID)
		if errors.Is(err, store.ErrNotFound) {
			return map[string]string{"skipped": "account removed"}, nil
		}
		if err != nil {
			return nil, err
		}
		list = []store.Account{*a}
	} else {
		var err error
		if list, err = s.db.ListAccounts(ctx, store.AccountFilter{OwnerID: "*"}); err != nil {
			return nil, err
		}
	}
	var res RepairResult
	for _, a := range list {
		if a.Status == store.AccountCreating || a.Status == store.AccountTerminating {
			continue
		}
		out, err := s.agent.MailRepairPermissions(ctx, &agentv1.MailRepairPermissionsRequest{Username: a.Username, Uid: uint32(a.UID)}) //nolint:gosec // G115: a UID
		if err != nil {
			if status.Code(err) == codes.NotFound {
				return nil, jobs.Permanent(apperr.NewConflict("not_installed", status.Convert(err).Message()))
			}
			res.Failed++
			r.Logf("%s: %v", a.Username, err)
			continue
		}
		res.Accounts++
		res.Checked += out.GetChecked()
		res.Fixed += out.GetFixed()
		res.Skipped += out.GetSkipped()
		if out.GetFixed() > 0 {
			r.Logf("%s: fixed %d of %d", a.Username, out.GetFixed(), out.GetChecked())
		}
	}
	return res, nil
}
