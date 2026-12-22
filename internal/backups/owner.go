package backups

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Own backup destinations and schedules of resellers and customers (RSL-BAK-01,
// RSL-BAK-02, USR-BAK-04, ADR-0093).

// FeatureRemote lets a customer keep their own destinations and schedule.
const FeatureRemote = "backup_remote"

// Bounds of what an owner may keep.
const (
	MaxOwnDestinations = 5
	MaxOwnKeep         = 14
)

// ownerPrefix starts a customer's owner key (a reseller's key is its login ID).
const ownerPrefix = "a:"

// ownerOf says whose destinations and schedule the caller manages: "" for an
// admin (the server's own), a reseller's login ID, or "a:<account>" for a
// customer whose package allows it.
func (s *Service) ownerOf(ctx context.Context, p *auth.Principal) (string, error) {
	if p == nil {
		return "", apperr.ErrForbidden
	}
	switch p.Login.Role {
	case store.RoleAdmin:
		return "", nil
	case store.RoleReseller:
		return p.Login.ID, nil
	case store.RoleUser:
		a, err := s.db.AccountByID(ctx, p.Login.AccountID)
		if err != nil {
			return "", err
		}
		_, features, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID)
		if err != nil {
			return "", err
		}
		if !slices.Contains(features, FeatureBackups) || !slices.Contains(features, FeatureRemote) {
			return "", apperr.ErrForbidden
		}
		return ownerPrefix + a.ID, nil
	}
	return "", apperr.ErrForbidden
}

// destOf loads a destination of the owner; another owner's is not found.
func (s *Service) destOf(ctx context.Context, owner, id string) (*store.BackupDestination, error) {
	d, err := s.db.BackupDestinationByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if d.OwnerID != owner {
		return nil, store.ErrNotFound
	}
	return d, nil
}

// baseName is a destination's name without its owner's prefix.
func baseName(n string) string { return n[strings.LastIndex(n, "/")+1:] }

// scheduleOf is the schedule of an owner ("" is the server's).
func (s *Service) scheduleOf(ctx context.Context, owner string) (Schedule, error) {
	if owner == "" {
		return s.schedule(ctx)
	}
	return s.ownerSchedule(ctx, owner)
}

// storedName and shownName keep the unique name column free of clashes
// between owners: an owner's names are stored behind "<owner>/", which the
// admin's names (letters, digits, spaces and . _ -) cannot contain.
func storedName(owner, name string) string {
	if owner == "" {
		return name
	}
	return owner + "/" + name
}

func shownName(d *store.BackupDestination) string {
	return strings.TrimPrefix(d.Name, d.OwnerID+"/")
}

// publicHost refuses a name or address that is or resolves to this server or a
// private network, so an owner's destination cannot be used to reach what only
// the server may (the agent connects as root).
func (s *Service) publicHost(ctx context.Context, field, hostport string) error {
	if hostport == "" {
		return nil
	}
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	var addrs []net.IP
	if ip := net.ParseIP(host); ip != nil {
		addrs = []net.IP{ip}
	} else {
		lookup := s.lookupIP
		if lookup == nil {
			lookup = func(ctx context.Context, h string) ([]net.IP, error) {
				a, err := net.DefaultResolver.LookupIPAddr(ctx, h)
				out := make([]net.IP, len(a))
				for i := range a {
					out[i] = a[i].IP
				}
				return out, err
			}
		}
		var err error
		if addrs, err = lookup(ctx, host); err != nil || len(addrs) == 0 {
			return badField(field, "unreachable", "this name does not resolve")
		}
	}
	for _, ip := range addrs {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() || cgnat(ip) {
			return badField(field, "format", "this address is on this server or a private network; use a public one")
		}
	}
	return nil
}

func cgnat(ip net.IP) bool {
	_, n, _ := net.ParseCIDR("100.64.0.0/10")
	return n.Contains(ip)
}

// checkOwned applies what only a reseller's or a customer's destination must obey.
func (s *Service) checkOwned(ctx context.Context, kind string, c destConfig) error {
	if kind == agent.RemoteFolder {
		return badField("kind", "format", "sftp, s3, ftp, gdrive or dropbox: a folder on this server is the admin's")
	}
	if err := s.publicHost(ctx, "host", c.Host); err != nil {
		return err
	}
	return s.publicHost(ctx, "endpoint", c.Endpoint)
}

// OwnSchedule is the reseller's or customer's own backup schedule: the same
// fields as the admin's, over the accounts of the owner.
type OwnSchedule = Schedule

