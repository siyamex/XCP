package agentrpc

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// BackupInspect implements agentv1.AgentServiceServer.
func (s *Server) BackupInspect(_ context.Context, req *agentv1.BackupInspectRequest) (*agentv1.BackupInspectResponse, error) {
	plan, err := s.Backups.Inspect(req.GetUsername(), req.GetFile())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.BackupInspectResponse{AccountJson: plan.AccountJSON, Databases: plan.Databases, Files: plan.Files, Bytes: plan.Bytes, PanelVersion: plan.Panel}, nil
}

// BackupRestoreHome implements agentv1.AgentServiceServer.
func (s *Server) BackupRestoreHome(ctx context.Context, req *agentv1.BackupRestoreRequest) (*agentv1.BackupRestoreHomeResponse, error) {
	var n int64
	var err error
	if len(req.GetPaths()) > 0 {
		n, err = s.Backups.RestorePaths(ctx, req.GetUsername(), req.GetFile(), req.GetPaths(), req.GetOverwrite())
	} else {
		n, err = s.Backups.RestoreHome(ctx, req.GetUsername(), req.GetFile())
		if err == nil && len(req.GetCalendars()) > 0 { // the mailboxes' calendars and address books (ADR-0165)
			var c int64
			c, err = s.Backups.RestoreCalendars(ctx, req.GetUsername(), req.GetFile(), req.GetCalendars())
			n += c
		}
	}
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.BackupRestoreHomeResponse{Entries: n}, nil
}

// BackupList implements agentv1.AgentServiceServer.
func (s *Server) BackupList(_ context.Context, req *agentv1.BackupListRequest) (*agentv1.BackupListResponse, error) {
	l, err := s.Backups.List(req.GetUsername(), req.GetFile(), req.GetDir())
	if err != nil {
		return nil, s.toStatus(err)
	}
	out := &agentv1.BackupListResponse{Truncated: l.Truncated, Databases: l.Databases, Parts: l.Parts}
	for _, e := range l.Entries {
		out.Entries = append(out.Entries, &agentv1.BackupListEntry{Name: e.Name, Dir: e.Dir, Size: e.Size, ModifiedUnix: e.Modified.Unix(), Link: e.Link})
	}
	return out, nil
}

// BackupRestoreDatabases implements agentv1.AgentServiceServer.
func (s *Server) BackupRestoreDatabases(ctx context.Context, req *agentv1.BackupRestoreRequest) (*agentv1.BackupRestoreDatabasesResponse, error) {
	ctx = agent.WithMySQLServer(ctx, req.GetMysqlServer())
	dbs, err := s.Backups.RestoreDatabases(ctx, req.GetUsername(), req.GetFile(), s.MySQL, req.GetDatabases())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.BackupRestoreDatabasesResponse{Databases: dbs}, nil
}

// HostnameSet implements agentv1.AgentServiceServer.
func (s *Server) HostnameSet(ctx context.Context, req *agentv1.HostnameSetRequest) (*agentv1.HostnameSetResponse, error) {
	if err := s.HostConfig.SetHostname(ctx, req.GetHostname()); err != nil {
		return nil, s.toStatus(err)
	}
	if err := s.Web.SetServerName(ctx, req.GetHostname()); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.HostnameSetResponse{}, nil
}

// RootKeysList implements agentv1.AgentServiceServer.
func (s *Server) RootKeysList(context.Context, *agentv1.RootKeysListRequest) (*agentv1.RootKeysListResponse, error) {
	ks, err := s.HostConfig.RootKeys()
	if err != nil {
		return nil, s.toStatus(err)
	}
	out := &agentv1.RootKeysListResponse{}
	for _, k := range ks {
		out.Keys = append(out.Keys, &agentv1.RootKey{Type: k.Type, Comment: k.Comment, Fingerprint: k.Fingerprint, Options: k.Options})
	}
	return out, nil
}

