package agentrpc

import (
	"context"
	"encoding/base64"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// TunnelMailman is the tunnel target of a node's Mailman REST API (ADR-0164): the panel manages the lists of an account on a node through it; the
// agent signs in with the node's own REST login, so the panel holds no password of the node's Mailman.
const TunnelMailman = "mailman"

const (
	// DefaultMailmanUpstream is the node's Mailman REST API (xcp-install sets it up with --mailing-lists).
	DefaultMailmanUpstream = "127.0.0.1:8001"
	// DefaultMailmanSecret holds the REST login, user:password.
	DefaultMailmanSecret = "/etc/xcp/secrets/mailman-rest" //nolint:gosec // G101: a file path, not a credential
)

// mailmanMethods are the methods the panel's Mailman client uses.
var mailmanMethods = []string{http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete}

func (s *Server) mailmanLogin() (string, error) {
	path := s.MailmanSecret
	if path == "" {
		path = DefaultMailmanSecret
	}
	b, err := os.ReadFile(path) //nolint:gosec // G304: the agent's own setting
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(b))
	if u, p, ok := strings.Cut(v, ":"); !ok || u == "" || p == "" {
		return "", os.ErrNotExist
	}
	return v, nil
}

func (s *Server) serveMailman(ctx context.Context, stream grpc.BidiStreamingServer[agentv1.TunnelMessage, agentv1.TunnelMessage], head *agentv1.TunnelMessage) error {
	if !slices.Contains(mailmanMethods, head.GetMethod()) {
		return status.Error(codes.InvalidArgument, "method")
	}
	if !strings.HasPrefix(head.GetPath(), "/3.1/") || !safePath(head.GetPath()) {
		return status.Error(codes.InvalidArgument, "a path of Mailman's API")
	}
	login, err := s.mailmanLogin()
	if err != nil {
		return status.Error(codes.NotFound, "mailing lists are not set up on this machine")
	}
	upstream := s.MailmanUpstream
	if upstream == "" {
		upstream = DefaultMailmanUpstream
	}
	return serveTunnel(ctx, stream, head, tunnelTarget{
		base: "http://" + upstream,
		dial: func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", upstream)
		},
		reqHeaders:   []string{"Content-Type"},
		replyHeaders: []string{"Content-Type", "Content-Length", "Location"},
		set:          map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(login))},
		hasBody:      func(m string) bool { return m == http.MethodPost || m == http.MethodPatch },
		wholeBody:    1 << 20,
	})
}