func checkSchedule(in Schedule, maxKeep int) error {
	switch {
	case in.Frequency != "daily" && in.Frequency != "weekly" && in.Frequency != "monthly":
		return badField("frequency", validate.CodeFormat, "daily, weekly or monthly")
	case in.Hour < 0 || in.Hour > 23:
		return badField("hour", validate.CodeOutOfRange, "0 to 23")
	case in.Weekday < 0 || in.Weekday > 6:
		return badField("weekday", validate.CodeOutOfRange, "0 (Sunday) to 6")
	case in.Day < 1 || in.Day > 28:
		return badField("day", validate.CodeOutOfRange, "1 to 28, so every month has it")
	case in.Keep < 1 || in.Keep > maxKeep:
		return badField("keep", validate.CodeOutOfRange, fmt.Sprintf("1 to %d", maxKeep))
	case in.RemoteKeep < 0 || in.RemoteKeep > 365:
		return badField("remote_keep", validate.CodeOutOfRange, "0 (as many as kept here) to 365")
	case in.FullEvery != 0 && (in.FullEvery < 2 || in.FullEvery > MaxFullEvery):
		return badField("full_every", validate.CodeOutOfRange, fmt.Sprintf("0 (7) or 2 to %d", MaxFullEvery))
	}
	return nil
}

// OwnerSchedule returns the caller's own schedule (a reseller's or a customer's).
func (s *Service) OwnerSchedule(ctx context.Context, p *auth.Principal) (Schedule, error) {
	owner, err := s.ownerOf(ctx, p)
	if err != nil || owner == "" {
		return Schedule{}, errOrForbidden(err)
	}
	return s.ownerSchedule(ctx, owner)
}

func errOrForbidden(err error) error {
	if err != nil {
		return err
	}
	return apperr.ErrForbidden
}

func (s *Service) ownerSchedule(ctx context.Context, owner string) (Schedule, error) {
	sc := DefaultSchedule
	sc.Keep = 3
	row, err := s.db.OwnerScheduleOf(ctx, owner)
	if errors.Is(err, store.ErrNotFound) {
		return sc, nil
	}
	if err != nil {
		return sc, err
	}
	err = json.Unmarshal([]byte(row.Schedule), &sc)
	return sc, err
}

// SetOwnerSchedule changes the caller's own schedule. Its backups are kept apart
// from the server's: each schedule keeps and prunes only its own.
func (s *Service) SetOwnerSchedule(ctx context.Context, c auth.Client, p *auth.Principal, in Schedule) (Schedule, error) {
	owner, err := s.ownerOf(ctx, p)
	if err != nil || owner == "" {
		return Schedule{}, errOrForbidden(err)
	}
	if err := checkSchedule(in, MaxOwnKeep); err != nil {
		return Schedule{}, err
	}
	if in.DestinationID != "" {
		if _, err := s.destOf(ctx, owner, in.DestinationID); err != nil {
			return Schedule{}, badField("destination_id", validate.CodeFormat, "no such destination")
		}
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return Schedule{}, err
	}
	if err := store.PutOwnerSchedule(ctx, s.db.W, owner, string(raw)); err != nil {
		return Schedule{}, err
	}
	return in, s.audit.Record(ctx, event(c, p, "backup.own_schedule.update", "", owner, map[string]any{
		"enabled": in.Enabled, "frequency": in.Frequency, "hour": in.Hour, "keep": in.Keep, "destination_id": in.DestinationID,
	}))
}

// accountsOf lists the accounts an owner's schedule backs up: a reseller's
// customers, or the one account of a customer's key.
func (s *Service) accountsOf(ctx context.Context, owner string) ([]store.Account, error) {
	if id, ok := strings.CutPrefix(owner, ownerPrefix); ok {
		a, err := s.db.AccountByID(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return []store.Account{*a}, nil
	}
	return s.db.ListAccounts(ctx, store.AccountFilter{OwnerID: owner})
}

// ownerDue lists the owners whose schedule starts now and has not started this hour.
func (s *Service) ownerDue(ctx context.Context, now time.Time) ([]string, map[string]Schedule, string, error) {
	rows, err := s.db.OwnerSchedules(ctx)
	if err != nil {
		return nil, nil, "", err
	}
	slot := now.Format("2006-01-02T15")
	var due []string
	scs := map[string]Schedule{}
	for _, r := range rows {
		var sc Schedule
		if err := json.Unmarshal([]byte(r.Schedule), &sc); err != nil || !sc.Due(now) || r.LastRun == slot {
			continue
		}
		due = append(due, r.OwnerID)
		scs[r.OwnerID] = sc
	}
	return due, scs, slot, nil
}

// SetResolver replaces how destination host names are resolved (tests).
func (s *Service) SetResolver(f func(ctx context.Context, host string) ([]net.IP, error)) {
	s.lookupIP = f
}
