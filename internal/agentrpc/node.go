package agentrpc

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"log/slog"
	"os"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

// ControllerCN is the name in the certificate of the panel that manages a node. A node's agent takes calls from that certificate only, and
// only over mutual TLS: its socket is for the node's own xcp-api and root (ADR-0119).
const ControllerCN = "xcp-controller"

// NodeServerCreds is the transport of a node's network listener: TLS 1.3, the node's own certificate, and a client certificate that chains to
// the panel's authority is required.
func NodeServerCreds(certFile, keyFile, clientCAFile string) (credentials.TransportCredentials, error) {
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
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
		Certificates: []tls.Certificate{pair}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS13,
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
