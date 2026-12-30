package agentrpc

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

var canonicals = map[agentv1.Canonical]string{
	agentv1.Canonical_CANONICAL_UNSPECIFIED: "",
	agentv1.Canonical_CANONICAL_WWW:         agent.CanonicalWWW,
	agentv1.Canonical_CANONICAL_BARE:        agent.CanonicalBare,
}

func siteFrom(req *agentv1.SiteApplyRequest) agent.Site {
	s := agent.Site{
		Username: req.GetUsername(), UID: req.GetUid(),
		PHPVersion: req.GetPhpVersion(), Suspended: req.GetSuspended(), UserDir: req.GetUserdir(),
		PM: req.GetPm(), IdleTimeout: req.GetIdleTimeout(), MaxRequests: req.GetMaxRequests(), TerminateTimeout: req.GetTerminateTimeout(), Include: req.GetInclude(), MaxChildren: req.GetMaxChildren(), UploadMB: req.GetUploadMaxMb(), PHPEnable: req.GetPhpEnable(), PHPDisable: req.GetPhpDisable(),
		Addresses: req.GetAddresses(),
	}
	for _, v := range req.GetVhosts() {
		c, ok := canonicals[v.GetCanonical()]
		if !ok {
			c = "unknown" // refused by agent.CheckSite
		}
		vh := agent.Vhost{PreviewHost: v.GetPreviewHost(), Name: v.GetName(), DocRoot: v.GetDocRoot(), Canonical: c, ForceHTTPS: v.GetForceHttps(), PHPVersion: v.GetPhpVersion(), PHPIni: v.GetPhpIni(), Include: v.GetInclude(), AppPort: int(v.GetAppPort()), WAF: v.GetWaf(), WAFOff: wafOff(v.GetWafDisabled())}
		if t := v.GetTls(); t != nil {
			vh.TLS = &agent.TLS{CertPEM: t.GetCertPem(), KeyPEM: t.GetKeyPem()}
		}
		for _, r := range v.GetRedirects() {
			vh.Redirects = append(vh.Redirects, agent.Redirect{
				Path: r.GetPath(), Target: r.GetTarget(), Code: int(r.GetCode()), KeepPath: r.GetKeepPath(),
			})
		}
		if w := v.GetWeb(); w != nil {
			vh.Web = agent.WebOptions{
				ErrorPages: w.GetErrorPages(), Blocked: w.GetBlocked(), Compress: w.GetCompress(), Microcache: w.GetMicrocache(),
				Hotlink: agent.Hotlink{Enabled: w.GetHotlink(), Hosts: w.GetHotlinkHosts(), Extensions: w.GetHotlinkExts(), AllowEmpty: w.GetHotlinkAllowEmpty()},
			}
			for _, d := range w.GetProtectedDirs() {
				pd := agent.ProtectedDir{Path: d.GetPath(), Realm: d.GetRealm()}
				for _, u := range d.GetUsers() {
					pd.Users = append(pd.Users, agent.HtUser{Name: u.GetName(), Hash: u.GetHash()})
				}
				vh.Web.ProtectedDirs = append(vh.Web.ProtectedDirs, pd)
			}
			for _, r := range w.GetCacheRules() {
				vh.Web.CacheRules = append(vh.Web.CacheRules, agent.CacheRule{Extensions: r.GetExts(), Days: int(r.GetDays())})
			}
			vh.Web.Indexes = w.GetIndexes()
			for _, r := range w.GetMimeTypes() {
				vh.Web.MimeTypes = append(vh.Web.MimeTypes, agent.MimeType{Extensions: r.GetExts(), Type: r.GetType()})
			}
			for _, e := range w.GetEnv() {
				vh.Web.Env = append(vh.Web.Env, agent.EnvVar{Name: e.GetName(), Value: e.GetValue()})
			}
			for _, r := range w.GetHandlers() {
				vh.Web.Handlers = append(vh.Web.Handlers, agent.Handler{Extensions: r.GetExts(), Handler: r.GetHandler()})
			}
			if m := w.GetMaintenance(); m != nil {
				vh.Web.Maintenance = agent.Maintenance{
					Enabled: m.GetEnabled(), Title: m.GetTitle(), Message: m.GetMessage(), RetryMinutes: int(m.GetRetryMinutes()), Allow: m.GetAllow(),
					HTML: m.GetHtml(), From: m.GetFrom(), Until: m.GetUntil(),
				}
			}
			if h := w.GetHsts(); h != nil {
				vh.Web.HSTS = agent.HSTS{Enabled: h.GetEnabled(), MaxAgeDays: int(h.GetMaxAgeDays()), Subdomains: h.GetSubdomains(), Preload: h.GetPreload()}
			}
		}
		s.Vhosts = append(s.Vhosts, vh)
	}
	return s
}

