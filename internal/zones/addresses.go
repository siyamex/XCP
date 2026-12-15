package zones

import (
	"context"
	"database/sql"
	"strings"

	"github.com/siyamex/XCP/internal/store"
)

// withDedicated returns the settings with an account's dedicated addresses
// (ADR-0043; what the world sees of them) in place of the main ones: the
// addresses its websites' records point to. Mail records keep the main
// addresses, which mail is sent from, so "a mx" SPF stays right.
func (set Settings) withDedicated(ips []store.ServerIP) Settings {
	for _, ip := range ips {
		if ip.Family == 4 {
			set.IPv4 = ip.Seen()
		} else {
			set.IPv6 = ip.Seen()
		}
	}
	return set
}

// webNames are the names of an account's websites inside a zone: its
// domains there and their www names.
func webNames(zone string, doms []store.Domain) map[string]bool {
	out := map[string]bool{}
	for _, d := range doms {
		if d.Name == zone || strings.HasSuffix(d.Name, "."+zone) {
			out[d.Name], out["www."+d.Name] = true, true
		}
	}
	return out
}

// retarget points the address records of the website names from the main
// addresses (set) to the account's (web).
func retarget(recs []store.ZoneRecord, names map[string]bool, set, web Settings) {
	for i, r := range recs {
		if !names[r.Name] {
			continue
		}
		switch {
		case r.Type == "A" && r.Content == set.IPv4 && web.IPv4 != "":
			recs[i].Content = web.IPv4
		case r.Type == "AAAA" && r.Content == set.IPv6 && web.IPv6 != "":
			recs[i].Content = web.IPv6
		}
	}
}

// AddressMove is a change of the address an account's websites point to.
type AddressMove struct {
	Type     string // A or AAAA
	From, To string
}

// MoveWebAddresses points, inside tx, the address records of an account's
// website names (its domains and their www names) that hold From to To, and
// queues the changed zones to be served again. Other records (mail, records
// the user added for other names) stay. It returns how many records moved.
func (s *Service) MoveWebAddresses(ctx context.Context, tx *sql.Tx, createdBy, accountID string, moves []AddressMove) (int, error) {
	zs, err := store.AccountZones(ctx, tx, accountID)
	if err != nil || len(zs) == 0 {
		return 0, err
	}
	doms, err := store.AccountDomains(ctx, tx, accountID)
	if err != nil {
		return 0, err
	}
	moved := 0
	for _, z := range zs {
		names := webNames(z.Name, doms)
		recs, err := store.ZoneRecords(ctx, tx, z.ID)
		if err != nil {
			return 0, err
		}
		changed := false
		for _, r := range recs {
			for _, m := range moves {
				if !names[r.Name] || r.Type != m.Type || r.Content != m.From || m.From == "" || m.To == "" || m.From == m.To {
					continue
				}
				r.Content = m.To
				if err := store.UpdateRecord(ctx, tx, &r); err != nil {
					return 0, err
				}
				moved, changed = moved+1, true
			}
		}
		if changed {
			if err := store.TouchZone(ctx, tx, z.ID); err != nil {
				return 0, err
			}
			if _, err := s.enqueueApply(ctx, tx, createdBy, z); err != nil {
				return 0, err
			}
		}
	}
	return moved, nil
}

// withNode is web with the public address of the node the account lives on, for its websites' records (ADR-0119): the node serves them, not this
// server. A dedicated address of the account, which is on the node, wins.
func (s *Service) withNode(ctx context.Context, accountID string, web Settings, dedicated []store.ServerIP) Settings {
	for _, ip := range dedicated {
		if ip.Family == 4 {
			return web
		}
	}
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil || a.NodeID == "" {
		return web
	}
	if n, err := s.db.NodeByID(ctx, a.NodeID); err == nil && n.PublicIP != "" {
		web.IPv4 = n.PublicIP
	}
	return web
}