// RootKeyAdd implements agentv1.AgentServiceServer.
func (s *Server) RootKeyAdd(_ context.Context, req *agentv1.RootKeyAddRequest) (*agentv1.RootKeyAddResponse, error) {
	fp, added, err := s.HostConfig.AddRootKey(req.GetKey())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.RootKeyAddResponse{Fingerprint: fp, Added: added}, nil
}

// RootKeyRemove implements agentv1.AgentServiceServer.
func (s *Server) RootKeyRemove(_ context.Context, req *agentv1.RootKeyRemoveRequest) (*agentv1.RootKeyRemoveResponse, error) {
	if err := s.HostConfig.RemoveRootKey(req.GetFingerprint()); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.RootKeyRemoveResponse{}, nil
}

// RootPasswordSet implements agentv1.AgentServiceServer.
func (s *Server) RootPasswordSet(ctx context.Context, req *agentv1.RootPasswordSetRequest) (*agentv1.RootPasswordSetResponse, error) {
	if err := s.HostConfig.SetRootPassword(ctx, req.GetPassword()); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.RootPasswordSetResponse{}, nil
}

// ResolversGet implements agentv1.AgentServiceServer.
func (s *Server) ResolversGet(context.Context, *agentv1.ResolversGetRequest) (*agentv1.ResolversGetResponse, error) {
	r := s.HostConfig.Resolvers()
	return &agentv1.ResolversGetResponse{Configured: r.Configured, InUse: r.InUse}, nil
}

// ResolversSet implements agentv1.AgentServiceServer.
func (s *Server) ResolversSet(ctx context.Context, req *agentv1.ResolversSetRequest) (*agentv1.ResolversSetResponse, error) {
	changed, err := s.HostConfig.SetResolvers(ctx, req.GetServers())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.ResolversSetResponse{Changed: changed}, nil
}

// TimeSyncGet implements agentv1.AgentServiceServer.
func (s *Server) TimeSyncGet(ctx context.Context, _ *agentv1.TimeSyncGetRequest) (*agentv1.TimeSyncGetResponse, error) {
	t, err := s.HostConfig.TimeSync(ctx)
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.TimeSyncGetResponse{
		Enabled: t.Enabled, Synchronized: t.Synchronized, CanNtp: t.CanNTP, Server: t.Server, Address: t.Address, Poll: t.Poll,
		Servers: t.Servers, NowUnix: t.Now.Unix(), Timezone: t.Timezone,
	}, nil
}

// TimeSyncSet implements agentv1.AgentServiceServer.
func (s *Server) TimeSyncSet(ctx context.Context, req *agentv1.TimeSyncSetRequest) (*agentv1.TimeSyncSetResponse, error) {
	changed, err := s.HostConfig.SetTimeSync(ctx, req.GetEnabled(), req.GetServers())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.TimeSyncSetResponse{Changed: changed}, nil
}

// TimezoneSet implements agentv1.AgentServiceServer.
func (s *Server) TimezoneSet(ctx context.Context, req *agentv1.TimezoneSetRequest) (*agentv1.TimezoneSetResponse, error) {
	if err := s.HostConfig.SetTimezone(ctx, req.GetTimezone()); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.TimezoneSetResponse{}, nil
}

// OSUpdatesSet implements agentv1.AgentServiceServer.
func (s *Server) OSUpdatesSet(ctx context.Context, req *agentv1.OSUpdatesSetRequest) (*agentv1.OSUpdatesSetResponse, error) {
	changed, err := s.HostConfig.SetOSUpdates(ctx, req.GetEnabled())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.OSUpdatesSetResponse{Changed: changed}, nil
}

// SSHSettingsSet implements agentv1.AgentServiceServer.
func (s *Server) SSHSettingsSet(ctx context.Context, req *agentv1.SSHSettingsSetRequest) (*agentv1.SSHSettingsSetResponse, error) {
	changed, err := s.HostConfig.SetSSHD(ctx, agent.SSHSettings{PasswordAuth: req.GetPasswordAuth(), RootLogin: req.GetRootLogin()})
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.SSHSettingsSetResponse{Changed: changed}, nil
}

