package serversettings

import (
	"context"
	"errors"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// WebGlobal are the server-wide web server settings (ADM-WEB-02) and the
// PHP-FPM pool defaults (ADM-WEB-06).
type WebGlobal struct {
	// Apache
	Timeout              int    `json:"timeout"`
	KeepAlive            bool   `json:"keep_alive"`
	KeepAliveTimeout     int    `json:"keep_alive_timeout"`
	MaxKeepAliveRequests int    `json:"max_keep_alive_requests"`
	MaxRequestWorkers    int    `json:"max_request_workers"`
	HTTP2                bool   `json:"http2"`
	Compression          bool   `json:"compression"`
	Nosniff              bool   `json:"nosniff"`
	FrameOptions         string `json:"frame_options"`
	ReferrerPolicy       string `json:"referrer_policy"`
	HideVersion          bool   `json:"hide_version"`
	// PHP-FPM pools
	PM               string `json:"pm"`                // ondemand, dynamic or static
	MaxChildren      int    `json:"max_children"`      // 0: from each package's process limit
	IdleTimeout      int    `json:"idle_timeout"`      // seconds (ondemand)
	MaxRequests      int    `json:"max_requests"`      // per worker before it restarts
	TerminateTimeout int    `json:"terminate_timeout"` // seconds; 0: no limit
}

const webGlobalKey = "web.global"

// DefaultWebGlobal is what the server does before the admin saves anything.
var DefaultWebGlobal = WebGlobal{
	Timeout: agent.DefaultApacheGlobal.Timeout, KeepAlive: true, KeepAliveTimeout: 5, MaxKeepAliveRequests: 100, MaxRequestWorkers: 150,
	Compression: true, PM: agent.PMOndemand, IdleTimeout: 30, MaxRequests: 500,
}

func (g WebGlobal) apache() agent.ApacheGlobal {
	return agent.ApacheGlobal{
		Timeout: g.Timeout, KeepAlive: g.KeepAlive, KeepAliveTimeout: g.KeepAliveTimeout, MaxKeepAliveRequests: g.MaxKeepAliveRequests,
		MaxRequestWorkers: g.MaxRequestWorkers, HTTP2: g.HTTP2, Compression: g.Compression, Nosniff: g.Nosniff,
		FrameOptions: g.FrameOptions, ReferrerPolicy: g.ReferrerPolicy, HideVersion: g.HideVersion,
	}
}

type pool struct{ PM, MaxChildren, IdleTimeout, MaxRequests, TerminateTimeout any }

func (g WebGlobal) pool() pool {
	return pool{g.PM, g.MaxChildren, g.IdleTimeout, g.MaxRequests, g.TerminateTimeout}
}

// Web returns the saved settings, or the defaults.
func (s *Service) Web(ctx context.Context) WebGlobal {
	g := DefaultWebGlobal
	if err := s.db.GetSetting(ctx, webGlobalKey, &g); err != nil && !errors.Is(err, store.ErrNotFound) {
		return DefaultWebGlobal
	}
	return g
}

// PoolDefaults are the pool settings sites get (for the domains service).
func (s *Service) PoolDefaults(ctx context.Context) (pm string, maxChildren, idle, maxRequests, terminate uint32) {
	g := s.Web(ctx)
	return g.PM, uint32(max(g.MaxChildren, 0)), uint32(max(g.IdleTimeout, 0)), uint32(max(g.MaxRequests, 0)), uint32(max(g.TerminateTimeout, 0)) //nolint:gosec // G115: validated small
}

// GetWeb returns the web server settings (admins).
func (s *Service) GetWeb(ctx context.Context, p *auth.Principal) (WebGlobal, error) {
	if err := admin(p); err != nil {
		return WebGlobal{}, err
	}
	return s.Web(ctx), nil
}

// SetWeb saves the web server settings: Apache's are written and reloaded
// at once (rolled back if Apache refuses them); changed pool defaults apply
// every site again.
func (s *Service) SetWeb(ctx context.Context, c auth.Client, p *auth.Principal, in WebGlobal) (WebGlobal, error) {
	if err := admin(p); err != nil {
		return WebGlobal{}, err
	}
	if err := agent.CheckApacheGlobal(in.apache()); err != nil {
		return WebGlobal{}, badField("web", err.Error())
	}
	switch {
	case !slices.Contains([]string{agent.PMOndemand, agent.PMDynamic, agent.PMStatic}, in.PM):
		return WebGlobal{}, badField("pm", "ondemand, dynamic or static")
	case in.MaxChildren < 0 || in.MaxChildren > 200:
		return WebGlobal{}, badField("max_children", "0 (from each package) to 200")
	case in.IdleTimeout < 1 || in.IdleTimeout > 3600:
		return WebGlobal{}, badField("idle_timeout", "1 to 3600 seconds")
	case in.MaxRequests < 1 || in.MaxRequests > 100000:
		return WebGlobal{}, badField("max_requests", "1 to 100000")
	case in.TerminateTimeout < 0 || in.TerminateTimeout > 3600:
		return WebGlobal{}, badField("terminate_timeout", "0 (no limit) to 3600 seconds")
	}
	old := s.Web(ctx)
	a := in.apache()
	if _, err := s.agent.WebGlobalSet(ctx, &agentv1.WebGlobalSetRequest{
		Timeout: int32(a.Timeout), KeepAlive: a.KeepAlive, KeepAliveTimeout: int32(a.KeepAliveTimeout), //nolint:gosec // G115: validated small
		MaxKeepAliveRequests: int32(a.MaxKeepAliveRequests), MaxRequestWorkers: int32(a.MaxRequestWorkers), Http2: a.HTTP2, //nolint:gosec // G115: validated small
		Compression: a.Compression, Nosniff: a.Nosniff, FrameOptions: a.FrameOptions, ReferrerPolicy: a.ReferrerPolicy, HideVersion: a.HideVersion,
	}); err != nil {
		return WebGlobal{}, agentErr(err)
	}
	if err := s.db.SetSetting(ctx, webGlobalKey, in); err != nil {
		return WebGlobal{}, err
	}
	if err := s.audit.Record(ctx, event(c, p, "server.web", "", map[string]any{"settings": in})); err != nil {
		return WebGlobal{}, err
	}
	if old.pool() != in.pool() && s.applyAll != nil {
		if _, err := s.applyAll(ctx, p.Login.ID); err != nil {
			return WebGlobal{}, err
		}
	}
	return in, nil
}

const webIncludeKey = "web.include"

// WebInclude are the admin's custom Apache directives for every website
// (ADM-WEB-03).
type WebInclude struct {
	Content string `json:"content"`
}

// GetWebInclude returns the global custom directives (admins).
func (s *Service) GetWebInclude(ctx context.Context, p *auth.Principal) (WebInclude, error) {
	if err := admin(p); err != nil {
		return WebInclude{}, err
	}
	var v WebInclude
	if err := s.db.GetSetting(ctx, webIncludeKey, &v); err != nil && !errors.Is(err, store.ErrNotFound) {
		return WebInclude{}, err
	}
	return v, nil
}

// SetWebInclude writes the global custom directives; Apache must accept
// them or nothing changes.
func (s *Service) SetWebInclude(ctx context.Context, c auth.Client, p *auth.Principal, in WebInclude) (WebInclude, error) {
	if err := admin(p); err != nil {
		return WebInclude{}, err
	}
	in.Content = strings.TrimSpace(strings.ReplaceAll(in.Content, "\r\n", "\n"))
	if err := agent.CheckWebInclude(in.Content); err != nil {
		return WebInclude{}, badField("content", err.Error())
	}
	if _, err := s.agent.WebIncludeSet(ctx, &agentv1.WebIncludeSetRequest{Content: in.Content}); err != nil {
		if status.Code(err) == codes.InvalidArgument {
			return WebInclude{}, badField("content", status.Convert(err).Message())
		}
		return WebInclude{}, agentErr(err)
	}
	if err := s.db.SetSetting(ctx, webIncludeKey, in); err != nil {
		return WebInclude{}, err
	}
	if err := s.audit.Record(ctx, event(c, p, "server.web_include", "", map[string]any{"bytes": len(in.Content)})); err != nil {
		return WebInclude{}, err
	}
	return in, nil
}
