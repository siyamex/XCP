package agentrpc

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// ConfigOverrideList implements agentv1.AgentServiceServer.
func (s *Server) ConfigOverrideList(_ context.Context, _ *agentv1.ConfigOverrideListRequest) (*agentv1.ConfigOverrideListResponse, error) {
	out := &agentv1.ConfigOverrideListResponse{}
	for _, i := range s.Overrides.List() {
		out.Items = append(out.Items, &agentv1.ConfigOverride{Id: i.ID, Path: i.Path, Installed: i.Installed, Size: int64(i.Size)})
	}
	return out, nil
}

// ConfigOverrideGet implements agentv1.AgentServiceServer.
func (s *Server) ConfigOverrideGet(_ context.Context, req *agentv1.ConfigOverrideGetRequest) (*agentv1.ConfigOverrideGetResponse, error) {
	c, err := s.Overrides.Get(req.GetId())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.ConfigOverrideGetResponse{Content: c}, nil
}

// ConfigOverrideSet implements agentv1.AgentServiceServer.
func (s *Server) ConfigOverrideSet(ctx context.Context, req *agentv1.ConfigOverrideSetRequest) (*agentv1.ConfigOverrideSetResponse, error) {
	changed, err := s.Overrides.Set(ctx, req.GetId(), req.GetContent())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.ConfigOverrideSetResponse{Changed: changed}, nil
}

// SetOverrideFailure makes the fake's next ConfigOverrideSet fail its check with this output.
func (f *Fake) SetOverrideFailure(output string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.overrideFail = output
}

// overrideTargets are what the fake offers.
var overrideTargets = []string{"sshd", "dovecot", "php-8.3"}

// ConfigOverrideList implements Client.
func (f *Fake) ConfigOverrideList(_ context.Context, _ *agentv1.ConfigOverrideListRequest, _ ...grpc.CallOption) (*agentv1.ConfigOverrideListResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := &agentv1.ConfigOverrideListResponse{}
	for _, id := range overrideTargets {
		out.Items = append(out.Items, &agentv1.ConfigOverride{Id: id, Path: "/etc/fake/" + id, Installed: id != "dovecot", Size: int64(len(f.overrides[id]))})
	}
	return out, nil
}

// ConfigOverrideGet implements Client.
func (f *Fake) ConfigOverrideGet(_ context.Context, req *agentv1.ConfigOverrideGetRequest, _ ...grpc.CallOption) (*agentv1.ConfigOverrideGetResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !contains(overrideTargets, req.GetId()) {
		return nil, fakeInvalid(agent.ErrInvalidRequest)
	}
	return &agentv1.ConfigOverrideGetResponse{Content: f.overrides[req.GetId()]}, nil
}

// ConfigOverrideSet implements Client: it keeps the text, or refuses it when SetOverrideFailure was called.
func (f *Fake) ConfigOverrideSet(_ context.Context, req *agentv1.ConfigOverrideSetRequest, _ ...grpc.CallOption) (*agentv1.ConfigOverrideSetResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !contains(overrideTargets, req.GetId()) {
		return nil, fakeInvalid(agent.ErrInvalidRequest)
	}
	if err := agent.CheckOverride(req.GetContent()); err != nil {
		return nil, fakeInvalid(err)
	}
	if f.overrideFail != "" {
		out := f.overrideFail
		f.overrideFail = ""
		return nil, status.Error(codes.FailedPrecondition, (&agent.ValidationFailedError{Output: out}).Error())
	}
	if f.overrides == nil {
		f.overrides = map[string]string{}
	}
	changed := f.overrides[req.GetId()] != req.GetContent()
	f.overrides[req.GetId()] = req.GetContent()
	f.record("ConfigOverrideSet %s %d", req.GetId(), len(req.GetContent()))
	return &agentv1.ConfigOverrideSetResponse{Changed: changed}, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