// SiteApply implements agentv1.AgentServiceServer.
func (s *Server) SiteApply(ctx context.Context, req *agentv1.SiteApplyRequest) (*agentv1.SiteApplyResponse, error) {
	res, err := s.Web.Apply(ctx, siteFrom(req))
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.SiteApplyResponse{Changed: res.Changed, PhpVersion: res.PHPVersion}, nil
}

// SiteRemove implements agentv1.AgentServiceServer.
func (s *Server) SiteRemove(ctx context.Context, req *agentv1.SiteRemoveRequest) (*agentv1.SiteRemoveResponse, error) {
	changed, err := s.Web.Remove(ctx, req.GetUsername())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.SiteRemoveResponse{Changed: changed}, nil
}

// PHPVersions implements agentv1.AgentServiceServer.
func (s *Server) PHPVersions(context.Context, *agentv1.PHPVersionsRequest) (*agentv1.PHPVersionsResponse, error) {
	return &agentv1.PHPVersionsResponse{Versions: s.Web.PHPVersions(), Installable: s.Web.InstallablePHP()}, nil
}

// PHPInstall implements agentv1.AgentServiceServer.
func (s *Server) PHPInstall(ctx context.Context, req *agentv1.PHPInstallRequest) (*agentv1.PHPInstallResponse, error) {
	out, err := s.Web.InstallPHP(ctx, req.GetVersion())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.PHPInstallResponse{Output: out}, nil
}

// PHPRemove implements agentv1.AgentServiceServer.
func (s *Server) PHPRemove(ctx context.Context, req *agentv1.PHPRemoveRequest) (*agentv1.PHPRemoveResponse, error) {
	out, err := s.Web.RemovePHP(ctx, req.GetVersion())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.PHPRemoveResponse{Output: out}, nil
}

// WebGlobalFrom converts the global web settings from the agent protocol.
func WebGlobalFrom(r *agentv1.WebGlobalSetRequest) agent.ApacheGlobal {
	return agent.ApacheGlobal{
		Timeout: int(r.GetTimeout()), KeepAlive: r.GetKeepAlive(), KeepAliveTimeout: int(r.GetKeepAliveTimeout()),
		MaxKeepAliveRequests: int(r.GetMaxKeepAliveRequests()), MaxRequestWorkers: int(r.GetMaxRequestWorkers()), HTTP2: r.GetHttp2(),
		Compression: r.GetCompression(), Nosniff: r.GetNosniff(), FrameOptions: r.GetFrameOptions(), ReferrerPolicy: r.GetReferrerPolicy(),
		HideVersion: r.GetHideVersion(), TLSProfile: r.GetTlsProfile(), OCSPStapling: r.GetOcspStapling(),
		HSTSMaxAgeDays: int(r.GetHstsMaxAgeDays()), HSTSSubdomains: r.GetHstsSubdomains(),
	}
}

// WebGlobalSet implements agentv1.AgentServiceServer.
func (s *Server) WebGlobalSet(ctx context.Context, req *agentv1.WebGlobalSetRequest) (*agentv1.WebGlobalSetResponse, error) {
	changed, err := s.Web.SetApacheGlobal(ctx, WebGlobalFrom(req))
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.WebGlobalSetResponse{Changed: changed}, nil
}

