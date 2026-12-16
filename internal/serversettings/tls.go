package serversettings

import (
	"context"
	"errors"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// TLS are the websites' TLS settings (ADM-SSL-04). They are written with
// the web server settings, to the same file.
type TLS struct {
	Profile        string `json:"profile"` // "": Ubuntu's; intermediate or modern
	OCSPStapling   bool   `json:"ocsp_stapling"`
	HSTSMaxAgeDays int    `json:"hsts_max_age_days"` // 0: no default HSTS
	HSTSSubdomains bool   `json:"hsts_subdomains"`
}

const tlsKey = "web.tls"

// TLSSettings returns the saved TLS settings, or Ubuntu's.
func (s *Service) TLSSettings(ctx context.Context) TLS {
	var t TLS
	if err := s.db.GetSetting(ctx, tlsKey, &t); err != nil && !errors.Is(err, store.ErrNotFound) {
		return TLS{}
	}
	return t
}

// pushApache sends the web server and TLS settings to the agent, which
// writes, checks and reloads them together.
func (s *Service) pushApache(ctx context.Context, g WebGlobal, t TLS) error {
	a := g.apache()
	_, err := s.agent.WebGlobalSet(ctx, &agentv1.WebGlobalSetRequest{
		Timeout: int32(a.Timeout), KeepAlive: a.KeepAlive, KeepAliveTimeout: int32(a.KeepAliveTimeout), //nolint:gosec // G115: validated small
		MaxKeepAliveRequests: int32(a.MaxKeepAliveRequests), MaxRequestWorkers: int32(a.MaxRequestWorkers), Http2: a.HTTP2, //nolint:gosec // G115: validated small
		Compression: a.Compression, Nosniff: a.Nosniff, FrameOptions: a.FrameOptions, ReferrerPolicy: a.ReferrerPolicy, HideVersion: a.HideVersion,
		TlsProfile: t.Profile, OcspStapling: t.OCSPStapling, HstsMaxAgeDays: int32(t.HSTSMaxAgeDays), HstsSubdomains: t.HSTSSubdomains, //nolint:gosec // G115: validated small
	})
	if err != nil {
		return agentErr(err)
	}
	return nil
}

// GetTLS returns the TLS settings (admins).
func (s *Service) GetTLS(ctx context.Context, p *auth.Principal) (TLS, error) {
	if err := admin(p); err != nil {
		return TLS{}, err
	}
	return s.TLSSettings(ctx), nil
}

// SetTLS saves the TLS settings; Apache is checked and reloaded.
func (s *Service) SetTLS(ctx context.Context, c auth.Client, p *auth.Principal, in TLS) (TLS, error) {
	if err := admin(p); err != nil {
		return TLS{}, err
	}
	g := agent.DefaultApacheGlobal
	g.TLSProfile, g.OCSPStapling, g.HSTSMaxAgeDays, g.HSTSSubdomains = in.Profile, in.OCSPStapling, in.HSTSMaxAgeDays, in.HSTSSubdomains
	if err := agent.CheckApacheGlobal(g); err != nil {
		return TLS{}, badField("tls", err.Error())
	}
	if err := s.pushApache(ctx, s.Web(ctx), in); err != nil {
		return TLS{}, err
	}
	if err := s.db.SetSetting(ctx, tlsKey, in); err != nil {
		return TLS{}, err
	}
	if err := s.audit.Record(ctx, event(c, p, "server.tls", "", map[string]any{"settings": in})); err != nil {
		return TLS{}, err
	}
	s.syncAfterChange(ctx, "tls")
	return in, nil
}
