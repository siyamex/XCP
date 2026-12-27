package agentrpc

import (
	"context"
	"slices"
	"strings"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/logd"
)

// mailLogChunk bounds one reply (gRPC's default limit on the receiving side is 4 MiB; the JSON of journalctl is larger than the text it holds).
const mailLogChunk = 2 << 20

// MailLogRead implements agentv1.AgentServiceServer: Postfix's journal entries after the caller's cursor (ADR-0161), and those of the services
// whose failed logins the panel counts (ADR-0166).
func (s *Server) MailLogRead(ctx context.Context, req *agentv1.MailLogReadRequest) (*agentv1.MailLogReadResponse, error) {
	if s.Run == nil {
		return nil, status.Error(codes.NotFound, "no mail log on this machine")
	}
	cur := req.GetCursor()
	if cur == "" {
		return &agentv1.MailLogReadResponse{Cursor: logd.SinceNow()}, nil
	}
	if len(cur) > 512 || strings.ContainsAny(cur, "\n\x00") || strings.HasPrefix(cur, "-") {
		return nil, status.Error(codes.InvalidArgument, "a journal cursor")
	}
	lines, next, err := logd.ReadJournal(ctx, s.Run, append(slices.Clone(logd.MailUnits), logd.BruteUnits...), cur, mailLogChunk)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	out := &agentv1.MailLogReadResponse{Cursor: next}
	for _, l := range lines {
		out.Lines = append(out.Lines, &agentv1.MailLogLine{AtUnixMicro: l.At.UnixMicro(), Message: l.Message, Unit: l.Unit})
	}
	return out, nil
}

// fakeMailLog is what the Fake serves as the mail log: lines, by index; a cursor is the index of the next line.
type fakeMailLog struct {
	mu    sync.Mutex
	lines []*agentv1.MailLogLine
}

// AddMailLog appends lines to the Fake's mail log.
func (f *Fake) AddMailLog(lines ...*agentv1.MailLogLine) {
	f.maillog.mu.Lock()
	defer f.maillog.mu.Unlock()
	f.maillog.lines = append(f.maillog.lines, lines...)
}

// MailLogRead implements Client for tests: an empty cursor starts at the end, as the real one starts from now.
func (f *Fake) MailLogRead(_ context.Context, req *agentv1.MailLogReadRequest, _ ...grpc.CallOption) (*agentv1.MailLogReadResponse, error) {
	f.maillog.mu.Lock()
	defer f.maillog.mu.Unlock()
	if req.GetCursor() == "" {
		return &agentv1.MailLogReadResponse{Cursor: fakeCursor(len(f.maillog.lines))}, nil
	}
	i := 0
	for i < len(f.maillog.lines) && fakeCursor(i) != req.GetCursor() {
		i++
	}
	return &agentv1.MailLogReadResponse{Lines: f.maillog.lines[i:], Cursor: fakeCursor(len(f.maillog.lines))}, nil
}

func fakeCursor(i int) string { return "fake-" + strings.Repeat("x", i) }
