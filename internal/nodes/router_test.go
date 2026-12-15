package nodes_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/nodes"
)

// stub is a connection that notes what was sent to it.
type stub struct {
	name  string
	calls *[]string
}

func (s stub) Invoke(_ context.Context, method string, _, _ any, _ ...grpc.CallOption) error {
	*s.calls = append(*s.calls, s.name+" "+method)
	return nil
}

func (s stub) NewStream(_ context.Context, _ *grpc.StreamDesc, method string, _ ...grpc.CallOption) (grpc.ClientStream, error) {
	*s.calls = append(*s.calls, s.name+" stream "+method)
	return nil, nil
}

type rig struct {
	r      *nodes.Router
	calls  []string
	active bool
	accts  map[string]string // user -> node
	down   map[string]bool
	looked int
	now    time.Time
}

func newRig() *rig {
	g := &rig{active: true, accts: map[string]string{"alice": "", "bob": "n1", "carol": "n1", "dave": "n2"}, down: map[string]bool{}, now: time.Unix(1700000000, 0)}
	g.r = &nodes.Router{
		Local:  stub{"local", &g.calls},
		Active: func(context.Context) bool { return g.active },
		NodeOf: func(_ context.Context, u string) (string, bool, error) {
			g.looked++
			n, ok := g.accts[u]
			return n, ok, nil
		},
		Conn: func(_ context.Context, n string) (grpc.ClientConnInterface, error) {
			if g.down[n] {
				return nil, errors.New("connection refused")
			}
			return stub{n, &g.calls}, nil
		},
		Now: func() time.Time { return g.now },
	}
	return g
}

func (g *rig) last() string {
	if len(g.calls) == 0 {
		return ""
	}
	return g.calls[len(g.calls)-1]
}

const ptn = "/xcp.agent.v1.AgentService/"

func TestEveryAgentCallIsClassified(t *testing.T) {
	if u := nodes.Unclassified(); len(u) != 0 {
		t.Fatalf("agent calls the router does not know how to route (account calls carry a username; the rest go in controllerOnly or accountKeyed): %v", u)
	}
}

func TestTablesHaveNoMistakes(t *testing.T) {
	if s := nodes.Stale(); len(s) != 0 {
		t.Fatalf("entries of the routing tables that are wrong: %v", s)
	}
}

func TestRoutesByAccount(t *testing.T) {
	g := newRig()
	ctx := context.Background()
	call := func(method string, req any) error { return g.r.Invoke(ctx, ptn+method, req, nil) }
	for user, want := range map[string]string{"alice": "local", "bob": "n1", "dave": "n2"} {
		if err := call("MySQLAccountApply", &agentv1.MySQLAccountApplyRequest{Username: user}); err != nil || g.last() != want+" "+ptn+"MySQLAccountApply" {
			t.Errorf("%s: %v %v", user, g.last(), err)
		}
	}
	// A call about the server goes here, whoever asks.
	if err := call("DNSZoneApply", &agentv1.DNSZoneApplyRequest{Zone: "example.com"}); err != nil || g.last() != "local "+ptn+"DNSZoneApply" {
		t.Errorf("a zone: %v %v", g.last(), err)
	}
	if err := call("Ping", &agentv1.PingRequest{}); err != nil || g.last() != "local "+ptn+"Ping" {
		t.Errorf("ping: %v %v", g.last(), err)
	}
}

func TestFailsClosed(t *testing.T) {
	g := newRig()
	ctx := context.Background()
	n := len(g.calls)
	err := g.r.Invoke(ctx, ptn+"MySQLAccountApply", &agentv1.MySQLAccountApplyRequest{Username: "ghost"}, nil)
	if status.Code(err) != codes.FailedPrecondition || len(g.calls) != n {
		t.Errorf("an account nobody knows: %v, sent %v", err, g.calls[n:])
	}
	err = g.r.Invoke(ctx, ptn+"MySQLAccountApply", &agentv1.MySQLAccountApplyRequest{}, nil)
	if status.Code(err) != codes.FailedPrecondition || len(g.calls) != n {
		t.Errorf("a call about an account that names none: %v", err)
	}
	err = g.r.Invoke(ctx, ptn+"NoSuchCall", &agentv1.PingRequest{}, nil)
	if status.Code(err) != codes.Unimplemented || len(g.calls) != n {
		t.Errorf("a call nobody classified: %v", err)
	}
	// A node that is down: an error, never the controller instead.
	g.down["n1"] = true
	err = g.r.Invoke(ctx, ptn+"MySQLAccountApply", &agentv1.MySQLAccountApplyRequest{Username: "bob"}, nil)
	if status.Code(err) != codes.Unavailable || len(g.calls) != n {
		t.Errorf("a node that is down: %v, sent %v", err, g.calls[n:])
	}
	// The rest keep working.
	if err := g.r.Invoke(ctx, ptn+"MySQLAccountApply", &agentv1.MySQLAccountApplyRequest{Username: "alice"}, nil); err != nil || g.last() != "local "+ptn+"MySQLAccountApply" {
		t.Errorf("a local account while a node is down: %v %v", g.last(), err)
	}
	// With no nodes at all, nothing is looked up and everything is local, as before nodes existed.
	g.active = false
	g.looked = 0
	if err := g.r.Invoke(ctx, ptn+"MySQLAccountApply", &agentv1.MySQLAccountApplyRequest{Username: "ghost"}, nil); err != nil || g.last() != "local "+ptn+"MySQLAccountApply" || g.looked != 0 {
		t.Errorf("no nodes: %v %v %d", g.last(), err, g.looked)
	}
}

