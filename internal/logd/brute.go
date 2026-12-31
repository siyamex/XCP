package logd

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/fwcfg"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

// BruteUnits are the journal units whose failed logins xcp-logd counts
// (ADR-0017). Postfix's is read for bandwidth too (Ingester.Unit).
var BruteUnits = []string{"ssh.service", "sshd.service", "dovecot.service", "pure-ftpd.service"} // sshd: RHEL's name

// Failure is one refused login.
type Failure struct {
	IP     netip.Addr
	Source string // ssh, mail, ftp or panel
	At     time.Time
}

var (
	sshFailures = []*regexp.Regexp{
		regexp.MustCompile(`^Failed (?:password|publickey|keyboard-interactive/pam) for (?:invalid user )?\S+ from (\S+) port \d+`),
		regexp.MustCompile(`^Invalid user \S* from (\S+) port \d+`),
		regexp.MustCompile(`^Disconnecting authenticating user \S+ (\S+) port \d+: Too many authentication failures`),
	}
	postfixFailure = regexp.MustCompile(`^warning: \S+\[(\S+)\]: SASL \S+ authentication failed`)
	dovecotFailure = regexp.MustCompile(`auth failed, \d+ attempts? in \d+ secs\).*?rip=([0-9a-fA-F:.]+)`)
	ftpFailure     = regexp.MustCompile(`^\([^@)]*@([0-9a-fA-F:.]+)\) \[WARNING\] Authentication failed for user`)
)

// ParseFailure recognises a refused login in a journal message of a unit.
// The time is the caller's.
func ParseFailure(unit, msg string) (Failure, bool) {
	var res []*regexp.Regexp
	source := ""
	switch {
	case unit == "ssh.service" || unit == "sshd.service":
		res, source = sshFailures, store.BanSSH
	case strings.HasPrefix(unit, "postfix"):
		res, source = []*regexp.Regexp{postfixFailure}, store.BanMail
	case unit == "dovecot.service":
		res, source = []*regexp.Regexp{dovecotFailure}, store.BanMail
	case unit == "pure-ftpd.service":
		res, source = []*regexp.Regexp{ftpFailure}, store.BanFTP
	default:
		return Failure{}, false
	}
	for _, re := range res {
		if m := re.FindStringSubmatch(msg); m != nil {
			ip, err := netip.ParseAddr(m[1])
			if err != nil {
				return Failure{}, false
			}
			return Failure{IP: ip.Unmap(), Source: source}, true
		}
	}
	return Failure{}, false
}

// Detector counts failures per address in a sliding window.
type Detector struct {
	hits map[netip.Addr][]time.Time
}

const maxTracked = 100000

// Add records a failure and reports whether the address reached the
// threshold within the window; its count then starts again.
func (d *Detector) Add(ip netip.Addr, at time.Time, threshold int, window time.Duration) bool {
	if d.hits == nil || len(d.hits) > maxTracked {
		d.hits = map[netip.Addr][]time.Time{}
	}
	list := d.hits[ip]
	cut := 0
	for cut < len(list) && at.Sub(list[cut]) > window {
		cut++
	}
	list = append(slices.Clone(list[cut:]), at)
	if len(list) >= threshold {
		delete(d.hits, ip)
		return true
	}
	d.hits[ip] = list
	return false
}

// bruteForce bans the addresses that failed too often on this server.
func (in *Ingester) bruteForce(ctx context.Context, fails []Failure) {
	if in.brute == nil {
		in.brute = &Brute{DB: in.DB, Queue: in.Queue, Audit: in.Audit, Log: in.Log}
	}
	in.brute.Consider(ctx, fails)
}

// Brute bans the addresses that failed to log in too often (ADR-0017): xcp-logd for this server's logins, the node traffic job for the nodes'
// (ADR-0166). A ban is the panel's, so it holds on this server and on every node. It keeps the count of each address between calls.
type Brute struct {
	DB    *store.DB
	Queue *jobs.Queue     // for queueing the firewall; nil: no bans
	Audit *audit.Recorder // optional
	Log   *slog.Logger
	det   Detector
}