// ApacheStatusTo converts the web server's status to the agent protocol.
func ApacheStatusTo(st agent.ApacheStatus) *agentv1.ApacheStatusResponse {
	states := map[string]int32{}
	for k, v := range st.States {
		states[k] = int32(v) //nolint:gosec // G115: worker counts
	}
	return &agentv1.ApacheStatusResponse{
		Available: st.Available, Mpm: st.MPM, UptimeSeconds: int64(st.Uptime.Seconds()), TotalAccesses: st.TotalAccesses,
		TotalKbytes: st.TotalKB, ReqPerSec: st.ReqPerSec, BytesPerSec: st.BytesPerSec,
		BusyWorkers: int32(st.BusyWorkers), IdleWorkers: int32(st.IdleWorkers), Connections: int32(st.Connections), //nolint:gosec // G115: worker counts
		Slots: int32(st.Slots), States: states, //nolint:gosec // G115: worker counts
	}
}

// WebIncludeSet implements agentv1.AgentServiceServer.
func (s *Server) WebIncludeSet(ctx context.Context, req *agentv1.WebIncludeSetRequest) (*agentv1.WebIncludeSetResponse, error) {
	changed, err := s.Web.SetWebInclude(ctx, req.GetContent())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.WebIncludeSetResponse{Changed: changed}, nil
}

// ApacheStatus implements agentv1.AgentServiceServer.
func (s *Server) ApacheStatus(ctx context.Context, _ *agentv1.ApacheStatusRequest) (*agentv1.ApacheStatusResponse, error) {
	st, err := s.Web.ApacheStatus(ctx)
	if err != nil {
		return nil, s.toStatus(err)
	}
	return ApacheStatusTo(st), nil
}

func logRotateFrom(l *agentv1.LogRotate) agent.LogRotate {
	return agent.LogRotate{Frequency: l.GetFrequency(), Keep: int(l.GetKeep()), Compress: l.GetCompress(), MaxSizeMB: int(l.GetMaxSizeMb())}
}

// LogRotationFrom converts the log rotation settings from the agent protocol.
func LogRotationFrom(r *agentv1.LogRotationSetRequest) agent.LogRotation {
	return agent.LogRotation{
		Web: logRotateFrom(r.GetWeb()), FTP: logRotateFrom(r.GetFtp()), Mail: logRotateFrom(r.GetMail()),
		JournalMaxMB: int(r.GetJournalMaxMb()), JournalDays: int(r.GetJournalDays()),
	}
}

// LogRotationSet implements agentv1.AgentServiceServer.
func (s *Server) LogRotationSet(ctx context.Context, req *agentv1.LogRotationSetRequest) (*agentv1.LogRotationSetResponse, error) {
	changed, err := s.HostConfig.SetLogRotation(ctx, LogRotationFrom(req))
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.LogRotationSetResponse{Changed: changed}, nil
}

// UserDirSet implements agentv1.AgentServiceServer.
func (s *Server) UserDirSet(ctx context.Context, req *agentv1.UserDirSetRequest) (*agentv1.UserDirSetResponse, error) {
	changed, err := s.Web.SetUserDir(ctx, req.GetEnabled())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.UserDirSetResponse{Changed: changed}, nil
}

// PHPGlobalIniGet implements agentv1.AgentServiceServer.
func (s *Server) PHPGlobalIniGet(_ context.Context, req *agentv1.PHPGlobalIniGetRequest) (*agentv1.PHPGlobalIniGetResponse, error) {
	v, err := s.Web.GlobalPHPIni(req.GetVersion())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.PHPGlobalIniGetResponse{Values: v, Keys: agent.GlobalPHPIniKeys()}, nil
}

// PHPGlobalIniSet implements agentv1.AgentServiceServer.
func (s *Server) PHPGlobalIniSet(ctx context.Context, req *agentv1.PHPGlobalIniSetRequest) (*agentv1.PHPGlobalIniSetResponse, error) {
	changed, err := s.Web.SetGlobalPHPIni(ctx, req.GetVersion(), req.GetValues())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.PHPGlobalIniSetResponse{Changed: changed}, nil
}

// fakeSites is the fake agent's view of web sites.
type fakeSites struct {
	mu    sync.Mutex
	sites map[string]agent.Site
}

