package agentrpc

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"
)

// ControllerServerName is the name the panel's listener for nodes presents (a certificate of the panel's authority).
const ControllerServerName = "xcp-controller"

// ReverseTLS is what a node behind NAT dials the panel with: its own client certificate, trusting only the panel's authority and the panel's name.
func ReverseTLS(certFile, keyFile, caFile string) (*tls.Config, error) {
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, err
	}
	ca, err := os.ReadFile(caFile) //nolint:gosec // G304: the configured authority file
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("the authority is not PEM")
	}
	return &tls.Config{Certificates: []tls.Certificate{pair}, RootCAs: pool, ServerName: ControllerServerName, MinVersion: tls.VersionTLS13}, nil
}

// ReverseServerOptions are what the gRPC server that answers on dialled connections needs: the panel pings the connection to notice that it died.
func ReverseServerOptions(log *slog.Logger) []grpc.ServerOption {
	return []grpc.ServerOption{
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 10 * time.Second, PermitWithoutStream: true}),
		// No peer certificate check here: the node itself checked the panel's certificate when it dialled, and nobody else can reach this server.
		grpc.UnaryInterceptor(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
			start := time.Now()
			resp, err := h(ctx, req)
			log.Info("agent call from the panel (dialled in)", "method", info.FullMethod, "duration", time.Since(start))
			return resp, err
		}),
		grpc.StreamInterceptor(func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, h grpc.StreamHandler) error {
			err := h(srv, ss)
			log.Info("agent stream from the panel (dialled in)", "method", info.FullMethod)
			return err
		}),
		grpc.MaxRecvMsgSize(16 << 20),
	}
}

// ReverseLoop keeps a connection to the panel at connect (host:port) and serves its calls on it with srv, until ctx ends: when the connection breaks it dials again, with a
// pause that grows to half a minute.
func ReverseLoop(ctx context.Context, log *slog.Logger, connect string, cfg *tls.Config, srv *grpc.Server) {
	pause := time.Second
	for ctx.Err() == nil {
		d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 10 * time.Second}, Config: cfg}
		c, err := d.DialContext(ctx, "tcp", connect)
		if err != nil {
			log.Warn("cannot reach the panel", "address", connect, "err", err, "retry", pause)
			if !sleep(ctx, pause) {
				return
			}
			pause = min(pause*2, 30*time.Second)
			continue
		}
		pause = time.Second
		log.Info("connected to the panel", "address", connect)
		l := newOneShot(c)
		go func() { <-ctx.Done(); _ = c.Close() }()
		_ = srv.Serve(l) // returns when the connection is gone
		log.Info("the panel's connection ended")
		sleep(ctx, time.Second)
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// oneShot is a listener that hands out one connection and then waits until it is closed.
type oneShot struct {
	c    net.Conn
	once sync.Once
	done chan struct{}
	took bool
	mu   sync.Mutex
}

type notifyConn struct {
	net.Conn
	o *oneShot
}

func (n *notifyConn) Close() error {
	n.o.once.Do(func() { close(n.o.done) })
	return n.Conn.Close()
}

func newOneShot(c net.Conn) *oneShot {
	o := &oneShot{done: make(chan struct{})}
	o.c = &notifyConn{Conn: c, o: o}
	return o
}

func (o *oneShot) Accept() (net.Conn, error) {
	o.mu.Lock()
	if !o.took {
		o.took = true
		o.mu.Unlock()
		return o.c, nil
	}
	o.mu.Unlock()
	<-o.done
	return nil, net.ErrClosed
}

func (o *oneShot) Close() error {
	o.once.Do(func() { close(o.done) })
	return nil
}

func (o *oneShot) Addr() net.Addr { return o.c.LocalAddr() }
