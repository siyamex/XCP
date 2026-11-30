package firewall

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/fwcfg"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

// Country networks (ADM-SEC-02) come from ipdeny.com's aggregated zone
// files, one per country and family, fetched by the panel and refreshed
// weekly; a country that cannot be fetched keeps what it had.
const (
	GeoSource4   = "https://www.ipdeny.com/ipblocks/data/aggregated/%s-aggregated.zone"
	GeoSource6   = "https://www.ipdeny.com/ipv6/ipaddresses/aggregated/%s-aggregated.zone"
	geoMaxBytes  = 4 << 20
	geoRefresh   = 7 * 24 * time.Hour
	geoUserAgent = "XCP-panel (country blocking)"
)

// GeoCountry is what is stored for a country.
type GeoCountry struct {
	Country   string    `json:"country"`
	IPv4      int       `json:"ipv4"` // networks
	IPv6      int       `json:"ipv6"`
	FetchedAt time.Time `json:"fetched_at"`
}

// fetch downloads a zone file; tests replace it.
func (s *Service) fetch(ctx context.Context, url string) ([]byte, error) {
	if s.Fetch != nil {
		return s.Fetch(ctx, url)
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", geoUserAgent)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, geoMaxBytes+1))
	if err == nil && len(b) > geoMaxBytes {
		err = fmt.Errorf("%s: too big", url)
	}
	return b, err
}

// parseZone reads one network per line; anything else fails the file.
func parseZone(b []byte, family int) ([]string, error) {
	var out []string
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		p, err := fwcfg.ParseCIDR(l)
		if err != nil || p.Addr().Is4() != (family == 4) {
			return nil, fmt.Errorf("%q is not an IPv%d network", l, family)
		}
		out = append(out, p.Masked().String())
	}
	return out, sc.Err()
}

// geoJob fetches the networks of the chosen countries that are missing or
// a week old (all of them when the payload says so), then applies the rules.
func (s *Service) geoJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	cfg, err := fwcfg.Load(ctx, s.db, s.PanelPort)
	if err != nil {
		return nil, err
	}
	infos, err := store.GeoZoneInfos(ctx, s.db.R)
	if err != nil {
		return nil, err
	}
	have := map[string]time.Time{}
	for _, z := range infos {
		if t, ok := have[z.Country]; !ok || z.FetchedAt.Before(t) {
			have[z.Country] = z.FetchedAt
		}
	}
	force := strings.Contains(string(j.Payload), `"refresh":true`)
	now := s.Now().UTC()
	fetched, failed := 0, []string{}
	for _, c := range cfg.Geo.Countries {
		if at, ok := have[c]; ok && !force && now.Sub(at) < geoRefresh {
			continue
		}
		zones := map[int][]string{}
		var ferr error
		for _, fs := range []struct {
			fam int
			src string
		}{{4, GeoSource4}, {6, GeoSource6}} {
			fam := fs.fam
			b, err := s.fetch(ctx, fmt.Sprintf(fs.src, c))
			if err != nil {
				if fam == 6 && strings.Contains(err.Error(), "404") {
					zones[6] = []string{} // some countries have no IPv6 networks
					continue
				}
				ferr = err
				break
			}
			if zones[fam], err = parseZone(b, fam); err != nil {
				ferr = err
				break
			}
		}
		if ferr == nil && len(zones[4]) == 0 {
			ferr = fmt.Errorf("no IPv4 networks: is %q a country code?", c)
		}
		if ferr != nil {
			r.Logf("%s: %v (kept what was there)", c, ferr)
			failed = append(failed, c)
			continue
		}
		for fam, list := range zones {
			if err := store.PutGeoZone(ctx, s.db.W, store.GeoZone{Country: c, Family: fam, CIDRs: list, FetchedAt: now}); err != nil {
				return nil, err
			}
		}
		r.Logf("%s: %d IPv4 and %d IPv6 networks", c, len(zones[4]), len(zones[6]))
		fetched++
	}
	if _, err := fwcfg.EnqueueApply(ctx, s.jobs, j.CreatedBy); err != nil {
		return nil, err
	}
	res := map[string]any{"fetched": fetched, "failed": failed}
	if len(failed) > 0 && fetched == 0 && len(failed) == len(cfg.Geo.Countries) {
		return res, fmt.Errorf("no country could be fetched: %s", strings.Join(failed, ", "))
	}
	return res, nil
}

// EnqueueGeo queues fetching the countries' networks.
func (s *Service) EnqueueGeo(ctx context.Context, createdBy string, refresh bool) (string, error) {
	return s.jobs.Enqueue(ctx, fwcfg.JobGeoIP, map[string]bool{"refresh": refresh},
		jobs.EnqueueOptions{LockKey: "firewall-geo", MaxAttempts: 3, CreatedBy: createdBy})
}

// geoCountries is what is stored for the chosen countries.
func (s *Service) geoCountries(ctx context.Context, chosen []string) ([]GeoCountry, error) {
	infos, err := store.GeoZoneInfos(ctx, s.db.R)
	if err != nil {
		return nil, err
	}
	by := map[string]*GeoCountry{}
	for _, z := range infos {
		if !slices.Contains(chosen, z.Country) {
			continue
		}
		g := by[z.Country]
		if g == nil {
			g = &GeoCountry{Country: z.Country, FetchedAt: z.FetchedAt}
			by[z.Country] = g
		}
		if z.Family == 4 {
			g.IPv4 = z.Count
		} else {
			g.IPv6 = z.Count
		}
		if z.FetchedAt.Before(g.FetchedAt) {
			g.FetchedAt = z.FetchedAt
		}
	}
	out := []GeoCountry{}
	for _, c := range chosen {
		if g := by[c]; g != nil {
			out = append(out, *g)
		}
	}
	return out, nil
}

// geoRequest fills in country blocking; in allow mode a chosen country
// without networks yet leaves it out, as it would shut everyone else out.
func (s *Service) geoRequest(ctx context.Context, cfg fwcfg.Config) (mode string, v4, v6 []string, err error) {
	if cfg.Geo.Mode == "" {
		return "", nil, nil, nil
	}
	have, err := s.geoCountries(ctx, cfg.Geo.Countries)
	if err != nil {
		return "", nil, nil, err
	}
	ready := 0
	for _, g := range have {
		if g.IPv4 > 0 {
			ready++
		}
	}
	if cfg.Geo.Mode == "allow" && ready < len(cfg.Geo.Countries) {
		return "", nil, nil, nil
	}
	v4, v6, err = store.GeoNetworks(ctx, s.db.R, cfg.Geo.Countries)
	if err != nil {
		return "", nil, nil, err
	}
	if len(v4)+len(v6) > agent.MaxGeoNetworks {
		return "", nil, nil, fmt.Errorf("the countries have %d networks, more than %d", len(v4)+len(v6), agent.MaxGeoNetworks)
	}
	return cfg.Geo.Mode, v4, v6, nil
}