func TestAccountKeyedCalls(t *testing.T) {
	g := newRig()
	ctx := context.Background()
	call := func(old, nu string) error {
		return g.r.Invoke(ctx, ptn+"AccountRename", &agentv1.AccountRenameRequest{OldUsername: old, NewUsername: nu}, nil)
	}
	// A rename keeps the account where it is: one of the two names is an account, the other is not (yet, or any more).
	if err := call("bob", "newbob"); err != nil || g.last() != "n1 "+ptn+"AccountRename" {
		t.Errorf("the old name is the account: %v %v", g.last(), err)
	}
	if err := call("oldbob", "dave"); err != nil || g.last() != "n2 "+ptn+"AccountRename" {
		t.Errorf("the new name is the account: %v %v", g.last(), err)
	}
	if err := call("ghost", "ghost2"); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("neither is: %v", err)
	}
	n := len(g.calls)
	if err := call("bob", "dave"); status.Code(err) != codes.FailedPrecondition || len(g.calls) != n {
		t.Errorf("accounts on two nodes: %v", err)
	}
	if err := call("bob", "carol"); err != nil || g.last() != "n1 "+ptn+"AccountRename" {
		t.Errorf("two accounts on one node: %v %v", g.last(), err)
	}
}

func TestContextChoosesTheNode(t *testing.T) {
	g := newRig()
	ctx := nodes.WithNode(context.Background(), "n2")
	if err := g.r.Invoke(ctx, ptn+"MySQLAccountRemove", &agentv1.MySQLAccountRemoveRequest{Username: "gone-already"}, nil); err != nil || g.last() != "n2 "+ptn+"MySQLAccountRemove" {
		t.Errorf("%v %v", g.last(), err)
	}
	if err := g.r.Invoke(nodes.WithNode(context.Background(), ""), ptn+"MySQLAccountRemove", &agentv1.MySQLAccountRemoveRequest{Username: "bob"}, nil); err != nil || g.last() != "local "+ptn+"MySQLAccountRemove" {
		t.Errorf("the controller by name: %v %v", g.last(), err)
	}
}

func TestStreamsNeedAChosenNode(t *testing.T) {
	g := newRig()
	if _, err := g.r.NewStream(context.Background(), &grpc.StreamDesc{}, ptn+"BackupRead"); status.Code(err) != codes.Unimplemented {
		t.Errorf("a stream about an account, nodes active: %v", err)
	}
	if _, err := g.r.NewStream(nodes.WithNode(context.Background(), "n1"), &grpc.StreamDesc{}, ptn+"BackupRead"); err != nil || g.last() != "n1 stream "+ptn+"BackupRead" {
		t.Errorf("with the node chosen: %v %v", g.last(), err)
	}
	g.active = false
	if _, err := g.r.NewStream(context.Background(), &grpc.StreamDesc{}, ptn+"BackupRead"); err != nil || g.last() != "local stream "+ptn+"BackupRead" {
		t.Errorf("no nodes: %v %v", g.last(), err)
	}
}

func TestPlacementIsCachedBriefly(t *testing.T) {
	g := newRig()
	ctx := context.Background()
	for range 3 {
		_ = g.r.Invoke(ctx, ptn+"MySQLAccountApply", &agentv1.MySQLAccountApplyRequest{Username: "bob"}, nil)
	}
	if g.looked != 1 {
		t.Errorf("looked up %d times", g.looked)
	}
	g.accts["bob"] = "n2" // moved (not offered, but a made-again account may take a name)
	_ = g.r.Invoke(ctx, ptn+"MySQLAccountApply", &agentv1.MySQLAccountApplyRequest{Username: "bob"}, nil)
	if g.last() != "n1 "+ptn+"MySQLAccountApply" {
		t.Error("the cache was not used inside its time")
	}
	g.r.Forget("bob")
	_ = g.r.Invoke(ctx, ptn+"MySQLAccountApply", &agentv1.MySQLAccountApplyRequest{Username: "bob"}, nil)
	if g.last() != "n2 "+ptn+"MySQLAccountApply" {
		t.Error("a forgotten account is looked up again")
	}
	g.now = g.now.Add(10 * time.Second)
	g.accts["bob"] = "n1"
	_ = g.r.Invoke(ctx, ptn+"MySQLAccountApply", &agentv1.MySQLAccountApplyRequest{Username: "bob"}, nil)
	if g.last() != "n1 "+ptn+"MySQLAccountApply" {
		t.Error("the cache outlives its time")
	}
}
