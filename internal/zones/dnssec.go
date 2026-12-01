package zones

import (
	"context"
	"database/sql"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// DNSSEC (ADM-DNS-05, USR-DNS-05): a zone is signed by PowerDNS when on;
// the DS records go to the registrar.

// DNSSECKey is a zone's key as the panel shows it.
type DNSSECKey struct {
	Type      string   `json:"type"`
	Active    bool     `json:"active"`
	Algorithm string   `json:"algorithm"`
	DNSKey    string   `json:"dnskey"`
	DS        []string `json:"ds"`
}

// DNSSECState is a zone's signing and what the registrar needs.
type DNSSECState struct {
	Enabled bool        `json:"enabled"`
	Keys    []DNSSECKey `json:"keys"`
	JobID   string      `json:"job_id,omitempty"`
}

// DNSSEC returns a zone's signing state and keys.
func (s *Service) DNSSEC(ctx context.Context, p *auth.Principal, id string) (DNSSECState, error) {
	z, _, err := s.zone(ctx, p, id)
	if err != nil {
		return DNSSECState{}, err
	}
	out := DNSSECState{Enabled: z.DNSSEC, Keys: []DNSSECKey{}}
	r, err := s.agent.DNSSECKeys(ctx, &agentv1.DNSSECKeysRequest{Zone: z.Name})
	if err != nil {
		return out, nil //nolint:nilerr // DNS server not reachable now: the setting is still shown
	}
	for _, k := range r.GetKeys() {
		out.Keys = append(out.Keys, DNSSECKey{Type: k.GetType(), Active: k.GetActive(), Algorithm: k.GetAlgorithm(), DNSKey: k.GetDnskey(), DS: k.GetDs()})
	}
	return out, nil
}

// SetDNSSEC turns a zone's signing on or off; the zone's job applies it.
func (s *Service) SetDNSSEC(ctx context.Context, c auth.Client, p *auth.Principal, id string, on bool) (DNSSECState, error) {
	z, a, err := s.zone(ctx, p, id)
	if err != nil {
		return DNSSECState{}, err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetZoneDNSSEC(ctx, tx, z.ID, on); err != nil {
			return err
		}
		z.DNSSEC = on
		if jobID, err = s.enqueueApply(ctx, tx, p.Login.ID, *z); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "dns.dnssec", a.ID, "zone", z.ID, map[string]any{"zone": z.Name, "enabled": on}))
	})
	if err != nil {
		return DNSSECState{}, err
	}
	return DNSSECState{Enabled: on, Keys: []DNSSECKey{}, JobID: jobID}, nil
}