// cloudflare is https://www.cloudflare.com/ips-v4 and /ips-v6 (2026-12-31): a site or panel behind it is seen from these addresses, so a ban
// would shut out everybody at once.
// shortcut: a fixed list, fetch it when Cloudflare adds a network
var cloudflare = []string{
	"173.245.48.0/20", "103.21.244.0/22", "103.22.200.0/22", "103.31.4.0/22", "141.101.64.0/18", "108.162.192.0/18", "190.93.240.0/20",
	"188.114.96.0/20", "197.234.240.0/22", "198.41.128.0/17", "162.158.0.0/15", "104.16.0.0/13", "104.24.0.0/14", "172.64.0.0/13", "131.0.72.0/22",
	"2400:cb00::/32", "2606:4700::/32", "2803:f800::/32", "2405:b500::/32", "2405:8100::/32", "2a06:98c0::/29", "2c0f:f248::/32",
}

// adminSeen is how long an address an admin signed in to the panel from is never banned by itself.
const adminSeen = 30 * 24 * time.Hour

// Consider counts the failures and bans the addresses that crossed the threshold, whether the rest of the firewall is on or not (ADR-0268).
// Allowed and loopback addresses, Cloudflare's, and those an admin signed in from lately are never banned.
func (in *Brute) Consider(ctx context.Context, fails []Failure) {
	if len(fails) == 0 || in.Queue == nil {
		return
	}
	cfg, err := fwcfg.Load(ctx, in.DB, 0)
	if err != nil {
		in.Log.Warn("read the firewall settings", "err", err)
		return
	}
	if !cfg.Brute.Enabled {
		return
	}
	window := time.Duration(cfg.Brute.WindowMinutes) * time.Minute
	allow := append(fwcfg.Cidrs(cfg.Allow), cloudflare...)
	banned := false
	for _, f := range fails {
		if !slices.Contains(cfg.Brute.Sources, f.Source) || f.IP.IsLoopback() || f.IP.IsUnspecified() || fwcfg.Contains(allow, f.IP) {
			continue
		}
		if !in.det.Add(f.IP, f.At, cfg.Brute.Threshold, window) {
			continue
		}
		ok, err := in.ban(ctx, cfg, f)
		if err != nil {
			in.Log.Warn("ban an address", "ip", f.IP, "err", err)
		}
		banned = banned || ok
	}
	if banned {
		if _, err := fwcfg.EnqueueApply(ctx, in.Queue, "xcp-logd"); err != nil {
			in.Log.Warn("queue the firewall", "err", err)
		}
	}
}

// ban records a ban of an address that has none in force. Repeat
// offenders are banned for good.
func (in *Brute) ban(ctx context.Context, cfg fwcfg.Config, f Failure) (bool, error) {
	now := time.Now().UTC()
	if active, err := store.IsBanned(ctx, in.DB.R, f.IP.String(), now); err != nil || active {
		return false, err
	}
	if admin, err := store.AdminSignedInFrom(ctx, in.DB.R, f.IP.String(), now.Add(-adminSeen)); err != nil || admin {
		return false, err
	}
	prev, err := store.CountBans(ctx, in.DB.R, f.IP.String())
	if err != nil {
		return false, err
	}
	b := &store.FWBan{ID: ids.New(), IP: f.IP.String(), Source: f.Source, CreatedAt: now}
	b.Reason = fmt.Sprintf("%d failed logins (%s) within %d minutes", cfg.Brute.Threshold, f.Source, cfg.Brute.WindowMinutes)
	if cfg.Brute.PermanentAfter == 0 || prev < cfg.Brute.PermanentAfter {
		t := now.Add(time.Duration(cfg.Brute.BanMinutes) * time.Minute)
		b.ExpiresAt = &t
	} else {
		b.Reason += fmt.Sprintf("; banned %d times before", prev)
	}
	if err := store.InsertBan(ctx, in.DB.W, b); err != nil {
		return false, err
	}
	if in.Audit != nil {
		_ = in.Audit.Record(ctx, audit.Event{
			Action: "firewall.ban", Result: audit.ResultOK, Role: "system", TargetType: "firewall", TargetID: b.ID,
			Details: map[string]any{"ip": b.IP, "source": f.Source, "permanent": b.ExpiresAt == nil},
		})
	}
	in.Log.Info("banned", "ip", b.IP, "source", f.Source, "permanent", b.ExpiresAt == nil)
	return true, nil
}
