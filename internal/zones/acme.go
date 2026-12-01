package zones

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/dnsrr"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
)

// ACME DNS-01 (USR-SSL-02): the TXT record _acme-challenge.<name> in the
// zone hosted here that holds name, for wildcard certificates.

// ACMEWait is how long Present waits for the DNS server to answer.
const ACMEWait = 90 * time.Second

// zoneFor finds the hosted zone that holds name (its longest suffix).
func zoneFor(ctx context.Context, q store.Querier, name string) (*store.Zone, error) {
	labels := strings.Split(name, ".")
	for i := range labels {
		z, err := store.ZoneByName(ctx, q, strings.Join(labels[i:], "."))
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		return z, err
	}
	return nil, ErrNoZone
}

// HostsZone reports whether name's zone is hosted here.
func (s *Service) HostsZone(ctx context.Context, name string) bool {
	z, err := zoneFor(ctx, s.db.R, strings.TrimPrefix(name, "*."))
	return err == nil && z != nil
}

// ACMEPresent puts the challenge's value in _acme-challenge.<name> and
// waits until the DNS server answers it.
func (s *Service) ACMEPresent(ctx context.Context, name, value string) error {
	fqdn := "_acme-challenge." + strings.TrimPrefix(name, "*.")
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		z, err := zoneFor(ctx, tx, strings.TrimPrefix(name, "*."))
		if err != nil {
			return err
		}
		rel, err := dnsrr.Name(fqdn, z.Name)
		if err != nil {
			return err
		}
		content, err := dnsrr.Content("TXT", value, z.Name)
		if err != nil {
			return err
		}
		r := store.ZoneRecord{ID: ids.New(), ZoneID: z.ID, Name: rel, Type: "TXT", TTL: 60, Content: content}
		if err := store.InsertRecord(ctx, tx, &r); err != nil && !errors.Is(err, store.ErrConflict) {
			return err
		}
		if err := store.TouchZone(ctx, tx, z.ID); err != nil {
			return err
		}
		_, err = s.enqueueApply(ctx, tx, "autossl", *z)
		return err
	})
	if err != nil {
		return err
	}
	return s.waitTXT(ctx, fqdn, value)
}

// ACMECleanUp takes the challenge's record out again.
func (s *Service) ACMECleanUp(ctx context.Context, name, value string) error {
	fqdn := "_acme-challenge." + strings.TrimPrefix(name, "*.")
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		z, err := zoneFor(ctx, tx, strings.TrimPrefix(name, "*."))
		if err != nil {
			return err
		}
		rel, err := dnsrr.Name(fqdn, z.Name)
		if err != nil {
			return err
		}
		recs, err := store.ZoneRecords(ctx, tx, z.ID)
		if err != nil {
			return err
		}
		removed := false
		for _, r := range recs {
			if r.Name == rel && r.Type == "TXT" && dnsrr.Plain("TXT", r.Content) == value {
				if err := store.DeleteRecord(ctx, tx, r.ID); err != nil {
					return err
				}
				removed = true
			}
		}
		if !removed {
			return nil
		}
		if err := store.TouchZone(ctx, tx, z.ID); err != nil {
			return err
		}
		_, err = s.enqueueApply(ctx, tx, "autossl", *z)
		return err
	})
}

// waitTXT asks the local DNS server until it answers the value.
func (s *Service) waitTXT(ctx context.Context, fqdn, value string) error {
	ctx, cancel := context.WithTimeout(ctx, ACMEWait)
	defer cancel()
	lookup := s.LookupTXT
	if lookup == nil {
		r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, "127.0.0.1:53")
		}}
		lookup = r.LookupTXT
	}
	for {
		if txt, err := lookup(ctx, fqdn); err == nil && slices.Contains(txt, value) {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("the DNS server did not answer the challenge record in time")
		case <-time.After(time.Second):
		}
	}
}
