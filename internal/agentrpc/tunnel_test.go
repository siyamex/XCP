package agentrpc

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/userfs"
)

// tunnelServer is the agent's UserHelperTunnel over a helper on a socket of our own.
type tunnelServer struct {
	agentv1.UnimplementedAgentServiceServer
	socket string
}

func (s *tunnelServer) UserHelperTunnel(stream grpc.BidiStreamingServer[agentv1.TunnelMessage, agentv1.TunnelMessage]) error {
	head, err := stream.Recv()
	if err != nil {
		return err
	}
	if err := checkTunnelHead(head); err != nil {
		return err
	}
	return serveTunnel(stream.Context(), stream, head, s.socket)
}

// TestTunnelOverGRPC sends real HTTP requests to a real helper through a real gRPC stream: bodies bigger than one chunk each way, headers, status codes.
func TestTunnelOverGRPC(t *testing.T) {
	home := t.TempDir()
	sock := filepath.Join(t.TempDir(), "userd.sock")
	lis, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("no Unix sockets here: %v", err)
	}
	fsys, err := userfs.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	hs := &http.Server{Handler: userfs.Handler(fsys, func() {}), ReadHeaderTimeout: time.Second}
	go func() { _ = hs.Serve(lis) }()
	t.Cleanup(func() { hs.Close(); fsys.Close() })

	gs := grpc.NewServer()
	agentv1.RegisterAgentServiceServer(gs, &tunnelServer{socket: sock})
	bl := bufconn.Listen(1 << 20)
	go gs.Serve(bl)
	t.Cleanup(gs.Stop)
	cc, err := grpc.NewClient("passthrough:///agent",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return bl.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cc.Close() })
	c := userfs.NewClientTransport(&TunnelTransport{Agent: agentv1.NewAgentServiceClient(cc), Username: "alice"})
	cx := context.Background()

	big := strings.Repeat("0123456789abcdef", 30_000) // 480 KB
	q := url.Values{"path": {"big.txt"}}
	resp, err := c.Stream(cx, http.MethodPut, "/v1/upload", q, strings.NewReader(big))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if b, _ := os.ReadFile(filepath.Join(home, "big.txt")); string(b) != big {
		t.Fatalf("the home has %d bytes, want %d", len(b), len(big))
	}
	resp, err = c.Stream(cx, http.MethodGet, "/v1/download", q, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || string(got) != big || resp.ContentLength != int64(len(big)) {
		t.Fatalf("downloaded %d bytes (length %d): %v", len(got), resp.ContentLength, err)
	}
	// the helper's errors arrive with their status and code
	_, err = c.Stream(cx, http.MethodGet, "/v1/download", url.Values{"path": {"missing"}}, nil)
	var ue *userfs.Error
	if !asErr(err, &ue) || ue.Code != userfs.CodeNotFound || ue.Status != http.StatusNotFound {
		t.Fatalf("%v", err)
	}
	// what the tunnel refuses
	for _, h := range []*agentv1.TunnelMessage{
		{Method: "PATCH", Path: "/x"}, {Method: "GET", Path: "x"}, {Method: "GET", Path: "//evil/x"}, {Method: "GET", Path: "/x?y=1"}, {Method: "GET", Path: "/x", Query: "a\r\nb"},
	} {
		if checkTunnelHead(h) == nil {
			t.Errorf("accepted %+v", h)
		}
	}
}

func asErr(err error, target **userfs.Error) bool {
	for err != nil {
		if e, ok := err.(*userfs.Error); ok {
			*target = e
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}
