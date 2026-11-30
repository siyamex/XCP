package store

import (
	"context"
	"strings"
	"time"
)

// GeoZone is the networks of a country in one address family.
type GeoZone struct {
	Country   string
	Family    int // 4 or 6
	CIDRs     []string
	FetchedAt time.Time
}

// PutGeoZone stores a country's networks.
func PutGeoZone(ctx context.Context, q querier, z GeoZone) error {
	_, err := q.ExecContext(ctx, `INSERT INTO geoip_zones (country, family, cidrs, count, fetched_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (country, family) DO UPDATE SET cidrs = excluded.cidrs, count = excluded.count, fetched_at = excluded.fetched_at`,
		z.Country, z.Family, strings.Join(z.CIDRs, "\n"), len(z.CIDRs), FormatTime(z.FetchedAt))
	return err
}

// GeoZoneInfo is what is stored for a country, without its networks.
type GeoZoneInfo struct {
	Country   string
	Family    int
	Count     int
	FetchedAt time.Time
}

// GeoZoneInfos lists what is stored, by country.
func GeoZoneInfos(ctx context.Context, q querier) ([]GeoZoneInfo, error) {
	rows, err := q.QueryContext(ctx, `SELECT country, family, count, fetched_at FROM geoip_zones ORDER BY country, family`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GeoZoneInfo
	for rows.Next() {
		var z GeoZoneInfo
		var at string
		if err := rows.Scan(&z.Country, &z.Family, &z.Count, &at); err != nil {
			return nil, err
		}
		if z.FetchedAt, err = ParseTime(at); err != nil {
			return nil, err
		}
		out = append(out, z)
	}
	return out, rows.Err()
}

// GeoNetworks returns the stored networks of the countries, by family.
func GeoNetworks(ctx context.Context, q querier, countries []string) (v4, v6 []string, err error) {
	for _, c := range countries {
		rows, err := q.QueryContext(ctx, `SELECT family, cidrs FROM geoip_zones WHERE country = ?`, c)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var fam int
			var cidrs string
			if err := rows.Scan(&fam, &cidrs); err != nil {
				rows.Close()
				return nil, nil, err
			}
			if cidrs == "" {
				continue
			}
			if fam == 4 {
				v4 = append(v4, strings.Split(cidrs, "\n")...)
			} else {
				v6 = append(v6, strings.Split(cidrs, "\n")...)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
	}
	return v4, v6, nil
}
