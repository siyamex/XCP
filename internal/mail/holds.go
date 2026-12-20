package mail

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Automatic holds (ADM-MAIL-04).
const (
	settingHold  = "mail.hold"
	JobHoldCheck = "mail.holdcheck"
	// HoldSchedule is how often the panel looks for accounts to hold.
	HoldSchedule = "*/10 * * * *"
)

// HoldSettings decide when an account's outgoing mail is held by itself:
// when, in the last hour, at least Min recipients were tried and Percent
// of them or more bounced or were deferred. Percent 0 is off.
type HoldSettings struct {
	Percent int `json:"percent"` // 0 (off), or 10 to 100
	Min     int `json:"min"`     // 5 to 100000
}

// DefaultHold is the setting of a new server.
var DefaultHold = HoldSettings{Percent: 60, Min: 30}

// Hold is a held account as the admin sees it.
type Hold struct {
	AccountID string    `json:"account_id"`
	Account   string    `json:"account"`
	Reason    string    `json:"reason"`
	Auto      bool      `json:"auto"` // the panel held it
	HeldAt    time.Time `json:"held_at"`
}

func admin(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return apperr.ErrForbidden
	}
	return nil
}

// HoldSettings returns the automatic hold settings.
func (s *Service) HoldSettings(ctx context.Context) (HoldSettings, error) {
	h := DefaultHold
	err := s.db.GetSetting(ctx, settingHold, &h)
	if errors.Is(err, store.ErrNotFound) {
		err = nil
	}
	return h, err
}

// SetHoldSettings changes them (admins).
func (s *Service) SetHoldSettings(ctx context.Context, c auth.Client, p *auth.Principal, h HoldSettings) (HoldSettings, error) {
	if err := admin(p); err != nil {
		return HoldSettings{}, err
	}
	if h.Percent != 0 && (h.Percent < 10 || h.Percent > 100) {
		return HoldSettings{}, badField("percent", validate.CodeOutOfRange, "the share is 0 (off) or 10 to 100")
	}
	if h.Min < 5 || h.Min > 100000 {
		return HoldSettings{}, badField("min", validate.CodeOutOfRange, "at least 5 recipients")
	}
	if err := s.db.SetSetting(ctx, settingHold, h); err != nil {
		return HoldSettings{}, err
	}
	return h, s.audit.Record(ctx, event(c, p, "mail.hold.settings", "", "server", "mail", map[string]any{"percent": h.Percent, "min": h.Min}))
}

// Holds lists the held accounts (admins).
func (s *Service) Holds(ctx context.Context, p *auth.Principal) ([]Hold, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	list, err := s.db.MailHolds(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Hold, 0, len(list))
	for _, h := range list {
		out = append(out, Hold{AccountID: h.AccountID, Account: h.Username, Reason: h.Reason, Auto: h.HeldBy == store.HeldAuto, HeldAt: h.HeldAt})
	}
	return out, nil
}

// SetHold holds an account's outgoing mail by hand (admins), or releases
// it. Held mail is deferred, so the senders' programs try again later.
func (s *Service) SetHold(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, held bool, reason string) error {
	if err := admin(p); err != nil {
		return err
	}
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil {
		return err
	}
	reason = strings.TrimSpace(reason)
	if len(reason) > 300 {
		return badField("reason", validate.CodeTooLong, "the reason can have 300 characters")
	}
	if reason == "" {
		reason = "held by the administrator"
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		action := "mail.hold"
		if held {
			if _, err := store.SetMailHold(ctx, tx, store.MailHold{AccountID: a.ID, Reason: reason, HeldBy: p.Login.ID, HeldAt: time.Now()}); err != nil {
				return err
			}
		} else {
			action = "mail.release"
			if _, err := store.DeleteMailHold(ctx, tx, a.ID); err != nil {
				return err
			}
		}
		if a.NodeID != "" { // a node reads holds from the mail it is given, not from this database (ADR-0160)
			if _, err := s.EnqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
				return err
			}
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, action, a.ID, "account", a.ID, map[string]any{"reason": reason}))
	})
}

// HeldReason returns why an account's outgoing mail is held ("" if it is not).
func (s *Service) HeldReason(ctx context.Context, accountID string) (string, error) {
	h, found, err := s.db.MailHoldOf(ctx, accountID)
	if !found {
		return "", err
	}
	return h.Reason, nil
}

// CheckHolds holds the accounts whose outgoing mail of the last hour failed
// too often, by the hold settings, and returns their usernames.
func (s *Service) CheckHolds(ctx context.Context) ([]string, error) {
	set, err := s.HoldSettings(ctx)
	if err != nil || set.Percent == 0 {
		return nil, err
	}
	results, err := s.db.OutgoingResults(ctx, time.Now().Add(-time.Hour))
	if err != nil {
		return nil, err
	}
	owners, err := store.DomainAccounts(ctx, s.db.R)
	if err != nil {
		return nil, err
	}
	type sums struct{ total, failed int }
	by := map[string]*sums{}
	for _, r := range results {
		acct := owners[r.Domain]
		if acct == "" {
			continue
		}
		if by[acct] == nil {
			by[acct] = &sums{}
		}
		by[acct].total += r.Total
		by[acct].failed += r.Failed
	}
	var held []string
	for acct, c := range by {
		if c.total < set.Min || c.failed*100 < set.Percent*c.total {
			continue
		}
		a, err := s.db.AccountByID(ctx, acct)
		if err != nil {
			return held, err
		}
		reason := fmt.Sprintf("%d of %d recipients in an hour bounced or were deferred", c.failed, c.total)
		err = s.db.Tx(ctx, func(tx *sql.Tx) error {
			added, err := store.SetMailHold(ctx, tx, store.MailHold{AccountID: acct, Reason: reason, HeldBy: store.HeldAuto, HeldAt: time.Now()})
			if err != nil || !added {
				return err
			}
			held = append(held, a.Username)
			if a.NodeID != "" {
				if _, err := s.EnqueueApply(ctx, tx, "system", a.ID); err != nil {
					return err
				}
			}
			return s.audit.RecordTx(ctx, tx, audit.Event{
				Action: "mail.hold", Result: audit.ResultOK, Role: "system", TargetType: "account", TargetID: acct, AccountID: acct,
				Details: map[string]any{"reason": reason, "auto": true},
			})
		})
		if err != nil {
			return held, err
		}
	}
	return held, nil
}

func (s *Service) holdCheckJob(ctx context.Context, _ *jobs.Job, r jobs.Reporter) (any, error) {
	held, err := s.CheckHolds(ctx)
	if len(held) > 0 {
		r.Logf("held the outgoing mail of %s", strings.Join(held, ", "))
	}
	return map[string]any{"held": held}, err
}
