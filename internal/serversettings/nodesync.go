package serversettings

import (
	"context"
	"fmt"
	"log/slog"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// NodeSync is what happened on one node when the settings were pushed (ADR-0151).
type NodeSync struct {
	Node   string   `json:"node"`
	OK     bool     `json:"ok"`
	Detail string   `json:"detail"`
	Pushed []string `json:"pushed"`
}

// SyncNodes pushes this server's web server (Apache) settings, TLS profile and per-version PHP settings to every online node, so a node behaves like the server it
// belongs to. What is pushed is read from this server, so a node that missed an earlier push catches up. A node that fails does not stop the others; each one's
// outcome is returned. It does not push the firewall (its rules name this server's ports and could shut the panel out of a node's agent port), the host name,
// time, resolvers or the global include.
func (s *Service) SyncNodes(ctx context.Context, c auth.Client, p *auth.Principal) ([]NodeSync, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	out := s.syncNodes(ctx)
	if len(out) > 0 && s.mail != nil {
		// the mail settings go to the nodes by their own job, which knows each node's host name (ADR-0160)
		if _, err := s.mail.EnqueueSettings(ctx, p.Login.ID); err != nil {
			return nil, err
		}
	}
	if len(out) > 0 {
		failed := 0
		for _, n := range out {
			if !n.OK {
				failed++
			}
		}
		_ = s.audit.Record(ctx, event(c, p, "server.node_sync", "", map[string]any{"nodes": len(out), "failed": failed}))
	}
	return out, nil
}

func (s *Service) syncNodes(ctx context.Context) []NodeSync {
	nodes, err := s.db.Nodes(ctx)
	if err != nil {
		return []NodeSync{{Node: "-", Detail: err.Error()}}
	}
	web, tls := s.Web(ctx), s.TLSSettings(ctx)
	var versions []string
	if r, err := s.agent.PHPVersions(ctx, &agentv1.PHPVersionsRequest{}); err == nil {
		versions = r.GetVersions()
	}
	out := []NodeSync{}
	for _, n := range nodes {
		if n.Status != store.NodeOnline {
			continue
		}
		res := NodeSync{Node: n.Name, OK: true, Pushed: []string{}}
		nctx := store.WithNode(ctx, n.ID)
		if err := s.pushApache(nctx, web, tls); err != nil {
			res.OK, res.Detail = false, "web server: "+err.Error()
			out = append(out, res)
			continue
		}
		res.Pushed = append(res.Pushed, "web server and TLS")
		for _, v := range versions {
			got, err := s.agent.PHPGlobalIniGet(ctx, &agentv1.PHPGlobalIniGetRequest{Version: v})
			if err != nil {
				res.OK, res.Detail = false, "PHP "+v+": "+err.Error()
				break
			}
			if _, err := s.agent.PHPGlobalIniSet(nctx, &agentv1.PHPGlobalIniSetRequest{Version: v, Values: got.GetValues()}); err != nil {
				if status.Code(err) == codes.InvalidArgument || status.Code(err) == codes.NotFound {
					res.Pushed = append(res.Pushed, "PHP "+v+": not installed on the node, skipped")
					continue
				}
				res.OK, res.Detail = false, "PHP "+v+": "+err.Error()
				break
			}
			res.Pushed = append(res.Pushed, "PHP "+v)
		}
		out = append(out, res)
	}
	return out
}

// syncAfterChange is called when the admin changed one of those settings: the nodes follow, and a node that does not is logged (and shows when the admin syncs by hand).
func (s *Service) syncAfterChange(ctx context.Context, what string) {
	for _, n := range s.syncNodes(ctx) {
		if !n.OK {
			slog.Warn("a node did not take the changed settings", "settings", what, "node", n.Node, "detail", fmt.Sprint(n.Detail))
		}
	}
}
