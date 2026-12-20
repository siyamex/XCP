package mailpolicy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// FileDecider finds the sending limit of a mailbox login in the files the agent writes on a node (LimitsDir, ADR-0160), which has no
// panel database. The folder is read again at most once a minute; a login in no file has no limit, as with DBDecider.
type FileDecider struct {
	Dir string
	TTL time.Duration // 0: a minute
	Now func() time.Time

	mu    sync.Mutex
	until time.Time
	index map[string]cached
}

// Limit implements Decider.
func (d *FileDecider) Limit(_ context.Context, login string) (string, int64, error) {
	login = strings.ToLower(strings.TrimSpace(login))
	now := time.Now()
	if d.Now != nil {
		now = d.Now()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.index == nil || !now.Before(d.until) {
		idx, err := d.read()
		if err != nil {
			return "", 0, err
		}
		ttl := d.TTL
		if ttl == 0 {
			ttl = time.Minute
		}
		d.index, d.until = idx, now.Add(ttl)
	}
	if c, ok := d.index[login]; ok {
		return c.key, c.limit, nil
	}
	return "login:" + login, 0, nil
}

func (d *FileDecider) read() (map[string]cached, error) {
	files, err := filepath.Glob(filepath.Join(d.Dir, "*.json"))
	if err != nil {
		return nil, err
	}
	idx := map[string]cached{}
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec // G304: a file of the agent's folder
		if err != nil {
			continue
		}
		var l Limits
		if json.Unmarshal(b, &l) != nil || l.Account == "" {
			continue
		}
		limit := l.PerHour
		if l.Held {
			limit = Held
		}
		for _, login := range l.Logins {
			idx[strings.ToLower(login)] = cached{key: "account:" + l.Account, limit: limit}
		}
	}
	return idx, nil
}
