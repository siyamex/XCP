package serversettings

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/store/storetest"
)

// recordingAgent notes which node each settings call was sent to ("" is this server).
type recordingAgent struct {
	*agentrpc.Fake
	mu     sync.Mutex
	calls  []string
	failOn string // a node id whose web call fails
	noPHP  string // a node id that has no PHP
}

func (a *recordingAgent) note(ctx context.Context, what string) string {
	n, _ := store.NodeFrom(ctx)
	a.mu.Lock()
	a.calls = append(a.calls, what+"@"+n)
	a.mu.Unlock()
	return n
}

func (a *recordingAgent) WebGlobalSet(ctx context.Context, in *agentv1.WebGlobalSetRequest, o ...grpc.CallOption) (*agentv1.WebGlobalSetResponse, error) {
	if n := a.note(ctx, "web"); n != "" && n == a.failOn {
		return nil, status.Error(codes.Unavailable, "the node did not answer")
	}
	return a.Fake.WebGlobalSet(ctx, in, o...)
}

func (a *recordingAgent) PHPGlobalIniSet(ctx context.Context, in *agentv1.PHPGlobalIniSetRequest, o ...grpc.CallOption) (*agentv1.PHPGlobalIniSetResponse, error) {
	if n := a.note(ctx, "php "+in.GetVersion()+" "+in.GetValues()["memory_limit"]); n != "" && n == a.noPHP {
		return nil, status.Error(codes.NotFound, "no such PHP")
	}
	return a.Fake.PHPGlobalIniSet(ctx, in, o...)
}

func TestSettingsFollowToNodes(t *testing.T) {
	ctx := context.Background()
	db, err := storetest.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, n := range []*store.Node{{ID: "N1", Name: "one", Address: "10.0.0.1:2444", Status: store.NodeOnline}, {ID: "N2", Name: "two", Address: "10.0.0.2:2444", Status: store.NodeOnline}, {ID: "N3", Name: "off", Address: "10.0.0.3:2444", Status: store.NodeOffline}} {
		if err := store.InsertNode(ctx, db.W, n); err != nil {
			t.Fatal(err)
		}
		if _, err := db.W.Exec(`UPDATE nodes SET status = ? WHERE id = ?`, n.Status, n.ID); err != nil {
			t.Fatal(err)
		}
	}
	ra := &recordingAgent{Fake: agentrpc.NewFake()}
	s := NewService(db, audit.NewRecorder(db), ra, nil, nil, nil, "dev")
	admin := &auth.Principal{Login: &store.Login{ID: "a1", Role: store.RoleAdmin}, Session: &store.Session{}}
	user := &auth.Principal{Login: &store.Login{ID: "u1", Role: store.RoleUser}, Session: &store.Session{}}
	v := agentrpc.FakePHPVersions[0]

	if _, err := s.SyncNodes(ctx, auth.Client{}, user); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("%v", err)
	}
	// a changed PHP setting reaches this server and the online nodes, not the one that is offline
	if _, err := s.SetPHPIni(ctx, auth.Client{}, admin, v, map[string]string{"memory_limit": "256M"}); err != nil {
		t.Fatal(err)
	}
	want := "php " + v + " 256M"
	for _, node := range []string{"", "N1", "N2"} {
		if !slices.Contains(ra.calls, want+"@"+node) {
			t.Errorf("no PHP call for %q: %v", node, ra.calls)
		}
	}
	if slices.Contains(ra.calls, want+"@N3") {
		t.Errorf("an offline node was called: %v", ra.calls)
	}
	// a changed TLS setting reaches them all too
	ra.calls = nil
	if _, err := s.SetTLS(ctx, auth.Client{}, admin, TLS{Profile: "intermediate"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(ra.calls, "web@") || !slices.Contains(ra.calls, "web@N1") || !slices.Contains(ra.calls, "web@N2") {
		t.Errorf("%v", ra.calls)
	}
	// by hand: one node fails, one has no such PHP; the others are not stopped, and each says what happened
	ra.calls, ra.failOn, ra.noPHP = nil, "N1", "N2"
	res, err := s.SyncNodes(ctx, auth.Client{}, admin)
	if err != nil || len(res) != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	if res[0].Node != "one" || res[0].OK || res[0].Detail == "" {
		t.Errorf("node one: %+v", res[0])
	}
	if res[1].Node != "two" || !res[1].OK || !slices.ContainsFunc(res[1].Pushed, func(p string) bool { return len(p) > 3 && p[:3] == "PHP" }) {
		t.Errorf("node two: %+v", res[1])
	}
}
