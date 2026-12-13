// Package dnsprovider keeps a zone at an external DNS provider as well as on the panel's own DNS server
// (ADM-DNS-08, ADR-0107). The panel's records are the truth: they are pushed to the provider after every
// change and on a schedule. Only records the panel itself made there (marked with a comment) are ever
// changed or removed; anything else at the provider is left alone and counted.
package dnsprovider

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/siyamex/XCP/internal/dnsrr"
	"github.com/siyamex/XCP/internal/store"
)

// Marker is the comment the panel puts on the records it makes at a provider.
const Marker = "managed by XCP"

// Kinds of failure of a call to a provider.
const (
	KindUnreachable = "unreachable"
	KindBadToken    = "bad_token"
	KindRateLimited = "rate_limited"
	KindFailed      = "failed"
)

// Error is a failed call to a provider.
type Error struct {
	Kind   string
	Detail string
}

func (e *Error) Error() string { return e.Detail }

// Rec is a record in the form providers take it. Content is the value as a provider shows it (TXT as plain
// text, hosts without the final dot); MX and SRV carry their numbers as the provider wants them.
type Rec struct {
	ID       string
	Name     string
	Type     string
	Content  string
	TTL      int // 1: automatic
	Priority *int
	Data     map[string]any // SRV and CAA
	Comment  string
	Proxied  *bool
}

// RemoteZone is a zone at a provider.
type RemoteZone struct {
	ID          string
	NameServers []string
}

// Backend is what the panel needs of a provider.
type Backend interface {
	// Verify checks the token and says what it can see.
	Verify(ctx context.Context) (string, error)
	// FindZone returns the zone of that name, or nil when the provider has none.
	FindZone(ctx context.Context, name string) (*RemoteZone, error)
	CreateZone(ctx context.Context, name, accountID string) (*RemoteZone, error)
	List(ctx context.Context, zoneID string) ([]Rec, error)
	Create(ctx context.Context, zoneID string, r Rec) error
	Update(ctx context.Context, zoneID, id string, r Rec) error
	Delete(ctx context.Context, zoneID, id string) error
}

// Supported tells whether the panel pushes a type of record.
func Supported(typ string) bool {
	switch typ {
	case "A", "AAAA", "CNAME", "MX", "NS", "SRV", "TXT", "CAA":
		return true
	}
	return false
}

func host(s string) string { return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".") }

// FromZone turns a record of the panel into the provider's form. ok is false for a type the backend does not carry.
func FromZone(r store.ZoneRecord) (rec Rec, ok bool) {
	if !Supported(r.Type) {
		return Rec{}, false
	}
	ttl := int(r.TTL)
	if ttl < 60 {
		ttl = 1
	}
	rec = Rec{Name: strings.ToLower(r.Name), Type: r.Type, TTL: ttl, Comment: Marker}
	f := strings.Fields(r.Content)
	switch r.Type {
	case "A", "AAAA":
		rec.Content = strings.TrimSpace(r.Content)
	case "CNAME", "NS":
		rec.Content = host(r.Content)
	case "TXT":
		rec.Content = dnsrr.Plain("TXT", r.Content)
	case "MX":
		if len(f) != 2 {
			return Rec{}, false
		}
		p, err := strconv.Atoi(f[0])
		if err != nil {
			return Rec{}, false
		}
		rec.Priority, rec.Content = &p, host(f[1])
	case "SRV":
		if len(f) != 4 {
			return Rec{}, false
		}
		n := [3]int{}
		for i := range n {
			v, err := strconv.Atoi(f[i])
			if err != nil {
				return Rec{}, false
			}
			n[i] = v
		}
		rec.Data = map[string]any{"priority": n[0], "weight": n[1], "port": n[2], "target": host(f[3])}
	case "CAA":
		if len(f) < 3 {
			return Rec{}, false
		}
		fl, err := strconv.Atoi(f[0])
		if err != nil {
			return Rec{}, false
		}
		rec.Data = map[string]any{"flags": fl, "tag": strings.ToLower(f[1]), "value": strings.Trim(strings.Join(f[2:], " "), `"`)}
	}
	return rec, true
}

// Key identifies a record by what it is, not by its provider id or its ttl: type, name and value.
func Key(r Rec) string {
	name := host(r.Name)
	switch r.Type {
	case "MX":
		p := 0
		if r.Priority != nil {
			p = *r.Priority
		}
		return fmt.Sprintf("MX|%s|%d %s", name, p, host(r.Content))
	case "SRV":
		return fmt.Sprintf("SRV|%s|%s %s %s %s", name, num(r.Data["priority"]), num(r.Data["weight"]), num(r.Data["port"]), host(fmt.Sprint(r.Data["target"])))
	case "CAA":
		return fmt.Sprintf("CAA|%s|%s %s %s", name, num(r.Data["flags"]), strings.ToLower(fmt.Sprint(r.Data["tag"])), strings.Trim(fmt.Sprint(r.Data["value"]), `"`))
	case "TXT":
		c := r.Content
		if len(c) >= 2 && c[0] == '"' && c[len(c)-1] == '"' {
			c = c[1 : len(c)-1]
		}
		return "TXT|" + name + "|" + c
	case "A", "AAAA":
		return r.Type + "|" + name + "|" + strings.ToLower(strings.TrimSpace(r.Content))
	}
	return r.Type + "|" + name + "|" + host(r.Content)
}

func num(v any) string {
	switch x := v.(type) {
	case float64:
		return strconv.Itoa(int(x))
	case int:
		return strconv.Itoa(x)
	}
	return fmt.Sprint(v)
}

// Plan says what to do at the provider so it holds the wanted records: Create what is missing, Update what
// differs in ttl or is ours by content but unmarked, Delete the marked records that are no longer wanted.
// Extra counts the records at the provider that are not ours and not wanted (left alone).
type Plan struct {
	Create []Rec
	Update []Update
	Delete []Rec
	Extra  int
}

// Update is a change to a record that is there.
type Update struct {
	Have Rec
	Want Rec
}

// Diff compares the wanted records with those at the provider.
func Diff(want, have []Rec) Plan {
	var p Plan
	haveBy := map[string][]Rec{}
	for _, h := range have {
		haveBy[Key(h)] = append(haveBy[Key(h)], h)
	}
	used := map[string]bool{}
	seenWant := map[string]bool{}
	for _, w := range want {
		k := Key(w)
		if seenWant[k] {
			continue // the same record twice
		}
		seenWant[k] = true
		hs := haveBy[k]
		if len(hs) == 0 {
			p.Create = append(p.Create, w)
			continue
		}
		h := hs[0]
		used[h.ID] = true
		for _, dup := range hs[1:] { // a marked duplicate goes
			if dup.Comment == Marker {
				p.Delete = append(p.Delete, dup)
				used[dup.ID] = true
			}
		}
		if h.TTL != w.TTL || h.Comment != Marker {
			w.Proxied = h.Proxied
			p.Update = append(p.Update, Update{Have: h, Want: w})
		}
	}
	for _, h := range have {
		if used[h.ID] {
			continue
		}
		if h.Comment == Marker {
			p.Delete = append(p.Delete, h)
		} else if Supported(h.Type) {
			p.Extra++
		}
	}
	return p
}
