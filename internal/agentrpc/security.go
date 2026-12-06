package agentrpc

import (
	"context"
	"sync"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// Security advisor (ADM-SEC-06, ADR-0068).

// SecurityState implements agentv1.AgentServiceServer.
func (s *Server) SecurityState(ctx context.Context, _ *agentv1.SecurityStateRequest) (*agentv1.SecurityStateResponse, error) {
	st, err := s.HostConfig.SecurityState(ctx, s.Accounts.CompilerBinaries())
	if err != nil {
		return nil, s.toStatus(err)
	}
	return &agentv1.SecurityStateResponse{
		SshKnown: st.SSHKnown, SshRootLogin: st.SSHRootLogin, SshPasswordAuth: st.SSHPasswordAuth, RootHasKeys: st.RootHasKeys,
		CompilersOpen: st.CompilersOpen, CompilersChecked: int32(st.CompilersChecked), //nolint:gosec // G115: a count of files
		PostfixInstalled: st.PostfixInstalled, PostfixKnown: st.PostfixKnown, MyNetworks: st.MyNetworks, RelayRestrictions: st.RelayRestrict, RecipientRestrictions: st.RecipientRestrict,
		PhpVersions: s.Web.PHPVersions(),
	}, nil
}

// fakeSecurity is what the fake agent says about the server.
type fakeSecurity struct {
	mu    sync.Mutex
	state *agentv1.SecurityStateResponse
}

// SetSecurityState sets what the fake reports (tests); nil: a safe server.
func (f *Fake) SetSecurityState(r *agentv1.SecurityStateResponse) {
	f.security.mu.Lock()
	defer f.security.mu.Unlock()
	f.security.state = r
}

// SecurityState implements Client.
func (f *Fake) SecurityState(context.Context, *agentv1.SecurityStateRequest, ...grpc.CallOption) (*agentv1.SecurityStateResponse, error) {
	f.security.mu.Lock()
	defer f.security.mu.Unlock()
	if f.security.state != nil {
		return f.security.state, nil
	}
	return &agentv1.SecurityStateResponse{
		SshKnown: true, SshRootLogin: "prohibit-password", SshPasswordAuth: false, RootHasKeys: true, CompilersChecked: 3,
		PostfixInstalled: true, PostfixKnown: true, MyNetworks: "127.0.0.0/8 [::1]/128", RelayRestrictions: "permit_mynetworks, permit_sasl_authenticated, reject_unauth_destination",
		PhpVersions: []string{"8.4"},
	}, nil
}
