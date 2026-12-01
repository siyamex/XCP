package agentrpc

import (
	"context"
	"os"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// WebFrontSet implements agentv1.AgentServiceServer.
func (s *Server) WebFrontSet(ctx context.Context, req *agentv1.WebFrontSetRequest) (*agentv1.WebFrontSetResponse, error) {
	changed, err := s.Web.SetFront(ctx, req.GetMode())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.WebFrontSetResponse{Changed: changed}, nil
}

// WebFrontGet implements agentv1.AgentServiceServer.
func (s *Server) WebFrontGet(ctx context.Context, _ *agentv1.WebFrontGetRequest) (*agentv1.WebFrontGetResponse, error) {
	r := &agentv1.WebFrontGetResponse{Mode: s.Web.Front()}
	if _, err := os.Stat(agent.NginxBin); err == nil {
		r.NginxInstalled = true
		if st, err := s.Web.Services.Status(ctx, agent.NginxUnit); err == nil {
			r.NginxState = st.ActiveState
		}
	}
	return r, nil
}

// WebFrontSet implements Client.
func (f *Fake) WebFrontSet(_ context.Context, req *agentv1.WebFrontSetRequest, _ ...grpc.CallOption) (*agentv1.WebFrontSetResponse, error) {
	if req.GetMode() != agent.FrontApache && req.GetMode() != agent.FrontNginx {
		return nil, fakeInvalid(agent.ErrInvalidRequest)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("WebFrontSet %s", req.GetMode())
	changed := f.front != req.GetMode()
	f.front = req.GetMode()
	return &agentv1.WebFrontSetResponse{Changed: changed}, nil
}

// WebFrontGet implements Client.
func (f *Fake) WebFrontGet(_ context.Context, _ *agentv1.WebFrontGetRequest, _ ...grpc.CallOption) (*agentv1.WebFrontGetResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	mode, state := f.front, "inactive"
	if mode == "" {
		mode = agent.FrontApache
	}
	if mode == agent.FrontNginx {
		state = "active"
	}
	return &agentv1.WebFrontGetResponse{Mode: mode, NginxInstalled: true, NginxState: state}, nil
}
