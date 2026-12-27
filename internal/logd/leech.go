package logd

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/messages"
	"github.com/siyamex/XCP/internal/store"
)

// Leech protection (USR-WEB-11, ADR-0196): the access logs say who signed in
// to a protected folder from where. A user seen from more addresses than
// the folder allows within agent.LeechWindow is locked.

// jobSiteApply is domains.JobSiteApply (domains imports this package).
const jobSiteApply = "site.apply"

// Login is a request that passed a folder's password.
type Login struct {
	Host, User, Path string
	IP               netip.Addr
	At               time.Time
}

// ParseLogin reads a vhost_combined line with a signed-in user and a status
// below 400:
//
//	example.com:443 192.0.2.1 - bob [02/Nov/2026:10:00:00 +0500] "GET /members/ HTTP/1.1" 200 510 "-" "agent"
func ParseLogin(line []byte) (Login, bool) {
	f := bytes.SplitN(line, []byte(" "), 5)
	if len(f) < 5 || string(f[3]) == "-" {
		return Login{}, false
	}
	host := f[0]
	if i := bytes.LastIndexByte(host, ':'); i > 0 {
		host = host[:i]
	}
	ip, err := netip.ParseAddr(string(f[1]))
	if err != nil {
		return Login{}, false
	}
	rest := f[4]
	end := bytes.IndexByte(rest, ']')
	if len(rest) == 0 || rest[0] != '[' || end < 0 {
		return Login{}, false
	}
	at, err := time.Parse("02/Jan/2006:15:04:05 -0700", string(rest[1:end]))
	if err != nil {
		return Login{}, false
	}
	req, after, ok := bytes.Cut(bytes.TrimPrefix(rest[end+1:], []byte(` "`)), []byte(`" `))
	if !ok {
		return Login{}, false
	}
	parts := strings.Fields(string(req))
	st := bytes.Fields(after)
	if len(parts) < 2 || len(st) < 1 || len(st[0]) != 3 || st[0][0] < '1' || st[0][0] > '3' {
		return Login{}, false
	}
	p, err := url.PathUnescape(strings.SplitN(parts[1], "?", 2)[0])
	if err != nil {
		return Login{}, false
	}
	user, err := url.PathUnescape(string(f[3])) // Apache escapes odd bytes
	if err != nil {
		return Login{}, false
	}
	return Login{Host: strings.ToLower(string(host)), User: user, Path: p, IP: ip, At: at}, true
}

// folderOf is the protected folder with leech protection that a path is in
// (the deepest), and its index; -1 when none.
func folderOf(o agent.WebOptions, p string) int {
	best := -1
	for i, d := range o.ProtectedDirs {
		if d.MaxIPs > 0 && (p == d.Path || strings.HasPrefix(p, d.Path+"/")) && (best < 0 || len(d.Path) > len(o.ProtectedDirs[best].Path)) {
			best = i
		}
	}
	return best
}

// leech records the logins and locks the users over their folder's limit.
func (in *Ingester) leech(ctx context.Context, logins []Login, now time.Time) error {
	byHost := map[string][]Login{}
	for _, l := range logins {
		byHost[l.Host] = append(byHost[l.Host], l)
	}
	for host, ls := range byHost {
		d, err := in.DB.DomainByName(ctx, host)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if err := in.DB.Tx(ctx, func(tx *sql.Tx) error { return in.leechDomain(ctx, tx, d, ls) }); err != nil {
			return fmt.Errorf("%s: %w", host, err)
		}
	}
	return store.ForgetLeechLogins(ctx, in.DB.W, now.Add(-agent.LeechWindow))
}

func (in *Ingester) leechDomain(ctx context.Context, tx *sql.Tx, d *store.Domain, ls []Login) error {
	raw, err := store.DomainWebTx(ctx, tx, d.ID)
	if err != nil || raw == "" {
		return err
	}
	var o agent.WebOptions
	if err := json.Unmarshal([]byte(raw), &o); err != nil {
		return nil //nolint:nilerr // settings the panel cannot read are not this check's to fix
	}
	var locked []string
	for _, l := range ls {
		i := folderOf(o, l.Path)
		if i < 0 {
			continue
		}
		pd := &o.ProtectedDirs[i]
		u := -1
		for j := range pd.Users {
			if pd.Users[j].Name == l.User && !pd.Users[j].Locked {
				u = j
			}
		}
		if u < 0 {
			continue
		}
		n, err := store.LeechLogin(ctx, tx, d.ID, pd.Path, l.User, l.IP.String(), l.At, l.At.Add(-agent.LeechWindow))
		if err != nil {
			return err
		}
		if n <= pd.MaxIPs {
			continue
		}
		pd.Users[u].Locked = true
		if err := store.ForgetLeechUser(ctx, tx, d.ID, pd.Path, l.User); err != nil {
			return err
		}
		locked = append(locked, pd.Path+" "+l.User)
		if in.Audit != nil {
			if err := in.Audit.RecordTx(ctx, tx, audit.Event{
				Action: "domain.leech_locked", Result: audit.ResultOK, Role: "system", AccountID: d.AccountID, TargetType: "domain", TargetID: d.ID,
				Details: map[string]any{"domain": d.Name, "folder": pd.Path, "user": l.User, "addresses": n},
			}); err != nil {
				return err
			}
		}
		if in.Queue != nil {
			if _, err := in.Queue.EnqueueTx(ctx, tx, messages.JobNotice, messages.NoticeJob(d.AccountID, messages.NoticeLeechLocked, map[string]string{
				"name": d.Name, "folder": pd.Path, "user": l.User, "addresses": fmt.Sprint(n), "hours": fmt.Sprint(int(agent.LeechWindow.Hours())),
			}), jobs.EnqueueOptions{AccountID: d.AccountID, MaxAttempts: 3}); err != nil {
				return err
			}
		}
	}
	if len(locked) == 0 {
		return nil
	}
	enc, err := json.Marshal(o)
	if err != nil {
		return err
	}
	if err := store.SetDomainWeb(ctx, tx, d.ID, string(enc), time.Now().UTC()); err != nil {
		return err
	}
	in.Log.Info("leech protection locked", "domain", d.Name, "users", locked)
	if in.Queue == nil {
		return nil
	}
	_, err = in.Queue.EnqueueTx(ctx, tx, jobSiteApply, map[string]string{"account_id": d.AccountID}, jobs.EnqueueOptions{
		AccountID: d.AccountID, LockKey: "account:" + d.AccountID, MaxAttempts: 3, CreatedBy: "xcp-logd",
	})
	return err
}
