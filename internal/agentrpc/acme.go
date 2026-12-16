package agentrpc

import (
	"context"
	"os"
	"regexp"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// DefaultChallengeDir is where Apache serves /.well-known/acme-challenge/ from on every machine xcp-install sets up.
const DefaultChallengeDir = "/var/www/xcp-acme"

var acmeTokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)

func (s *Server) challengeDir() string {
	if s.ChallengeDir != "" {
		return s.ChallengeDir
	}
	return DefaultChallengeDir
}

// ACMEChallengePut implements agentv1.AgentServiceServer: it publishes one HTTP-01 answer, for the controller's certificate of a domain this machine serves.
func (s *Server) ACMEChallengePut(_ context.Context, req *agentv1.ACMEChallengePutRequest) (*agentv1.ACMEChallengePutResponse, error) {
	if !acmeTokenRe.MatchString(req.GetToken()) || len(req.GetBody()) == 0 || len(req.GetBody()) > 4096 {
		return nil, status.Error(codes.InvalidArgument, "a token of 16 to 128 letters, digits, - and _, and a body of up to 4096 bytes")
	}
	root, err := os.OpenRoot(s.challengeDir())
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "challenge folder: "+err.Error())
	}
	defer root.Close()
	if err := root.WriteFile(req.GetToken(), []byte(req.GetBody()), 0o644); err != nil {
		return nil, status.Error(codes.Internal, "write the challenge: "+err.Error())
	}
	if err := root.Chmod(req.GetToken(), 0o644); err != nil { // the agent's umask must not hide it from Apache
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &agentv1.ACMEChallengePutResponse{}, nil
}

// ACMEChallengeRemove implements agentv1.AgentServiceServer; a token that is not there is not an error.
func (s *Server) ACMEChallengeRemove(_ context.Context, req *agentv1.ACMEChallengeRemoveRequest) (*agentv1.ACMEChallengeRemoveResponse, error) {
	if !acmeTokenRe.MatchString(req.GetToken()) {
		return nil, status.Error(codes.InvalidArgument, "a token of 16 to 128 letters, digits, - and _")
	}
	root, err := os.OpenRoot(s.challengeDir())
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "challenge folder: "+err.Error())
	}
	defer root.Close()
	if err := root.Remove(req.GetToken()); err != nil && !os.IsNotExist(err) {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &agentv1.ACMEChallengeRemoveResponse{}, nil
}

// fakeChallenges is what the Fake has published.
type fakeChallenges struct {
	mu sync.Mutex
	m  map[string]string
}

// ACMEChallengePut implements Client for tests.
func (f *Fake) ACMEChallengePut(_ context.Context, req *agentv1.ACMEChallengePutRequest, _ ...grpc.CallOption) (*agentv1.ACMEChallengePutResponse, error) {
	if !acmeTokenRe.MatchString(req.GetToken()) {
		return nil, status.Error(codes.InvalidArgument, "bad token")
	}
	f.acme.mu.Lock()
	defer f.acme.mu.Unlock()
	if f.acme.m == nil {
		f.acme.m = map[string]string{}
	}
	f.acme.m[req.GetToken()] = req.GetBody()
	return &agentv1.ACMEChallengePutResponse{}, nil
}

// ACMEChallengeRemove implements Client for tests.
func (f *Fake) ACMEChallengeRemove(_ context.Context, req *agentv1.ACMEChallengeRemoveRequest, _ ...grpc.CallOption) (*agentv1.ACMEChallengeRemoveResponse, error) {
	f.acme.mu.Lock()
	defer f.acme.mu.Unlock()
	delete(f.acme.m, req.GetToken())
	return &agentv1.ACMEChallengeRemoveResponse{}, nil
}

// Challenges returns the answers the Fake holds (a copy).
func (f *Fake) Challenges() map[string]string {
	f.acme.mu.Lock()
	defer f.acme.mu.Unlock()
	out := map[string]string{}
	for k, v := range f.acme.m {
		out[k] = v
	}
	return out
}
