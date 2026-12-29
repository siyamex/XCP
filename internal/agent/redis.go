package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/execx"
)

// Redis per account (USR-DB-09, ADR-0065): a redis-server of the account's
// own, as the account, on a Unix socket in a 0700 folder of its home.
const (
	RedisServerPath = "/usr/bin/redis-server"
	RedisCLIPath    = "/usr/bin/redis-cli"
	RedisConfDir    = "/etc/xcp/redis"
	RedisSocketDir  = ".redis" // below the home
	RedisMinMB      = 8
	RedisMaxMB      = 8192
	redisUnitPrefix = "xcp-redis-"
)

// RedisUnit is an account's Redis unit.
func RedisUnit(username string) string { return redisUnitPrefix + username + ".service" }

// RedisSocket is where an account's Redis listens.
func RedisSocket(homesRoot, username string) string {
	return path.Join(homesRoot, username, RedisSocketDir, "redis.sock")
}

func (a *Accounts) redisConfDir() string {
	if a.RedisConfDir != "" {
		return a.RedisConfDir
	}
	return RedisConfDir
}

// RenderRedisConf renders an account's redis.conf.
func RenderRedisConf(home string, memoryMB int) string {
	return fmt.Sprintf(`# Managed by XCP (ADR-0065). Changes are overwritten.
port 0
unixsocket %[1]s/%[2]s/redis.sock
unixsocketperm 700
dir %[1]s/%[2]s
pidfile %[1]s/%[2]s/redis.pid
daemonize no
supervised systemd
protected-mode yes
maxmemory %[3]dmb
maxmemory-policy allkeys-lru
save ""
appendonly no
databases 16
loglevel warning
logfile ""
rename-command CONFIG ""
rename-command DEBUG ""
rename-command MODULE ""
`, home, RedisSocketDir, memoryMB)
}

// RenderRedisUnit renders an account's Redis unit.
func RenderRedisUnit(username, home, conf string) string {
	return fmt.Sprintf(`# Managed by XCP (ADR-0065). Changes are overwritten.
[Unit]
Description=Redis of %[1]s
After=network.target

[Service]
Type=notify
User=%[1]s
Slice=%[2]s
ExecStartPre=/usr/bin/mkdir -p -m 0700 %[3]s/%[4]s
ExecStart=%[5]s %[6]s
Restart=on-failure
RestartSec=3
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=full
UMask=0077
TimeoutStartSec=30

[Install]
WantedBy=multi-user.target
`, username, SliceName(username), home, RedisSocketDir, RedisServerPath, conf)
}

// RedisApply makes an account's Redis run with this memory, or stops it
// (on false, or while suspended).
func (a *Accounts) RedisApply(ctx context.Context, username string, on bool, memoryMB int, suspended bool) error {
	if err := checkPGAccountName(username); err != nil {
		return err
	}
	if on && (memoryMB < RedisMinMB || memoryMB > RedisMaxMB) {
		return invalid("Redis memory %d MB: %d to %d", memoryMB, RedisMinMB, RedisMaxMB)
	}
	unit := RedisUnit(username)
	if !on {
		return errors.Join(a.redisRemove(ctx, username, false), a.memcachedRemove(ctx, username, false))
	}
	if _, err := os.Stat(RedisServerPath); err != nil && !a.SkipUserCheck {
		return fmt.Errorf("%w: redis-server", ErrNotInstalled)
	}
	if !a.SkipUserCheck {
		if err := ourUser(username); err != nil {
			return err
		}
	}
	if err := a.memcachedRemove(ctx, username, true); err != nil { // one engine at a time (ADR-0240)
		return err
	}
	home := filepath.ToSlash(filepath.Join(a.HomesRoot, username))
	if err := os.MkdirAll(a.redisConfDir(), 0o755); err != nil { //nolint:gosec // G301: redis-server, as the account, reads its file
		return err
	}
	conf := path.Join(filepath.ToSlash(a.redisConfDir()), username+".conf")
	c1, err := writeFile(a.redisConfDir(), username+".conf", RenderRedisConf(home, memoryMB), 0o644, "")
	if err != nil {
		return err
	}
	c2, err := writeFile(a.unitDir(), unit, RenderRedisUnit(username, home, conf), 0o644, "")
	if err != nil {
		return err
	}
	if c2 {
		if err := a.Services.Do(ctx, "", ActionDaemonReload); err != nil {
			return err
		}
	}
	if suspended {
		return errors.Join(a.Services.Do(ctx, unit, ActionStop), a.Services.Do(ctx, unit, ActionDisable))
	}
	act := ActionStart
	if c1 || c2 {
		act = ActionRestart
	}
	return errors.Join(a.Services.Do(ctx, unit, ActionEnable), a.Services.Do(ctx, unit, act))
}

