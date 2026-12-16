package agentrpc

import (
	"context"
	"path/filepath"
	"regexp"
	"slices"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/logd"
)

// DefaultWebLogDir is where the web server writes one access log per site on every machine xcp-install sets up.
const DefaultWebLogDir = "/var/log/apache2/xcp"

// weblogChunk bounds one reply (gRPC's default limit on the receiving side is 4 MiB).
const weblogChunk = 2 << 20

var weblogNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,200}\.access\.log$`)

func (s *Server) webLogDir() string {
	if s.WebLogDir != "" {
		return s.WebLogDir
	}
	return DefaultWebLogDir
}

// WebLogList implements agentv1.AgentServiceServer.
func (s *Server) WebLogList(context.Context, *agentv1.WebLogListRequest) (*agentv1.WebLogListResponse, error) {
	files, err := filepath.Glob(filepath.Join(s.webLogDir(), "*.access.log"))
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	out := &agentv1.WebLogListResponse{}
	for _, f := range files {
		if n := filepath.Base(f); weblogNameRe.MatchString(n) {
			out.Names = append(out.Names, n)
		}
	}
	slices.Sort(out.Names)
	return out, nil
}

// WebLogRead implements agentv1.AgentServiceServer: the complete lines one access log gained since the caller's offset.
func (s *Server) WebLogRead(_ context.Context, req *agentv1.WebLogReadRequest) (*agentv1.WebLogReadResponse, error) {
	if !weblogNameRe.MatchString(req.GetName()) || req.GetOffset() < 0 {
		return nil, status.Error(codes.InvalidArgument, "a log file name of the web server")
	}
	b, off, err := logd.ReadNewLimit(filepath.Join(s.webLogDir(), req.GetName()), logd.Offset{Inode: req.GetInode(), Offset: req.GetOffset()}, req.GetFromEnd(), weblogChunk)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &agentv1.WebLogReadResponse{Data: b, Inode: off.Inode, Offset: off.Offset}, nil
}

// fakeWebLogs is what the Fake serves as access logs.
type fakeWebLogs struct {
	mu    sync.Mutex
	files map[string]string
}

// SetWebLog makes the Fake serve content as the access log name.
func (f *Fake) SetWebLog(name, content string) {
	f.weblogs.mu.Lock()
	defer f.weblogs.mu.Unlock()
	if f.weblogs.files == nil {
		f.weblogs.files = map[string]string{}
	}
	f.weblogs.files[name] = content
}

// WebLogList implements Client for tests.
func (f *Fake) WebLogList(context.Context, *agentv1.WebLogListRequest, ...grpc.CallOption) (*agentv1.WebLogListResponse, error) {
	f.weblogs.mu.Lock()
	defer f.weblogs.mu.Unlock()
	out := &agentv1.WebLogListResponse{}
	for n := range f.weblogs.files {
		out.Names = append(out.Names, n)
	}
	slices.Sort(out.Names)
	return out, nil
}

// WebLogRead implements Client for tests: one inode, lines cut at the last newline, like the real read.
func (f *Fake) WebLogRead(_ context.Context, req *agentv1.WebLogReadRequest, _ ...grpc.CallOption) (*agentv1.WebLogReadResponse, error) {
	f.weblogs.mu.Lock()
	defer f.weblogs.mu.Unlock()
	c, ok := f.weblogs.files[req.GetName()]
	if !ok {
		return &agentv1.WebLogReadResponse{Inode: req.GetInode(), Offset: req.GetOffset()}, nil
	}
	if req.GetInode() == 0 {
		if req.GetFromEnd() {
			return &agentv1.WebLogReadResponse{Inode: 1, Offset: int64(len(c))}, nil
		}
		return f.cut(c, 0), nil
	}
	return f.cut(c, req.GetOffset()), nil
}

func (f *Fake) cut(c string, from int64) *agentv1.WebLogReadResponse {
	if from > int64(len(c)) {
		from = 0
	}
	rest := c[from:]
	end := 0
	for i := len(rest) - 1; i >= 0; i-- {
		if rest[i] == '\n' {
			end = i + 1
			break
		}
	}
	return &agentv1.WebLogReadResponse{Data: []byte(rest[:end]), Inode: 1, Offset: from + int64(end)}
}