// ServerReboot implements agentv1.AgentServiceServer.
func (s *Server) ServerReboot(ctx context.Context, req *agentv1.ServerRebootRequest) (*agentv1.ServerRebootResponse, error) {
	if err := s.HostConfig.Reboot(ctx, req.GetForce()); err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.ServerRebootResponse{}, nil
}

// fakeHost is the fake agent's host settings.
type fakeHost struct {
	mu       sync.Mutex
	hostname string
	timezone string
	osAuto   bool
	reboots  []bool // force flags

	resolvers, ntpServers []string
	ntpOff                bool
	rootKeys              [][2]string // fingerprint, comment
}

// Host returns the host settings the fake agent was given, for tests.
func (f *Fake) Host() (hostname, timezone string, osAuto bool, reboots []bool) {
	f.host.mu.Lock()
	defer f.host.mu.Unlock()
	return f.host.hostname, f.host.timezone, f.host.osAuto, append([]bool(nil), f.host.reboots...)
}

// BackupInspect implements Client: the fake keeps only account.json.
func (f *Fake) BackupInspect(_ context.Context, req *agentv1.BackupInspectRequest, _ ...grpc.CallOption) (*agentv1.BackupInspectResponse, error) {
	f.recordf("BackupInspect %s %s", req.GetUsername(), req.GetFile())
	if err := agent.CheckBackupFile(req.GetUsername(), req.GetFile()); err != nil {
		return nil, fakeInvalid(err)
	}
	f.backups.mu.Lock()
	defer f.backups.mu.Unlock()
	c, ok := f.backups.files[req.GetUsername()][req.GetFile()]
	if !ok {
		return nil, fakeNotFound("no such backup")
	}
	return &agentv1.BackupInspectResponse{AccountJson: bytes.TrimLeft(c, "#"), PanelVersion: "fake"}, nil
}

// BackupRestoreHome implements Client.
func (f *Fake) BackupRestoreHome(_ context.Context, req *agentv1.BackupRestoreRequest, _ ...grpc.CallOption) (*agentv1.BackupRestoreHomeResponse, error) {
	if len(req.GetPaths()) > 0 {
		if _, err := agent.CleanRestorePaths(req.GetPaths()); err != nil {
			return nil, fakeInvalid(err)
		}
		f.recordf("BackupRestoreHome %s %s paths=%s overwrite=%v", req.GetUsername(), req.GetFile(), strings.Join(req.GetPaths(), ","), req.GetOverwrite())
		return &agentv1.BackupRestoreHomeResponse{Entries: int64(len(req.GetPaths()))}, nil
	}
	f.recordf("BackupRestoreHome %s %s", req.GetUsername(), req.GetFile())
	return &agentv1.BackupRestoreHomeResponse{Entries: 1}, nil
}

// BackupRestoreDatabases implements Client.
func (f *Fake) BackupRestoreDatabases(_ context.Context, req *agentv1.BackupRestoreRequest, _ ...grpc.CallOption) (*agentv1.BackupRestoreDatabasesResponse, error) {
	f.recordf("BackupRestoreDatabases %s %s %s", req.GetUsername(), req.GetFile(), strings.Join(req.GetDatabases(), ","))
	return &agentv1.BackupRestoreDatabasesResponse{Databases: req.GetDatabases()}, nil
}

// BackupList implements Client: a fixed tree, for tests.
func (f *Fake) BackupList(_ context.Context, req *agentv1.BackupListRequest, _ ...grpc.CallOption) (*agentv1.BackupListResponse, error) {
	if err := agent.CheckBackupFile(req.GetUsername(), req.GetFile()); err != nil {
		return nil, fakeInvalid(err)
	}
	out := &agentv1.BackupListResponse{Databases: []string{req.GetUsername() + "_shop"}}
	switch strings.Trim(req.GetDir(), "/") {
	case "":
		out.Entries = []*agentv1.BackupListEntry{{Name: "mail", Dir: true}, {Name: "public_html", Dir: true}, {Name: ".bashrc", Size: 10}}
	case "public_html":
		out.Entries = []*agentv1.BackupListEntry{{Name: "index.html", Size: 42}}
	}
	return out, nil
}