// redisRemove stops an account's Redis; with files, its unit and
// configuration go too.
func (a *Accounts) redisRemove(ctx context.Context, username string, files bool) error {
	unit := RedisUnit(username)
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
	_ = os.Remove(filepath.Join(a.redisConfDir(), username+".conf"))
	return a.Services.Do(ctx, "", ActionDaemonReload)
}

// RedisRemove removes an account's Redis (when the account is terminated).
func (a *Accounts) RedisRemove(ctx context.Context, username string) error {
	if err := checkPGAccountName(username); err != nil {
		return err
	}
	return errors.Join(a.redisRemove(ctx, username, true), a.memcachedRemove(ctx, username, true))
}

// RedisInfo is how an account's Redis runs.
type RedisInfo struct {
	Active    string // the unit's state
	UsedBytes int64
	Keys      int64
	MaxMemory int64
}

// RedisStatus reports an account's Redis; Used and Keys come from Redis
// itself when it answers.
func (a *Accounts) RedisStatus(ctx context.Context, username string) (RedisInfo, error) {
	if err := checkPGAccountName(username); err != nil {
		return RedisInfo{}, err
	}
	st, err := a.Services.Status(ctx, RedisUnit(username))
	if err != nil && !errors.Is(err, ErrNotInstalled) {
		return RedisInfo{}, err
	}
	info := RedisInfo{Active: st.ActiveState}
	if info.Active != "active" {
		return info, nil
	}
	out, err := a.redisCLI(ctx, username, "INFO")
	if err != nil {
		return info, nil //nolint:nilerr // running but not answering yet: the state says enough
	}
	for line := range strings.SplitSeq(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		switch {
		case k == "used_memory":
			info.UsedBytes, _ = strconv.ParseInt(v, 10, 64)
		case k == "maxmemory":
			info.MaxMemory, _ = strconv.ParseInt(v, 10, 64)
		case strings.HasPrefix(k, "db"):
			// db0:keys=12,expires=0,avg_ttl=0
			if n, ok := strings.CutPrefix(v, "keys="); ok {
				n, _, _ = strings.Cut(n, ",")
				c, _ := strconv.ParseInt(n, 10, 64)
				info.Keys += c
			}
		}
	}
	return info, nil
}

// RedisFlush empties an account's Redis.
func (a *Accounts) RedisFlush(ctx context.Context, username string) error {
	if err := checkPGAccountName(username); err != nil {
		return err
	}
	out, err := a.redisCLI(ctx, username, "FLUSHALL")
	if err != nil {
		return err
	}
	if strings.TrimSpace(out) != "OK" {
		return fmt.Errorf("redis: %s", strings.TrimSpace(out))
	}
	return nil
}

// redisCLI runs a command against an account's Redis (root may use its socket).
func (a *Accounts) redisCLI(ctx context.Context, username string, args ...string) (string, error) {
	res, err := a.Run.Run(ctx, execx.Cmd{
		Path: RedisCLIPath, Timeout: 10 * time.Second,
		Args: append([]string{"-s", RedisSocket(a.HomesRoot, username)}, args...),
	})
	if err != nil {
		return "", err
	}
	return string(res.Stdout), nil
}