// FakePHPVersions are the PHP versions the fake agent reports as installed.
var FakePHPVersions = []string{"8.2", "8.3"}

// Site returns the fake site of an account, for tests.
func (f *Fake) Site(username string) (agent.Site, bool) {
	f.sites.mu.Lock()
	defer f.sites.mu.Unlock()
	s, ok := f.sites.sites[username]
	return s, ok
}

// SiteApply implements Client.
func (f *Fake) SiteApply(_ context.Context, req *agentv1.SiteApplyRequest, _ ...grpc.CallOption) (*agentv1.SiteApplyResponse, error) {
	f.mu.Lock()
	site := siteFrom(req)
	names := make([]string, len(site.Vhosts))
	for i, v := range site.Vhosts {
		names[i] = v.Name
	}
	f.record("SiteApply %s %v php=%q suspended=%v", req.GetUsername(), names, req.GetPhpVersion(), req.GetSuspended())
	f.mu.Unlock()
	if err := agent.CheckSite(site); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if strings.Contains(site.Include, "Bogus") || slices.ContainsFunc(site.Vhosts, func(v agent.Vhost) bool { return strings.Contains(v.Include, "Bogus") }) {
		return nil, status.Error(codes.FailedPrecondition, "apachectl -t: Invalid command 'Bogus'")
	}
	if site.PHPVersion == "" {
		site.PHPVersion = FakePHPVersions[len(FakePHPVersions)-1]
	}
	if !slices.Contains(FakePHPVersions, site.PHPVersion) {
		return nil, status.Errorf(codes.InvalidArgument, "PHP %s is not installed", site.PHPVersion)
	}
	f.sites.mu.Lock()
	defer f.sites.mu.Unlock()
	if f.sites.sites == nil {
		f.sites.sites = map[string]agent.Site{}
	}
	f.sites.sites[site.Username] = site
	return &agentv1.SiteApplyResponse{Changed: true, PhpVersion: site.PHPVersion}, nil
}

// SiteRemove implements Client.
func (f *Fake) SiteRemove(_ context.Context, req *agentv1.SiteRemoveRequest, _ ...grpc.CallOption) (*agentv1.SiteRemoveResponse, error) {
	f.mu.Lock()
	f.record("SiteRemove %s", req.GetUsername())
	f.mu.Unlock()
	f.sites.mu.Lock()
	defer f.sites.mu.Unlock()
	_, ok := f.sites.sites[req.GetUsername()]
	delete(f.sites.sites, req.GetUsername())
	return &agentv1.SiteRemoveResponse{Changed: ok}, nil
}

