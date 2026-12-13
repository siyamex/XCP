package agent

import (
	"context"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
)

// DNS cluster (ADM-DNS-06, ADR-0108): a zone with secondaries is a PowerDNS "Master" zone that tells them
// of changes (ALSO-NOTIFY) and lets them transfer it (ALLOW-AXFR-FROM). Without secondaries it is Native
// again and the metadata is gone. The secondaries pull; nothing is pushed to them but a NOTIFY.

const (
	kindNative = "Native"
	kindMaster = "Master"
	metaNotify = "ALSO-NOTIFY"
	metaAXFR   = "ALLOW-AXFR-FROM"
)

type pdnsMeta struct {
	Kind     string   `json:"kind"`
	Metadata []string `json:"metadata"`
}

// CheckSecondaries validates the addresses of a zone's secondaries: unique IP addresses.
func CheckSecondaries(addrs []string) error {
	if len(addrs) > MaxSecondaries {
		return invalid("at most %d secondary servers", MaxSecondaries)
	}
	seen := map[string]bool{}
	for _, a := range addrs {
		ip, err := netip.ParseAddr(a)
		if err != nil || ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() || ip.String() != a {
			return invalid("secondary %q is not a usable address", a)
		}
		if seen[a] {
			return invalid("secondary %s is listed twice", a)
		}
		seen[a] = true
	}
	return nil
}

// MaxSecondaries bounds the secondaries of a zone.
const MaxSecondaries = 8

// clusterState reads a zone's kind and transfer metadata. Callers hold d.mu.
func (d *DNS) clusterState(ctx context.Context, zone string) (kind string, notify, axfr []string, found bool, err error) {
	var cur pdnsZone
	if found, err = d.call(ctx, http.MethodGet, "/zones/"+url.PathEscape(fqdn(zone)), nil, &cur); err != nil || !found {
		return "", nil, nil, found, err
	}
	var metas []pdnsMeta
	if _, err = d.call(ctx, http.MethodGet, "/zones/"+url.PathEscape(fqdn(zone))+"/metadata", nil, &metas); err != nil {
		return "", nil, nil, true, err
	}
	for _, m := range metas {
		switch m.Kind {
		case metaNotify:
			notify = append(notify, m.Metadata...)
		case metaAXFR:
			axfr = append(axfr, m.Metadata...)
		}
	}
	slices.Sort(notify)
	slices.Sort(axfr)
	return cur.Kind, notify, axfr, true, nil
}

// clusterDiffers tells whether a zone's kind or transfer metadata is not what its secondaries ask for.
func (d *DNS) clusterDiffers(ctx context.Context, zone string, secondaries []string) (bool, error) {
	kind, notify, axfr, found, err := d.clusterState(ctx, zone)
	if err != nil || !found {
		return false, err
	}
	want := slices.Clone(secondaries)
	slices.Sort(want)
	if len(want) == 0 {
		return kind == kindMaster || len(notify) > 0 || len(axfr) > 0, nil
	}
	return kind != kindMaster || !slices.Equal(notify, want) || !slices.Equal(axfr, want), nil
}

// syncCluster makes a zone's kind and metadata follow its secondaries. Callers hold d.mu. It reports whether
// anything changed; a changed zone is told to notify its secondaries at once.
func (d *DNS) syncCluster(ctx context.Context, zone string, secondaries []string) (bool, error) {
	differs, err := d.clusterDiffers(ctx, zone, secondaries)
	if err != nil || !differs {
		return false, err
	}
	path := "/zones/" + url.PathEscape(fqdn(zone))
	want := slices.Clone(secondaries)
	slices.Sort(want)
	if len(want) == 0 {
		for _, k := range []string{metaNotify, metaAXFR} {
			if _, err := d.call(ctx, http.MethodDelete, path+"/metadata/"+k, nil, nil); err != nil {
				return true, err
			}
		}
		_, err := d.call(ctx, http.MethodPut, path, pdnsZone{Kind: kindNative}, nil)
		return true, err
	}
	if _, err := d.call(ctx, http.MethodPut, path, pdnsZone{Kind: kindMaster}, nil); err != nil {
		return true, err
	}
	for _, k := range []string{metaNotify, metaAXFR} {
		if _, err := d.call(ctx, http.MethodPut, path+"/metadata/"+k, pdnsMeta{Kind: k, Metadata: want}, nil); err != nil {
			return true, err
		}
	}
	// Tell them now rather than at their next refresh; a failure here is not one of the change.
	_, _ = d.call(ctx, http.MethodPut, path+"/notify", nil, nil)
	return true, nil
}
