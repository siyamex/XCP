package agentrpc

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/execx"
)

func TestMailLogReadChecks(t *testing.T) {
	ctx := context.Background()
	if _, err := (&Server{}).MailLogRead(ctx, &agentv1.MailLogReadRequest{Cursor: "x"}); status.Code(err) != codes.NotFound {
		t.Fatalf("no runner: %v", err)
	}
	s := &Server{Run: &execx.Runner{}}
	r, err := s.MailLogRead(ctx, &agentv1.MailLogReadRequest{})
	if err != nil || !strings.HasPrefix(r.GetCursor(), "since:") || len(r.GetLines()) != 0 {
		t.Fatalf("the first read only learns where now is: %v %v", r, err)
	}
	for _, c := range []string{"--output=export", "a\nb", strings.Repeat("c", 600)} {
		if _, err := s.MailLogRead(ctx, &agentv1.MailLogReadRequest{Cursor: c}); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%q: %v", c, err)
		}
	}
}
