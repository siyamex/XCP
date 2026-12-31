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
	index map[string]cached // by login, and by the names of accountName and domainName
}

// What is in the index besides logins, which hold an @ and no space.
func accountName(username string) string { return "account " + username }
func domainName(domain string) string    { return "domain " + domain }

// Limit implements Decider.
func (d *FileDecider) Limit(_ context.Context, login string) (string, int64, error) {
	login = strings.ToLower(strings.TrimSpace(login))
	idx, err := d.current()
	if err != nil {
		return "", 0, err
	}
	if c, ok := idx[login]; ok {
		return c.key, c.limit, nil
	}
	return "login:" + login, 0, nil
}

// Account implements Decider. An account without a file has no limit: the agent writes it with the account's mail.
func (d *FileDecider) Account(_ context.Context, username, senderDomain string) (string, int64, bool, error) {
	idx, err := d.current()
	if err != nil {
		return "", 0, false, err
	}
	key := "account:" + username
	limit := idx[accountName(username)].limit
	for _, name := range parents(senderDomain) {
		if c, ok := idx[domainName(name)]; ok {
			return key, limit, c.key != key, nil
		}
	}
	return key, limit, false, nil
}

// current is the index, read again when it is too old. It is never changed once read.
func (d *FileDecider) current() (map[string]cached, error) {
	now := time.Now()
	if d.Now != nil {
		now = d.Now()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.index == nil || !now.Before(d.until) {
		idx, err := d.read()
		if err != nil {
			return nil, err
		}
		ttl := d.TTL
		if ttl == 0 {
			ttl = time.Minute
		}
		d.index, d.until = idx, now.Add(ttl)
	}
	return d.index, nil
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
		c := cached{key: "account:" + l.Account, limit: limit}
		idx[accountName(l.Account)] = c
		for _, login := range l.Logins {
			idx[strings.ToLower(login)] = c
		}
		for _, d := range l.Domains {
			idx[domainName(d)] = c
		}
	}
	return idx, nil
}
