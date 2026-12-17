package nodes

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
)

// Nodes behind NAT (ADR-0154): the node cannot be dialled, so it dials the panel and the panel's gRPC client uses that connection. The TLS between them is the usual one
// (the node proves itself with a client certificate that names it, the panel with a server certificate from the same authority); on top of it the roles of HTTP/2 are
// the other way round: the node serves the agent's calls, the panel makes them.

// reverseServerLife is how long a certificate of the panel's listener lives; it is made again when less than a week is left.
const reverseServerLife = 30 * 24 * time.Hour

type reverseState struct {
	mu    sync.Mutex
	inbox map[string]chan net.Conn
	cert  *tls.Certificate
	ends  time.Time
}

func (r *reverseState) box(id string) chan net.Conn {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.inbox == nil {
		r.inbox = map[string]chan net.Conn{}
	}
	ch, ok := r.inbox[id]
	if !ok {
		ch = make(chan net.Conn, 1)
		r.inbox[id] = ch
	}
	return ch
}

// offer puts a node's new connection where the panel's client will take it; an older one that nobody took is dropped (the node made a newer one).
func (r *reverseState) offer(id string, c net.Conn) {
	ch := r.box(id)
	for {
		select {
		case ch <- c:
			return
		default:
			select {
			case old := <-ch:
				_ = old.Close()
			default:
			}
		}
	}
}

// take waits for a connection of the node.
func (r *reverseState) take(ctx context.Context, id string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	select {
	case c := <-r.box(id):
		return c, nil
	case <-ctx.Done():
		return nil, errors.New("the node has not connected to the panel")
	}
}

func (s *Service) serverCert(ctx context.Context) (*tls.Certificate, error) {
	s.rev.mu.Lock()
	defer s.rev.mu.Unlock()
	if s.rev.cert != nil && s.Now().Add(7*24*time.Hour).Before(s.rev.ends) {
		return s.rev.cert, nil
	}
	ca, _, err := s.pki(ctx)
	if err != nil {
		return nil, err
	}
	k, err := IssueControllerServer(ca, s.Now())
	if err != nil {
		return nil, err
	}
	pair, err := tls.X509KeyPair([]byte(k.Cert), []byte(k.Key))
	if err != nil {
		return nil, err
	}
	s.rev.cert, s.rev.ends = &pair, s.Now().Add(reverseServerLife)
	return s.rev.cert, nil
}

// ServeReverse listens on addr for nodes that dial the panel, until ctx ends. Only a connection whose client certificate the panel's authority signed, for client use, and
// that names a node (xcp-node-<id>) that exists and is an outbound node is kept.
func (s *Service) ServeReverse(ctx context.Context, addr string) error {
	ln, err := s.ListenReverse(ctx, addr)
	if err != nil {
		return err
	}
	return s.serveReverseOn(ctx, ln)
}

// ListenReverse opens the TLS listener for nodes that dial the panel (ServeReverse is it and the accept loop).
func (s *Service) ListenReverse(ctx context.Context, addr string) (net.Listener, error) {
	ca, _, err := s.pki(ctx)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(ca.Cert)) {
		return nil, errors.New("the authority is not PEM")
	}
	cfg := &tls.Config{
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return s.serverCert(context.Background()) },
		ClientCAs:      pool, ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS13,
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	return tls.NewListener(ln, cfg), nil
}

func (s *Service) serveReverseOn(ctx context.Context, ln net.Listener) error {
	go func() { <-ctx.Done(); _ = ln.Close() }()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil //nolint:nilerr // the listener was closed because the panel is stopping
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		go s.acceptNode(ctx, c.(*tls.Conn))
	}
}

func (s *Service) acceptNode(ctx context.Context, c *tls.Conn) {
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if err := c.HandshakeContext(ctx); err != nil {
		_ = c.Close()
		return
	}
	st := c.ConnectionState()
	if len(st.VerifiedChains) == 0 || len(st.VerifiedChains[0]) == 0 {
		_ = c.Close()
		return
	}
	leaf := st.VerifiedChains[0][0]
	client := false
	for _, u := range leaf.ExtKeyUsage {
		client = client || u == x509.ExtKeyUsageClientAuth
	}
	id, ok := strings.CutPrefix(leaf.Subject.CommonName, NodeCNPrefix)
	if !ok || !client || id == "" {
		_ = c.Close()
		return
	}
	n, err := s.db.NodeByID(ctx, id)
	if err != nil || !n.Outbound {
		if s.Log != nil {
			s.Log.Warn("a node that is not known to dial in", "name", leaf.Subject.CommonName)
		}
		_ = c.Close()
		return
	}
	_ = c.SetDeadline(time.Time{})
	s.rev.offer(id, c)
}

// reverseConn is the gRPC client of an outbound node: it takes the connections the node makes.
func (s *Service) reverseConn(id string) (*grpc.ClientConn, error) {
	return grpc.NewClient("passthrough:///"+id,
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return s.rev.take(ctx, id) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()), // the TLS is already on the connection the node made
		grpc.WithKeepaliveParams(keepalive.ClientParameters{Time: 30 * time.Second, Timeout: 10 * time.Second, PermitWithoutStream: true}),
		grpc.WithConnectParams(grpc.ConnectParams{Backoff: backoff.Config{BaseDelay: time.Second, Multiplier: 1.5, MaxDelay: 5 * time.Second}, MinConnectTimeout: 25 * time.Second}),
	)
}
