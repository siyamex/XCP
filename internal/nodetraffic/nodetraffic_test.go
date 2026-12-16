package nodetraffic

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/store"
)

// flaky is a Fake whose log reads fail for one node.
type flaky struct {
	*agentrpc.Fake
	bad string
}

func (f *flaky) WebLogList(ctx context.Context, in *agentv1.WebLogListRequest, o ...grpc.CallOption) (*agentv1.WebLogListResponse, error) {
	if n, _ := store.NodeFrom(ctx); n == f.bad {
		return nil, status.Error(codes.Unavailable, "no answer")
	}
	return f.Fake.WebLogList(ctx, in, o...)
}

func line(host string, bytes int) string {
	return fmt.Sprintf("%s:443 192.0.2.1 - - [02/Nov/2026:10:00:00 +0000] \"GET / HTTP/1.1\" 200 %d \"-\" \"agent\"\n", host, bytes)
}

func TestTrafficOfNodeAccounts(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "xcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	err = db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SaveFeatureList(ctx, tx, &store.FeatureList{ID: "F", Name: "F", Features: []string{"web"}}, true); err != nil {
			return err
		}
		if err := store.SavePackage(ctx, tx, &store.Package{ID: "P", Name: "P", FeatureListID: "F", Limits: []byte("{}")}, true); err != nil {
			return err
		}
		for _, n := range []*store.Node{{ID: "N1", Name: "one", Address: "a:1", PublicIP: "203.0.113.1"}, {ID: "N2", Name: "two", Address: "a:2"}} {
			if err := store.InsertNode(ctx, tx, n); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE nodes SET status = 'online' WHERE id = ?`, n.ID); err != nil {
				return err
			}
		}
		for i, a := range []struct{ id, user, node, domain string }{{"A1", "alice", "N1", "shop.example"}, {"A2", "bob", "", "local.example"}, {"A3", "cat", "N2", "other.example"}} {
			if err := store.InsertAccount(ctx, tx, &store.Account{ID: a.id, Username: a.user, UID: 10001 + i, PackageID: "P", PrimaryDomain: a.domain, Status: store.AccountActive, NodeID: a.node}); err != nil {
				return err
			}
			if err := store.InsertDomain(ctx, tx, &store.Domain{ID: "D" + a.id, AccountID: a.id, Name: a.domain, Kind: store.DomainPrimary, DocRoot: "public_html"}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	fake := agentrpc.NewFake()
	ag := &flaky{Fake: fake, bad: "N2"}
	s := New(db, ag, slog.New(slog.NewTextHandler(io.Discard, nil)))
	used := func(acct string) int64 {
		us, err := store.AccountUsage(ctx, db.R, acct, "2000-01-01", "2100-01-01")
		if err != nil {
			t.Fatal(err)
		}
		var sum int64
		for _, u := range us {
			sum += u.Web
		}
		return sum
	}
	fake.SetWebLog("shop.example.access.log", line("shop.example", 1000)+line("shop.example", 1000)) // before it was looked at
	// the first look only marks the logs
	res, err := s.Count(ctx)
	if err != nil || res.Nodes != 2 || res.Lines != 0 || len(res.Failed) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if used("A1") != 0 {
		t.Fatal("the past of a node was counted")
	}
	// new traffic is counted, once; a line that is not finished is left until it is
	base := line("shop.example", 1000) + line("shop.example", 1000) + line("shop.example", 500) + line("local.example", 9999)
	last := line("shop.example", 250)
	fake.SetWebLog("shop.example.access.log", base+last[:40])
	for range 3 {
		if _, err := s.Count(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := used("A1"); got != 500 {
		t.Fatalf("node account counted %d bytes, want 500 (and not twice)", got)
	}
	if got := used("A2"); got != 0 {
		t.Fatalf("a domain of an account on this server was counted from a node's log: %d", got)
	}
	fake.SetWebLog("shop.example.access.log", base+last)
	if _, err := s.Count(ctx); err != nil {
		t.Fatal(err)
	}
	if got := used("A1"); got != 750 {
		t.Fatalf("the finished line: %d bytes, want 750", got)
	}
	// a node that does not answer keeps its place: when it is back, its traffic is counted
	if used("A3") != 0 {
		t.Fatal("a node that never answered has traffic")
	}
}
