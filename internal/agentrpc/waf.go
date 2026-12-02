package agentrpc

import (
	"context"
	"sync"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// The web application firewall (ADM-SEC-04, USR-WEB-10, ADR-0064).

func wafOff(ids []uint32) []int {
	out := make([]int, 0, len(ids))
	for _, id := range ids {
		out = append(out, int(id))
	}
	return out
}

// WAFStatus implements agentv1.AgentServiceServer.
func (s *Server) WAFStatus(context.Context, *agentv1.WAFStatusRequest) (*agentv1.WAFStatusResponse, error) {
	st := s.Web.WAFStatus()
	return &agentv1.WAFStatusResponse{Installed: st.Installed, CrsVersion: st.CRSVersion}, nil
}

// WAFLog implements agentv1.AgentServiceServer.
func (s *Server) WAFLog(_ context.Context, req *agentv1.WAFLogRequest) (*agentv1.WAFLogResponse, error) {
	entries, err := s.Web.WAFLog(req.GetHosts(), int(req.GetLimit()), req.GetAll())
	if err != nil {
		return nil, s.toStatus(err)
	}
	out := &agentv1.WAFLogResponse{}
	for _, e := range entries {
		pe := &agentv1.WAFLogEntry{Time: e.Time, Client: e.Client, Host: e.Host, Method: e.Method, Uri: e.URI, Status: int32(e.Status)} //nolint:gosec // G115: an HTTP status
		for _, r := range e.Rules {
			pe.Rules = append(pe.Rules, &agentv1.WAFRuleHit{Id: r.ID, Message: r.Message})
		}
		out.Entries = append(out.Entries, pe)
	}
	return out, nil
}

// fakeWAF is the fake's audit log.
type fakeWAF struct {
	mu      sync.Mutex
	entries []*agentv1.WAFLogEntry
}

// AddWAFEntry puts an entry in the fake's audit log (tests).
func (f *Fake) AddWAFEntry(e *agentv1.WAFLogEntry) {
	f.waf.mu.Lock()
	defer f.waf.mu.Unlock()
	f.waf.entries = append(f.waf.entries, e)
}

// WAFStatus implements Client.
func (f *Fake) WAFStatus(context.Context, *agentv1.WAFStatusRequest, ...grpc.CallOption) (*agentv1.WAFStatusResponse, error) {
	return &agentv1.WAFStatusResponse{Installed: true, CrsVersion: "3.3.5"}, nil
}

// WAFLog implements Client: it filters by host as the agent does.
func (f *Fake) WAFLog(_ context.Context, req *agentv1.WAFLogRequest, _ ...grpc.CallOption) (*agentv1.WAFLogResponse, error) {
	f.waf.mu.Lock()
	defer f.waf.mu.Unlock()
	want := map[string]bool{}
	for _, h := range req.GetHosts() {
		want[h] = true
	}
	out := &agentv1.WAFLogResponse{}
	for _, e := range f.waf.entries {
		if req.GetAll() || want[e.GetHost()] {
			out.Entries = append(out.Entries, e)
		}
	}
	return out, nil
}