// HostnameSet implements Client.
func (f *Fake) HostnameSet(_ context.Context, req *agentv1.HostnameSetRequest, _ ...grpc.CallOption) (*agentv1.HostnameSetResponse, error) {
	f.recordf("HostnameSet %s", req.GetHostname())
	f.host.mu.Lock()
	defer f.host.mu.Unlock()
	f.host.hostname = req.GetHostname()
	return &agentv1.HostnameSetResponse{}, nil
}

// TimezoneSet implements Client.
func (f *Fake) TimezoneSet(_ context.Context, req *agentv1.TimezoneSetRequest, _ ...grpc.CallOption) (*agentv1.TimezoneSetResponse, error) {
	f.recordf("TimezoneSet %s", req.GetTimezone())
	f.host.mu.Lock()
	defer f.host.mu.Unlock()
	f.host.timezone = req.GetTimezone()
	return &agentv1.TimezoneSetResponse{}, nil
}

// RootKeysList implements Client.
func (f *Fake) RootKeysList(context.Context, *agentv1.RootKeysListRequest, ...grpc.CallOption) (*agentv1.RootKeysListResponse, error) {
	f.host.mu.Lock()
	defer f.host.mu.Unlock()
	out := &agentv1.RootKeysListResponse{}
	for _, k := range f.host.rootKeys {
		out.Keys = append(out.Keys, &agentv1.RootKey{Type: "ssh-ed25519", Comment: k[1], Fingerprint: k[0]})
	}
	return out, nil
}

// RootKeyAdd implements Client.
func (f *Fake) RootKeyAdd(_ context.Context, req *agentv1.RootKeyAddRequest, _ ...grpc.CallOption) (*agentv1.RootKeyAddResponse, error) {
	key, fp, err := agent.CleanSSHKey(req.GetKey())
	if err != nil {
		return nil, fakeInvalid(err)
	}
	f.recordf("RootKeyAdd %s", fp)
	f.host.mu.Lock()
	defer f.host.mu.Unlock()
	for _, k := range f.host.rootKeys {
		if k[0] == fp {
			return &agentv1.RootKeyAddResponse{Fingerprint: fp}, nil
		}
	}
	comment := ""
	if parts := strings.SplitN(key, " ", 3); len(parts) == 3 {
		comment = parts[2]
	}
	f.host.rootKeys = append(f.host.rootKeys, [2]string{fp, comment})
	return &agentv1.RootKeyAddResponse{Fingerprint: fp, Added: true}, nil
}

// RootKeyRemove implements Client.
func (f *Fake) RootKeyRemove(_ context.Context, req *agentv1.RootKeyRemoveRequest, _ ...grpc.CallOption) (*agentv1.RootKeyRemoveResponse, error) {
	f.recordf("RootKeyRemove %s", req.GetFingerprint())
	f.host.mu.Lock()
	defer f.host.mu.Unlock()
	for i, k := range f.host.rootKeys {
		if k[0] == req.GetFingerprint() {
			f.host.rootKeys = slices.Delete(f.host.rootKeys, i, i+1)
			return &agentv1.RootKeyRemoveResponse{}, nil
		}
	}
	return nil, status.Error(codes.InvalidArgument, "root has no key "+req.GetFingerprint())
}

// RootPasswordSet implements Client. The password is never recorded.
func (f *Fake) RootPasswordSet(_ context.Context, req *agentv1.RootPasswordSetRequest, _ ...grpc.CallOption) (*agentv1.RootPasswordSetResponse, error) {
	if err := agent.CheckRootPassword(req.GetPassword()); err != nil {
		return nil, fakeInvalid(err)
	}
	f.recordf("RootPasswordSet")
	return &agentv1.RootPasswordSetResponse{}, nil
}

