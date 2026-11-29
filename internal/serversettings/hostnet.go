package serversettings

import (
	"context"
	"time"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/auth"
)

// Resolvers are the DNS resolvers the server itself uses (ADM-SRV-03).
type Resolvers struct {
	Configured []string `json:"configured"` // none: the system's (DHCP, cloud image)
	InUse      []string `json:"in_use"`
}

// Resolvers returns the server's resolvers.
func (s *Service) Resolvers(ctx context.Context, p *auth.Principal) (Resolvers, error) {
	if err := admin(p); err != nil {
		return Resolvers{}, err
	}
	r, err := s.agent.ResolversGet(ctx, &agentv1.ResolversGetRequest{})
	if err != nil {
		return Resolvers{}, agentErr(err)
	}
	return Resolvers{Configured: nonNil(r.GetConfigured()), InUse: nonNil(r.GetInUse())}, nil
}

// SetResolvers makes the server use these resolvers (none: the system's).
func (s *Service) SetResolvers(ctx context.Context, c auth.Client, p *auth.Principal, servers []string) (Resolvers, error) {
	if err := admin(p); err != nil {
		return Resolvers{}, err
	}
	if err := agent.CheckResolvers(servers); err != nil {
		return Resolvers{}, badField("servers", err.Error())
	}
	res, err := s.agent.ResolversSet(ctx, &agentv1.ResolversSetRequest{Servers: servers})
	if err != nil {
		return Resolvers{}, agentErr(err)
	}
	if res.GetChanged() {
		_ = s.audit.Record(ctx, event(c, p, "server.resolvers", "", map[string]any{"servers": servers}))
	}
	return s.Resolvers(ctx, p)
}

// TimeSync is the clock's network time (ADM-SRV-04).
type TimeSync struct {
	Enabled      bool      `json:"enabled"`
	Synchronized bool      `json:"synchronized"`
	Available    bool      `json:"available"` // a network time service is installed
	Server       string    `json:"server"`
	Address      string    `json:"address"`
	Poll         string    `json:"poll"`
	Servers      []string  `json:"servers"` // none: the system's
	Now          time.Time `json:"now"`
	Timezone     string    `json:"timezone"`
}

// TimeSync returns the clock's state.
func (s *Service) TimeSync(ctx context.Context, p *auth.Principal) (TimeSync, error) {
	if err := admin(p); err != nil {
		return TimeSync{}, err
	}
	t, err := s.agent.TimeSyncGet(ctx, &agentv1.TimeSyncGetRequest{})
	if err != nil {
		return TimeSync{}, agentErr(err)
	}
	return TimeSync{
		Enabled: t.GetEnabled(), Synchronized: t.GetSynchronized(), Available: t.GetCanNtp(), Server: t.GetServer(), Address: t.GetAddress(),
		Poll: t.GetPoll(), Servers: nonNil(t.GetServers()), Now: time.Unix(t.GetNowUnix(), 0).UTC(), Timezone: t.GetTimezone(),
	}, nil
}

// SetTimeSync turns network time on or off and sets its servers.
func (s *Service) SetTimeSync(ctx context.Context, c auth.Client, p *auth.Principal, enabled bool, servers []string) (TimeSync, error) {
	if err := admin(p); err != nil {
		return TimeSync{}, err
	}
	if err := agent.CheckNTPServers(servers); err != nil {
		return TimeSync{}, badField("servers", err.Error())
	}
	res, err := s.agent.TimeSyncSet(ctx, &agentv1.TimeSyncSetRequest{Enabled: enabled, Servers: servers})
	if err != nil {
		return TimeSync{}, agentErr(err)
	}
	if res.GetChanged() {
		_ = s.audit.Record(ctx, event(c, p, "server.time", "", map[string]any{"enabled": enabled, "servers": servers}))
	}
	return s.TimeSync(ctx, p)
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}
