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

// noV6 marks "no IPv6 address for the websites": retarget drops their AAAA records of the main address instead of leaving this server's.
const noV6 = "-"

// withoutV6 removes the AAAA records of the website names that hold this server's address, when web has none (a node's account).
func withoutV6(recs []store.ZoneRecord, names map[string]bool, set, web Settings) []store.ZoneRecord {
	if web.IPv6 != noV6 {
		return recs
	}
	out := recs[:0:0]
	for _, r := range recs {
		if r.Type == "AAAA" && names[r.Name] && r.Content == set.IPv6 {
			continue
		}
		out = append(out, r)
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
		case r.Type == "AAAA" && r.Content == set.IPv6 && web.IPv6 != "" && web.IPv6 != noV6:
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
	return s.moveAddresses(ctx, tx, createdBy, accountID, moves, false)
}

// moveAddresses is MoveWebAddresses; withMail moves the mail names too (an account that changes server takes its mail along, ADR-0160).
func (s *Service) moveAddresses(ctx context.Context, tx *sql.Tx, createdBy, accountID string, moves []AddressMove, withMail bool) (int, error) {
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
		if withMail {
			addMailNames(names, z.Name, doms)
		}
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
func (s *Service) withNode(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, accountID string, web Settings, dedicated []store.ServerIP,
) Settings {
	for _, ip := range dedicated {
		if ip.Family == 4 {
			return web
		}
	}
	node, err := store.AccountNodeID(ctx, q, accountID)
	if err != nil || node == "" {
		return web
	}
	if n, err := s.db.NodeByID(ctx, node); err == nil && n.PublicIP != "" {
		web.IPv4 = n.PublicIP
		web.IPv6 = noV6 // the node has no IPv6 address the panel knows: this server's must not be served for its websites
	}
	return web
}

// nodeAddresses are the addresses an account's websites have on a node ("" is this server): the node's public IPv4 and no IPv6, or this server's.
func (s *Service) nodeAddresses(ctx context.Context, node string, set Settings) (v4, v6 string) {
	if node == "" {
		return set.IPv4, set.IPv6
	}
	if n, err := s.db.NodeByID(ctx, node); err == nil {
		return n.PublicIP, ""
	}
	return "", ""
}

// AccountMoved points the website records of an account that moved from one node to another ("" is this server) at the new address, inside tx, and
// queues the zones to be served again (ADR-0120). The IPv6 records of its websites are removed when it goes to a node (there is no address to give
// them); going back they are not made again. Records the user changed to other addresses stay.
func (s *Service) AccountMoved(ctx context.Context, tx *sql.Tx, createdBy, accountID, from, to string) (int, error) {
	set, err := s.Settings(ctx)
	if err != nil {
		return 0, err
	}
	ded, err := store.AccountWebIPs(ctx, tx, accountID)
	if err != nil {
		return 0, err
	}
	if len(ded) > 0 {
		return 0, nil // a dedicated address of the account goes with it
	}
	f4, f6 := s.nodeAddresses(ctx, from, set)
	t4, t6 := s.nodeAddresses(ctx, to, set)
	moves := []AddressMove{{Type: "A", From: f4, To: t4}}
	if t6 != "" {
		moves = append(moves, AddressMove{Type: "AAAA", From: f6, To: t6})
	}
	n, err := s.moveAddresses(ctx, tx, createdBy, accountID, moves, true)
	if err != nil || t6 != "" || f6 == "" {
		return n, err
	}
	// To a node: the AAAA records that held this server's address go.
	zs, err := store.AccountZones(ctx, tx, accountID)
	if err != nil {
		return 0, err
	}
	doms, err := store.AccountDomains(ctx, tx, accountID)
	if err != nil {
		return 0, err
	}
	for _, z := range zs {
		names := webNames(z.Name, doms)
		addMailNames(names, z.Name, doms)
		recs, err := store.ZoneRecords(ctx, tx, z.ID)
		if err != nil {
			return 0, err
		}
		changed := false
		for _, r := range recs {
			if r.Type == "AAAA" && names[r.Name] && r.Content == f6 {
				if err := store.DeleteRecord(ctx, tx, r.ID); err != nil {
					return 0, err
				}
				n, changed = n+1, true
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
	return n, nil
}

// addMailNames adds the mail names (mail.<domain>) of the account's domains in a zone to names: the mail of an account on a node is the node's,
// so those records follow the account like its websites (ADR-0160). Moving to a dedicated address of this server leaves them, as mail stays here.
func addMailNames(names map[string]bool, zone string, doms []store.Domain) {
	for _, d := range doms {
		if d.Name == zone || strings.HasSuffix(d.Name, "."+zone) {
			names["mail."+d.Name] = true
		}
	}
}
