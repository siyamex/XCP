package stats

import (
	"context"
	"slices"
	"strconv"
	"sync"
	"time"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// VisitorCache is how long a visitor report is kept before it is made again.
const VisitorCache = 10 * time.Minute

type report struct {
	html []byte
	at   time.Time
}

type reportCache struct {
	mu sync.Mutex
	m  map[string]report
}

func (c *reportCache) get(key string, now time.Time) ([]byte, time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.m[key]
	if !ok || now.Sub(r.at) > VisitorCache {
		return nil, time.Time{}, false
	}
	return r.html, r.at, true
}

func (c *reportCache) put(key string, html []byte, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]report{}
	}
	for k, r := range c.m { // stale ones go; few accounts look at once
		if now.Sub(r.at) > VisitorCache {
			delete(c.m, k)
		}
	}
	c.m[key] = report{html, now}
}

var visitorReports reportCache

// VisitorReport returns the GoAccess HTML report of an account's visitors
// (USR-STAT-02, ADR-0049): of one of its domains or all ("") in the last
// days (1 to 31; the logs keep about two weeks). It is made at most every
// ten minutes; fresh asks for a new one now. at is when it was made.
func (s *Service) VisitorReport(ctx context.Context, p *auth.Principal, accountID, domain string, days int, fresh bool) (html []byte, at time.Time, err error) {
	a, _, err := s.access(ctx, p, accountID, FeatureStats)
	if err != nil {
		return nil, time.Time{}, err
	}
	if days < 1 || days > agent.VisitorMaxDays {
		return nil, time.Time{}, &validate.Error{Field: "days", Code: validate.CodeOutOfRange, Message: "1 to 31"}
	}
	if domain != "" {
		ds, err := s.db.ListDomains(ctx, a.ID)
		if err != nil {
			return nil, time.Time{}, err
		}
		if !slices.ContainsFunc(ds, func(d store.Domain) bool { return d.Name == domain }) {
			return nil, time.Time{}, &validate.Error{Field: "domain", Code: validate.CodeFormat, Message: "not one of the account's domains"}
		}
	}
	key := a.ID + "|" + domain + "|" + strconv.Itoa(days)
	now := s.Now()
	if !fresh {
		if html, at, ok := visitorReports.get(key, now); ok {
			return html, at, nil
		}
	}
	res, err := s.agent.VisitorReport(ctx, &agentv1.VisitorReportRequest{Username: a.Username, Domain: domain, Days: int32(days)}, //nolint:gosec // G115: 1..31
		grpc.MaxCallRecvMsgSize(agent.VisitorMaxReport+(1<<20)))
	if err != nil {
		return nil, time.Time{}, err
	}
	visitorReports.put(key, res.GetHtml(), now)
	return res.GetHtml(), now, nil
}
