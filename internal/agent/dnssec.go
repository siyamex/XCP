package agent

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// DNSSEC (ADM-DNS-05, USR-DNS-05): PowerDNS signs a zone that has a key. A
// zone with DNSSEC on gets one combined signing key (ECDSA P-256); off, its
// keys go. PowerDNS signs on the fly, so records need nothing else.

// DNSSECAlgorithm is the key algorithm of new keys (13).
const DNSSECAlgorithm = "ECDSAP256SHA256"

type pdnsKey struct {
	ID        int      `json:"id"`
	KeyType   string   `json:"keytype"`
	Active    bool     `json:"active"`
	Algorithm string   `json:"algorithm,omitempty"`
	DNSKey    string   `json:"dnskey,omitempty"`
	DS        []string `json:"ds,omitempty"`
}

// DNSSECKey is a zone's key as the panel shows it.
type DNSSECKey struct {
	ID        int
	Type      string
	Active    bool
	Algorithm string
	DNSKey    string
	DS        []string // the SHA-256 DS records for the registrar
}

func (d *DNS) keys(ctx context.Context, zone string) ([]pdnsKey, bool, error) {
	var ks []pdnsKey
	found, err := d.call(ctx, http.MethodGet, "/zones/"+url.PathEscape(fqdn(zone))+"/cryptokeys", nil, &ks)
	return ks, found, err
}

// syncDNSSEC makes a zone's keys follow its setting. Callers hold d.mu.
func (d *DNS) syncDNSSEC(ctx context.Context, zone string, on bool) (bool, error) {
	ks, found, err := d.keys(ctx, zone)
	if err != nil || !found {
		return false, err
	}
	path := "/zones/" + url.PathEscape(fqdn(zone))
	changed := false
	switch {
	case on && len(ks) == 0:
		if _, err := d.call(ctx, http.MethodPost, path+"/cryptokeys", pdnsKey{KeyType: "csk", Active: true, Algorithm: DNSSECAlgorithm}, nil); err != nil {
			return false, err
		}
		changed = true
	case !on && len(ks) > 0:
		for _, k := range ks {
			if _, err := d.call(ctx, http.MethodDelete, path+"/cryptokeys/"+strconv.Itoa(k.ID), nil, nil); err != nil {
				return changed, err
			}
			changed = true
		}
	}
	if changed {
		if _, err := d.call(ctx, http.MethodPut, path+"/rectify", nil, nil); err != nil {
			return true, err
		}
		// Answers cached before the change must not outlive it.
		if _, err := d.call(ctx, http.MethodPut, "/cache/flush?domain="+url.QueryEscape(fqdn(zone)), nil, nil); err != nil {
			return true, err
		}
	}
	return changed, nil
}

// DNSSECKeys returns a zone's keys with their DS records.
func (d *DNS) DNSSECKeys(ctx context.Context, zone string) ([]DNSSECKey, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	ks, _, err := d.keys(ctx, zone)
	if err != nil {
		return nil, err
	}
	out := make([]DNSSECKey, 0, len(ks))
	for _, k := range ks {
		v := DNSSECKey{ID: k.ID, Type: k.KeyType, Active: k.Active, Algorithm: k.Algorithm, DNSKey: k.DNSKey}
		for _, ds := range k.DS {
			// keytag algorithm digest-type digest: keep SHA-256 (2), which registrars take.
			if f := strings.Fields(ds); len(f) == 4 && f[2] == "2" {
				v.DS = append(v.DS, zone+". IN DS "+ds)
			}
		}
		out = append(out, v)
	}
	return out, nil
}
