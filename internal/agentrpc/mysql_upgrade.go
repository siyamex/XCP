package agentrpc

import (
	"context"
	"time"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// MySQLUpgradePlan implements agentv1.AgentServiceServer.
func (s *Server) MySQLUpgradePlan(ctx context.Context, _ *agentv1.MySQLUpgradePlanRequest) (*agentv1.MySQLUpgradePlanResponse, error) {
	p, err := s.MySQL.UpgradePlan(ctx)
	if err != nil {
		return nil, s.toStatus(err)
	}
	out := &agentv1.MySQLUpgradePlanResponse{Installed: p.Installed, Candidate: p.Candidate, Available: p.Available, DataMb: p.DataMB, FreeMb: p.FreeMB, BackupDir: p.BackupDir}
	for _, d := range p.Dumps {
		out.Dumps = append(out.Dumps, &agentv1.MySQLUpgradeDump{Name: d.Name, Bytes: d.Bytes, CreatedUnix: d.Created.Unix()})
	}
	return out, nil
}

// MySQLUpgradeBackup implements agentv1.AgentServiceServer.
func (s *Server) MySQLUpgradeBackup(ctx context.Context, _ *agentv1.MySQLUpgradeBackupRequest) (*agentv1.MySQLUpgradeBackupResponse, error) {
	d, err := s.MySQL.UpgradeBackup(ctx)
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.MySQLUpgradeBackupResponse{Name: d.Name, Bytes: d.Bytes}, nil
}

// MySQLUpgradeRun implements agentv1.AgentServiceServer.
func (s *Server) MySQLUpgradeRun(ctx context.Context, req *agentv1.MySQLUpgradeRunRequest) (*agentv1.MySQLUpgradeRunResponse, error) {
	r, err := s.MySQL.UpgradeRun(ctx, req.GetBackupName())
	if err != nil {
		return nil, s.toStatus(withOutput(err, r.Output))
	}
	return &agentv1.MySQLUpgradeRunResponse{From: r.From, To: r.To, PackagesUpgraded: r.PackagesUpgraded, Output: r.Output}, nil
}

// withOutput adds what the tools said to an error.
func withOutput(err error, out string) error {
	if out == "" {
		return err
	}
	return &agent.ValidationFailedError{Output: err.Error() + "\n" + out}
}

// FakeMariaDB is what the Fake's MariaDB upgrade works on: the version, and what the package sources offer.
type FakeMariaDB struct {
	Installed, Candidate string
	Dumps                []string
}

// SetMariaDBUpgrade sets the versions the Fake reports.
func (f *Fake) SetMariaDBUpgrade(installed, candidate string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mdb = &FakeMariaDB{Installed: installed, Candidate: candidate}
}

func (f *Fake) mariadb() *FakeMariaDB {
	if f.mdb == nil {
		f.mdb = &FakeMariaDB{Installed: "10.11.8-MariaDB-fake", Candidate: "10.11.8-MariaDB-fake"}
	}
	return f.mdb
}

// MySQLUpgradePlan implements Client.
func (f *Fake) MySQLUpgradePlan(context.Context, *agentv1.MySQLUpgradePlanRequest, ...grpc.CallOption) (*agentv1.MySQLUpgradePlanResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.mariadb()
	f.record("MySQLUpgradePlan")
	out := &agentv1.MySQLUpgradePlanResponse{Installed: m.Installed, Candidate: m.Candidate, Available: m.Candidate != m.Installed, DataMb: 100, FreeMb: 50000, BackupDir: agent.MySQLUpgradeDir}
	for _, d := range m.Dumps {
		out.Dumps = append(out.Dumps, &agentv1.MySQLUpgradeDump{Name: d, Bytes: 1000, CreatedUnix: time.Now().Unix()})
	}
	return out, nil
}

// MySQLUpgradeBackup implements Client.
func (f *Fake) MySQLUpgradeBackup(context.Context, *agentv1.MySQLUpgradeBackupRequest, ...grpc.CallOption) (*agentv1.MySQLUpgradeBackupResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.mariadb()
	f.record("MySQLUpgradeBackup")
	name := "all-databases-" + time.Now().UTC().Format("20060102T150405Z") + ".sql.gz"
	m.Dumps = append(m.Dumps, name)
	return &agentv1.MySQLUpgradeBackupResponse{Name: name, Bytes: 1000}, nil
}

// MySQLUpgradeRun implements Client: the installed version becomes the candidate.
func (f *Fake) MySQLUpgradeRun(_ context.Context, req *agentv1.MySQLUpgradeRunRequest, _ ...grpc.CallOption) (*agentv1.MySQLUpgradeRunResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.mariadb()
	f.record("MySQLUpgradeRun %s", req.GetBackupName())
	found := false
	for _, d := range m.Dumps {
		found = found || d == req.GetBackupName()
	}
	if !found {
		return nil, fakeInvalid(agent.ErrInvalidRequest)
	}
	from := m.Installed
	up := m.Candidate != m.Installed
	m.Installed = m.Candidate
	return &agentv1.MySQLUpgradeRunResponse{From: from, To: m.Installed, PackagesUpgraded: up, Output: "fake"}, nil
}
