package agentrpc

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"log/slog"
	"os"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// ControllerCN is the name in the certificate of the panel that manages a node. A node's agent takes calls from that certificate only, and
// only over mutual TLS: its socket is for the node's own xcp-api and root (ADR-0119).
const ControllerCN = "xcp-controller"

// NodeServerCreds is the transport of a node's network listener: TLS 1.3, the node's own certificate, and a client certificate that chains to
// the panel's authority is required.
func NodeServerCreds(certFile, keyFile, clientCAFile string) (credentials.TransportCredentials, error) {
	rl := &reloader{cert: certFile, key: keyFile}
	if _, err := rl.get(nil); err != nil {
		return nil, err
	}
	ca, err := os.ReadFile(clientCAFile) //nolint:gosec // G304: the configured authority file
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("the client authority is not PEM")
	}
	return credentials.NewTLS(&tls.Config{
		GetCertificate: rl.get, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS13,
	}), nil
}

// controllerPeer checks who is on the other end of a TLS connection: a certificate the authority signed, for client use, named ControllerCN.
func controllerPeer(ctx context.Context) (string, error) {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return "", status.Error(codes.PermissionDenied, "no peer information")
	}
	ti, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok || len(ti.State.VerifiedChains) == 0 || len(ti.State.VerifiedChains[0]) == 0 {
		return "", status.Error(codes.PermissionDenied, "a client certificate is required")
	}
	leaf := ti.State.VerifiedChains[0][0]
	client := false
	for _, u := range leaf.ExtKeyUsage {
		client = client || u == x509.ExtKeyUsageClientAuth
	}
	if leaf.Subject.CommonName != ControllerCN || !client {
		return "", status.Error(codes.PermissionDenied, "caller not allowed")
	}
	return p.Addr.String(), nil
}

// NodeUnaryInterceptor lets the panel's certificate through and logs each call with the address it came from.
func NodeUnaryInterceptor(log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		from, err := controllerPeer(ctx)
		if err != nil {
			log.Warn("node call refused", "method", info.FullMethod, "err", err)
			return nil, err
		}
		start := time.Now()
		resp, err := handler(ctx, req)
		log.Info("agent call", "method", info.FullMethod, "from", from, "code", status.Code(err).String(), "duration", time.Since(start))
		return resp, err
	}
}

// NodeStreamInterceptor is NodeUnaryInterceptor for streams.
func NodeStreamInterceptor(log *slog.Logger) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		from, err := controllerPeer(ss.Context())
		if err != nil {
			log.Warn("node call refused", "method", info.FullMethod, "err", err)
			return err
		}
		start := time.Now()
		err = handler(srv, ss)
		log.Info("agent call", "method", info.FullMethod, "from", from, "code", status.Code(err).String(), "duration", time.Since(start))
		return err
	}
}

// reloader serves the certificate in the files, and loads it again when either file changed (a new certificate was installed): a node's agent
// is not restarted for that. A pair that does not load keeps the old one in use.
type reloader struct {
	cert, key string
	mu        sync.Mutex
	pair      *tls.Certificate
	seen      [2]time.Time
}

func (r *reloader) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var mt [2]time.Time
	for i, f := range []string{r.cert, r.key} {
		if fi, err := os.Stat(f); err == nil {
			mt[i] = fi.ModTime()
		}
	}
	if r.pair != nil && mt == r.seen {
		return r.pair, nil
	}
	pair, err := tls.LoadX509KeyPair(r.cert, r.key)
	if err != nil {
		if r.pair != nil {
			return r.pair, nil
		}
		return nil, err
	}
	r.pair, r.seen = &pair, mt
	return r.pair, nil
}

// NodeCerts are the files a node serves its agent with, and the authority that signs them.
type NodeCerts struct{ Cert, Key, CA string }

// Install replaces the node's certificate with a new one, after checking it is a pair, signed by the authority, for server use and not
// expired, so that a wrong push cannot lock the panel out. It returns when the certificate ends.
func (n *NodeCerts) Install(cert, key string) (time.Time, error) {
	if n == nil || n.Cert == "" {
		return time.Time{}, errors.New("this agent is not a node")
	}
	pair, err := tls.X509KeyPair([]byte(cert), []byte(key))
	if err != nil {
		return time.Time{}, err
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return time.Time{}, err
	}
	ca, err := os.ReadFile(n.CA)
	if err != nil {
		return time.Time{}, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return time.Time{}, errors.New("the authority is not PEM")
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		return time.Time{}, err
	}
	for _, f := range []struct{ path, data string }{{n.Key, key}, {n.Cert, cert}} { // the key first: a reload between the two keeps the old pair
		tmp := f.path + ".new"
		if err := os.WriteFile(tmp, []byte(f.data), 0o600); err != nil { //nolint:forbidigo // the node's own root-owned certificate files, not user content
			return time.Time{}, err
		}
		if err := os.Rename(tmp, f.path); err != nil {
			return time.Time{}, err
		}
	}
	return leaf.NotAfter, nil
}

// NodeCertInstall implements agentv1.AgentServiceServer.
func (s *Server) NodeCertInstall(_ context.Context, req *agentv1.NodeCertInstallRequest) (*agentv1.NodeCertInstallResponse, error) {
	end, err := s.NodeCerts.Install(req.GetCert(), req.GetKey())
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	return &agentv1.NodeCertInstallResponse{NotAfterUnix: end.Unix()}, nil
}

// NodeCertInstall implements Client: a fake is not a node.
func (f *Fake) NodeCertInstall(_ context.Context, req *agentv1.NodeCertInstallRequest, _ ...grpc.CallOption) (*agentv1.NodeCertInstallResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("NodeCertInstall %d bytes", len(req.GetCert()))
	return &agentv1.NodeCertInstallResponse{}, nil
}