// WebGlobalSet implements Client.
func (f *Fake) WebGlobalSet(_ context.Context, req *agentv1.WebGlobalSetRequest, _ ...grpc.CallOption) (*agentv1.WebGlobalSetResponse, error) {
	if err := agent.CheckApacheGlobal(WebGlobalFrom(req)); err != nil {
		return nil, fakeInvalid(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("WebGlobalSet http2=%v workers=%d", req.GetHttp2(), req.GetMaxRequestWorkers())
	return &agentv1.WebGlobalSetResponse{Changed: true}, nil
}

// WebIncludeSet implements Client: "Bogus" stands for directives Apache refuses.
func (f *Fake) WebIncludeSet(_ context.Context, req *agentv1.WebIncludeSetRequest, _ ...grpc.CallOption) (*agentv1.WebIncludeSetResponse, error) {
	if err := agent.CheckWebInclude(req.GetContent()); err != nil {
		return nil, fakeInvalid(err)
	}
	if strings.Contains(req.GetContent(), "Bogus") {
		return nil, status.Error(codes.FailedPrecondition, "apachectl -t: Invalid command 'Bogus'")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("WebIncludeSet %d bytes", len(req.GetContent()))
	return &agentv1.WebIncludeSetResponse{Changed: true}, nil
}

// ApacheStatus implements Client: a quiet server with two busy workers.
func (f *Fake) ApacheStatus(_ context.Context, _ *agentv1.ApacheStatusRequest, _ ...grpc.CallOption) (*agentv1.ApacheStatusResponse, error) {
	return &agentv1.ApacheStatusResponse{
		Available: true, Mpm: "event", UptimeSeconds: 3600, TotalAccesses: 1200, TotalKbytes: 4096, ReqPerSec: 0.33, BytesPerSec: 1165,
		BusyWorkers: 2, IdleWorkers: 48, Slots: 50, States: map[string]int32{"writing": 1, "keepalive": 1, "waiting": 48},
	}, nil
}

// LogRotationSet implements Client.
func (f *Fake) LogRotationSet(_ context.Context, req *agentv1.LogRotationSetRequest, _ ...grpc.CallOption) (*agentv1.LogRotationSetResponse, error) {
	if err := agent.CheckLogRotation(LogRotationFrom(req)); err != nil {
		return nil, fakeInvalid(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("LogRotationSet web=%s/%d journal=%d", req.GetWeb().GetFrequency(), req.GetWeb().GetKeep(), req.GetJournalMaxMb())
	return &agentv1.LogRotationSetResponse{Changed: true}, nil
}

// UserDirSet implements Client.
func (f *Fake) UserDirSet(_ context.Context, req *agentv1.UserDirSetRequest, _ ...grpc.CallOption) (*agentv1.UserDirSetResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("UserDirSet %v", req.GetEnabled())
	return &agentv1.UserDirSetResponse{Changed: true}, nil
}

// PHPGlobalIniGet implements Client.
func (f *Fake) PHPGlobalIniGet(_ context.Context, req *agentv1.PHPGlobalIniGetRequest, _ ...grpc.CallOption) (*agentv1.PHPGlobalIniGetResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Contains(FakePHPVersions, req.GetVersion()) {
		return nil, status.Error(codes.InvalidArgument, "PHP "+req.GetVersion()+" is not installed")
	}
	return &agentv1.PHPGlobalIniGetResponse{Values: maps.Clone(f.phpGlobal[req.GetVersion()]), Keys: agent.GlobalPHPIniKeys()}, nil
}

// PHPGlobalIniSet implements Client.
func (f *Fake) PHPGlobalIniSet(_ context.Context, req *agentv1.PHPGlobalIniSetRequest, _ ...grpc.CallOption) (*agentv1.PHPGlobalIniSetResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("PHPGlobalIniSet %s (%d)", req.GetVersion(), len(req.GetValues()))
	if !slices.Contains(FakePHPVersions, req.GetVersion()) {
		return nil, status.Error(codes.InvalidArgument, "PHP "+req.GetVersion()+" is not installed")
	}
	if err := agent.CheckGlobalPHPIni(req.GetValues()); err != nil {
		return nil, fakeInvalid(err)
	}
	if f.phpGlobal == nil {
		f.phpGlobal = map[string]map[string]string{}
	}
	f.phpGlobal[req.GetVersion()] = maps.Clone(req.GetValues())
	return &agentv1.PHPGlobalIniSetResponse{Changed: true}, nil
}

// PHPVersions implements Client.
func (f *Fake) PHPVersions(context.Context, *agentv1.PHPVersionsRequest, ...grpc.CallOption) (*agentv1.PHPVersionsResponse, error) {
	return &agentv1.PHPVersionsResponse{Versions: slices.Clone(FakePHPVersions), Installable: []string{"8.2", "8.3", "8.4", "8.5"}}, nil
}

// PHPInstall implements Client; the Fake's versions stay as they are.
func (f *Fake) PHPInstall(_ context.Context, req *agentv1.PHPInstallRequest, _ ...grpc.CallOption) (*agentv1.PHPInstallResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("PHPInstall %s", req.GetVersion())
	return &agentv1.PHPInstallResponse{Output: "fake"}, nil
}

// PHPRemove implements Client.
func (f *Fake) PHPRemove(_ context.Context, req *agentv1.PHPRemoveRequest, _ ...grpc.CallOption) (*agentv1.PHPRemoveResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("PHPRemove %s", req.GetVersion())
	return &agentv1.PHPRemoveResponse{Output: "fake"}, nil
}