// ResolversGet implements Client.
func (f *Fake) ResolversGet(context.Context, *agentv1.ResolversGetRequest, ...grpc.CallOption) (*agentv1.ResolversGetResponse, error) {
	f.host.mu.Lock()
	defer f.host.mu.Unlock()
	in := slices.Clone(f.host.resolvers)
	if len(in) == 0 {
		in = []string{"192.0.2.53"}
	}
	return &agentv1.ResolversGetResponse{Configured: slices.Clone(f.host.resolvers), InUse: in}, nil
}

// ResolversSet implements Client.
func (f *Fake) ResolversSet(_ context.Context, req *agentv1.ResolversSetRequest, _ ...grpc.CallOption) (*agentv1.ResolversSetResponse, error) {
	f.recordf("ResolversSet %v", req.GetServers())
	if err := agent.CheckResolvers(req.GetServers()); err != nil {
		return nil, fakeInvalid(err)
	}
	f.host.mu.Lock()
	defer f.host.mu.Unlock()
	f.host.resolvers = slices.Clone(req.GetServers())
	return &agentv1.ResolversSetResponse{Changed: true}, nil
}

// TimeSyncGet implements Client.
func (f *Fake) TimeSyncGet(context.Context, *agentv1.TimeSyncGetRequest, ...grpc.CallOption) (*agentv1.TimeSyncGetResponse, error) {
	f.host.mu.Lock()
	defer f.host.mu.Unlock()
	return &agentv1.TimeSyncGetResponse{
		Enabled: !f.host.ntpOff, Synchronized: !f.host.ntpOff, CanNtp: true, Server: "ntp.fake", Address: "192.0.2.123", Poll: "34min",
		Servers: slices.Clone(f.host.ntpServers), NowUnix: time.Now().Unix(), Timezone: f.host.timezone,
	}, nil
}

// TimeSyncSet implements Client.
func (f *Fake) TimeSyncSet(_ context.Context, req *agentv1.TimeSyncSetRequest, _ ...grpc.CallOption) (*agentv1.TimeSyncSetResponse, error) {
	f.recordf("TimeSyncSet %v %v", req.GetEnabled(), req.GetServers())
	if err := agent.CheckNTPServers(req.GetServers()); err != nil {
		return nil, fakeInvalid(err)
	}
	f.host.mu.Lock()
	defer f.host.mu.Unlock()
	f.host.ntpOff, f.host.ntpServers = !req.GetEnabled(), slices.Clone(req.GetServers())
	return &agentv1.TimeSyncSetResponse{Changed: true}, nil
}

// OSUpdatesSet implements Client.
func (f *Fake) OSUpdatesSet(_ context.Context, req *agentv1.OSUpdatesSetRequest, _ ...grpc.CallOption) (*agentv1.OSUpdatesSetResponse, error) {
	f.recordf("OSUpdatesSet %v", req.GetEnabled())
	f.host.mu.Lock()
	defer f.host.mu.Unlock()
	changed := f.host.osAuto != req.GetEnabled()
	f.host.osAuto = req.GetEnabled()
	return &agentv1.OSUpdatesSetResponse{Changed: changed}, nil
}

// SSHSettingsSet implements Client.
func (f *Fake) SSHSettingsSet(_ context.Context, req *agentv1.SSHSettingsSetRequest, _ ...grpc.CallOption) (*agentv1.SSHSettingsSetResponse, error) {
	f.recordf("SSHSettingsSet password=%v root=%s", req.GetPasswordAuth(), req.GetRootLogin())
	return &agentv1.SSHSettingsSetResponse{Changed: true}, nil
}

// ServerReboot implements Client.
func (f *Fake) ServerReboot(_ context.Context, req *agentv1.ServerRebootRequest, _ ...grpc.CallOption) (*agentv1.ServerRebootResponse, error) {
	f.recordf("ServerReboot force=%v", req.GetForce())
	f.host.mu.Lock()
	defer f.host.mu.Unlock()
	f.host.reboots = append(f.host.reboots, req.GetForce())
	return &agentv1.ServerRebootResponse{}, nil
}
