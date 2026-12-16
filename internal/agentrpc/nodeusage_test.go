package agentrpc

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/store"
)

type perNode struct {
	Client
	by map[string][]*agentv1.HostAccount
}

func (p perNode) ServerStatus(ctx context.Context, _ *agentv1.ServerStatusRequest, _ ...grpc.CallOption) (*agentv1.ServerStatusResponse, error) {
	id, _ := store.NodeFrom(ctx)
	d, ok := p.by[id]
	if !ok {
		return nil, errors.New("down")
	}
	return &agentv1.ServerStatusResponse{Accounts: d, AccountsAtUnix: 5}, nil
}

func TestAccountDiskAsksEachNode(t *testing.T) {
	c := perNode{by: map[string][]*agentv1.HostAccount{
		"":   {{Username: "here", Bytes: 10}},
		"n1": {{Username: "there", Bytes: 20}},
	}}
	got, at := AccountDisk(context.Background(), c, []string{"n1", "n2"}) // n2 does not answer
	if len(got) != 2 || got["here"] != 10 || got["there"] != 20 || at != 5 {
		t.Errorf("%v %d", got, at)
	}
}
