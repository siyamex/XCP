package agentrpc

import (
	"context"
	"sync"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// Resource use of the accounts (ADM-SVC-06, USR-DASH-09, ADR-0073).

// ResourceSample implements agentv1.AgentServiceServer.
func (s *Server) ResourceSample(_ context.Context, _ *agentv1.ResourceSampleRequest) (*agentv1.ResourceSampleResponse, error) {
	got, ok := (&agent.Resources{}).Sample()
	out := &agentv1.ResourceSampleResponse{Available: ok}
	for _, r := range got {
		out.Accounts = append(out.Accounts, &agentv1.AccountResources{
			Username: r.Username, CpuUsec: r.CPUUsec, ThrottledUsec: r.ThrottledUsec, MemBytes: r.MemBytes, MemHits: r.MemHits, OomKills: r.OOMKills,
			Pids: r.Pids, PidHits: r.PidHits, ReadBytes: r.ReadBytes, WriteBytes: r.WriteBytes,
			MemLimitBytes: r.MemLimitBytes, PidLimit: r.PidLimit, CpuQuotaMicros: r.CPUQuotaMicros,
		})
	}
	return out, nil
}

// fakeResources is what the fake agent says the accounts have used.
type fakeResources struct {
	mu       sync.Mutex
	accounts []*agentv1.AccountResources
	off      bool
}

// SetResources sets the counters the fake reports (tests).
func (f *Fake) SetResources(accounts ...*agentv1.AccountResources) {
	f.resources.mu.Lock()
	defer f.resources.mu.Unlock()
	f.resources.accounts = accounts
}

// SetResourcesUnavailable makes the fake say the host has no cgroups to read (tests).
func (f *Fake) SetResourcesUnavailable(off bool) {
	f.resources.mu.Lock()
	defer f.resources.mu.Unlock()
	f.resources.off = off
}

// ResourceSample implements Client.
func (f *Fake) ResourceSample(context.Context, *agentv1.ResourceSampleRequest, ...grpc.CallOption) (*agentv1.ResourceSampleResponse, error) {
	f.resources.mu.Lock()
	defer f.resources.mu.Unlock()
	if f.resources.off {
		return &agentv1.ResourceSampleResponse{}, nil
	}
	return &agentv1.ResourceSampleResponse{Available: true, Accounts: f.resources.accounts}, nil
}
