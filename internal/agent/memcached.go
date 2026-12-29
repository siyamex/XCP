package agent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Memcached per account (ADR-0240): the other engine of the account's cache
// (ADR-0065), as the account, on a Unix socket in a 0700 folder of its home.
const (
	MemcachedPath       = "/usr/bin/memcached"
	MemcachedSocketDir  = ".memcached" // below the home
	memcachedUnitPrefix = "xcp-memcached-"
)

// MemcachedUnit is an account's Memcached unit.
func MemcachedUnit(username string) string { return memcachedUnitPrefix + username + ".service" }

// MemcachedSocket is where an account's Memcached listens.
func MemcachedSocket(homesRoot, username string) string {
	return path.Join(homesRoot, username, MemcachedSocketDir, "memcached.sock")
}

// RenderMemcachedUnit renders an account's Memcached unit. Everything is on
// the command line of root's unit. MemoryMax holds memcached to its size even
// if the account raises it with cache_memlimit.
func RenderMemcachedUnit(username, home string, memoryMB int) string {
	return fmt.Sprintf(`# Managed by XCP (ADR-0240). Changes are overwritten.
[Unit]
Description=Memcached of %[1]s
After=network.target

[Service]
Type=simple
User=%[1]s
Slice=%[2]s
ExecStartPre=/usr/bin/mkdir -p -m 0700 %[3]s/%[4]s
ExecStart=%[5]s -s %[3]s/%[4]s/memcached.sock -a 0700 -m %[6]d -c 512 -t 2
MemoryMax=%[7]dM
Restart=on-failure
RestartSec=3
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=full
UMask=0077

[Install]
WantedBy=multi-user.target
`, username, SliceName(username), home, MemcachedSocketDir, MemcachedPath, memoryMB, memoryMB+memoryMB/4+16)
}

// MemcachedApply makes an account's Memcached run with this memory (and its
// Redis go), or stops it (on false, or while suspended).
func (a *Accounts) MemcachedApply(ctx context.Context, username string, on bool, memoryMB int, suspended bool) error {
	if err := checkPGAccountName(username); err != nil {
		return err
	}
	if on && (memoryMB < RedisMinMB || memoryMB > RedisMaxMB) {
		return invalid("Memcached memory %d MB: %d to %d", memoryMB, RedisMinMB, RedisMaxMB)
	}
	if !on {
		return errors.Join(a.memcachedRemove(ctx, username, false), a.redisRemove(ctx, username, false))
	}
	if _, err := os.Stat(MemcachedPath); err != nil && !a.SkipUserCheck {
		return fmt.Errorf("%w: memcached", ErrNotInstalled)
	}
	if !a.SkipUserCheck {
		if err := ourUser(username); err != nil {
			return err
		}
	}
	if err := a.redisRemove(ctx, username, true); err != nil { // one engine at a time
		return err
	}
	unit := MemcachedUnit(username)
	home := filepath.ToSlash(filepath.Join(a.HomesRoot, username))
	changed, err := writeFile(a.unitDir(), unit, RenderMemcachedUnit(username, home, memoryMB), 0o644, "")
	if err != nil {
		return err
	}
	if changed {
		if err := a.Services.Do(ctx, "", ActionDaemonReload); err != nil {
			return err
		}
	}
	if suspended {
		return errors.Join(a.Services.Do(ctx, unit, ActionStop), a.Services.Do(ctx, unit, ActionDisable))
	}
	act := ActionStart
	if changed {
		act = ActionRestart
	}
	return errors.Join(a.Services.Do(ctx, unit, ActionEnable), a.Services.Do(ctx, unit, act))
}

// memcachedRemove stops an account's Memcached; with files, its unit goes too.
func (a *Accounts) memcachedRemove(ctx context.Context, username string, files bool) error {
	unit := MemcachedUnit(username)
	p := filepath.Join(a.unitDir(), unit)
	if _, err := os.Stat(p); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	_ = a.Services.Do(ctx, unit, ActionStop)
	_ = a.Services.Do(ctx, unit, ActionDisable)
	if !files {
		return nil
	}
	_ = os.Remove(p)
	return a.Services.Do(ctx, "", ActionDaemonReload)
}

// MemcachedStatus reports an account's Memcached; Used, Keys and MaxMemory
// come from memcached's stats when it answers.
func (a *Accounts) MemcachedStatus(ctx context.Context, username string) (RedisInfo, error) {
	if err := checkPGAccountName(username); err != nil {
		return RedisInfo{}, err
	}
	st, err := a.Services.Status(ctx, MemcachedUnit(username))
	if err != nil && !errors.Is(err, ErrNotInstalled) {
		return RedisInfo{}, err
	}
	info := RedisInfo{Active: st.ActiveState}
	if info.Active != "active" {
		return info, nil
	}
	lines, err := memcachedSay(ctx, MemcachedSocket(a.HomesRoot, username), "stats", "END")
	if err != nil {
		return info, nil //nolint:nilerr // running but not answering yet: the state says enough
	}
	for _, l := range lines {
		f := strings.Fields(l)
		if len(f) != 3 || f[0] != "STAT" {
			continue
		}
		n, _ := strconv.ParseInt(f[2], 10, 64)
		switch f[1] {
		case "bytes":
			info.UsedBytes = n
		case "curr_items":
			info.Keys = n
		case "limit_maxbytes":
			info.MaxMemory = n
		}
	}
	return info, nil
}

// MemcachedFlush empties an account's Memcached.
func (a *Accounts) MemcachedFlush(ctx context.Context, username string) error {
	if err := checkPGAccountName(username); err != nil {
		return err
	}
	lines, err := memcachedSay(ctx, MemcachedSocket(a.HomesRoot, username), "flush_all", "OK")
	if err != nil {
		return err
	}
	if len(lines) == 0 || lines[len(lines)-1] != "OK" {
		return fmt.Errorf("memcached: %q", lines)
	}
	return nil
}

// memcachedSay sends one text-protocol command and reads lines up to the
// one that is end (or an error line). Root may use the account's socket.
func memcachedSay(ctx context.Context, socket, cmd, end string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(dl)
	}
	if _, err := c.Write([]byte(cmd + "\r\n")); err != nil {
		return nil, err
	}
	var out []string
	sc := bufio.NewScanner(c)
	for sc.Scan() {
		l := strings.TrimRight(sc.Text(), "\r")
		out = append(out, l)
		if l == end || l == "ERROR" || strings.HasPrefix(l, "SERVER_ERROR") || strings.HasPrefix(l, "CLIENT_ERROR") {
			if l != end {
				return out, fmt.Errorf("memcached: %s", l)
			}
			return out, nil
		}
		if len(out) > 1000 {
			break
		}
	}
	if err := sc.Err(); err != nil {
		return out, err
	}
	return out, errors.New("memcached: no end of answer")
}
