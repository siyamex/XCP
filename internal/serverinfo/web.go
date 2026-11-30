package serverinfo

import (
	"context"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// ApacheStatus is the web server's status from mod_status (ADM-WEB-07).
type ApacheStatus struct {
	Available     bool           `json:"available"`
	MPM           string         `json:"mpm"`
	UptimeSeconds int64          `json:"uptime_seconds"`
	TotalAccesses int64          `json:"total_accesses"`
	TotalBytes    int64          `json:"total_bytes"`
	ReqPerSec     float64        `json:"req_per_sec"`
	BytesPerSec   float64        `json:"bytes_per_sec"`
	BusyWorkers   int32          `json:"busy_workers"`
	IdleWorkers   int32          `json:"idle_workers"`
	Connections   int32          `json:"connections"`
	Slots         int32          `json:"slots"`
	States        map[string]int `json:"states"`
}

// SiteTraffic is a domain's web traffic over the period.
type SiteTraffic struct {
	Domain   string `json:"domain"`
	Username string `json:"username"`
	Bytes    int64  `json:"bytes"`
}

// WebStatus is the web server status page.
type WebStatus struct {
	Apache   ApacheStatus  `json:"apache"`
	Days     int           `json:"days"`
	TopSites []SiteTraffic `json:"top_sites"`
}

const topSites = 10

// WebStatus reports the web server's status and the sites with the most
// traffic over the last days (1 to 90; today included).
func (s *Service) WebStatus(ctx context.Context, p *auth.Principal, days int) (WebStatus, error) {
	if err := admin(p); err != nil {
		return WebStatus{}, err
	}
	if days < 1 || days > 90 {
		return WebStatus{}, &validate.Error{Field: "days", Code: validate.CodeFormat, Message: "1 to 90"}
	}
	r, err := s.agent.ApacheStatus(ctx, &agentv1.ApacheStatusRequest{})
	if err != nil {
		return WebStatus{}, err
	}
	out := WebStatus{Days: days, TopSites: []SiteTraffic{}, Apache: ApacheStatus{
		Available: r.GetAvailable(), MPM: r.GetMpm(), UptimeSeconds: r.GetUptimeSeconds(), TotalAccesses: r.GetTotalAccesses(),
		TotalBytes: r.GetTotalKbytes() * 1024, ReqPerSec: r.GetReqPerSec(), BytesPerSec: r.GetBytesPerSec(),
		BusyWorkers: r.GetBusyWorkers(), IdleWorkers: r.GetIdleWorkers(), Connections: r.GetConnections(), Slots: r.GetSlots(),
		States: map[string]int{},
	}}
	for k, v := range r.GetStates() {
		out.Apache.States[k] = int(v)
	}
	now := s.Now().UTC()
	first := now.AddDate(0, 0, 1-days).Format(time.DateOnly)
	top, err := store.TopSites(ctx, s.db.R, first, now.Format(time.DateOnly), topSites)
	if err != nil {
		return out, err
	}
	for _, t := range top {
		out.TopSites = append(out.TopSites, SiteTraffic{Domain: t.Domain, Username: t.Username, Bytes: t.Bytes})
	}
	return out, nil
}
