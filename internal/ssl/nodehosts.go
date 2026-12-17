package ssl

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/tlsx"
)

// nodeHosts keeps a certificate for every node's host name (ADR-0159), the way hostname does for this server: the name must point to the node's
// public address, the HTTP-01 answer is published through the node's agent, and the certificate is installed there for Apache (phpMyAdmin),
// mail and FTP. A node behind NAT, without a public address or a host name, or that does not answer is skipped with the reason.
func (s *Service) nodeHosts(ctx context.Context, r jobs.Reporter, getIssuer func() (issuer, error)) map[string]string {
	ns, err := s.db.Nodes(ctx)
	if err != nil || len(ns) == 0 {
		return nil
	}
	out := map[string]string{}
	for _, n := range ns {
		out[n.Name] = s.nodeHost(store.WithNode(ctx, n.ID), r, &n, getIssuer)
	}
	return out
}

func (s *Service) nodeHost(ctx context.Context, r jobs.Reporter, n *store.Node, getIssuer func() (issuer, error)) string {
	switch {
	case n.Outbound:
		return "skipped: the node is behind NAT, so the CA cannot reach it"
	case n.PublicIP == "":
		return "skipped: the node has no public address"
	case n.Hostname == "":
		return "skipped: the node has not told its host name yet"
	case n.Status != store.NodeOnline:
		return "skipped: the node does not answer"
	}
	cur, err := s.db.NodeHostCertificate(ctx, n.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "failed: " + err.Error()
	}
	var pair tlsx.Pair
	if cur != nil && cur.Hostname == n.Hostname && cur.NotAfter.After(time.Now().Add(RenewBefore)) {
		key, err := s.box.Open(cur.KeyEnc, nodeKeyAD(n.ID))
		if err != nil {
			return "failed: " + err.Error()
		}
		if pair, err = tlsx.Parse(cur.CertPEM, "", string(key)); err != nil {
			return "failed: " + err.Error()
		}
	} else {
		names, why := s.reachable(ctx, n.Hostname, []string{n.PublicIP})
		if len(names) == 0 {
			return "skipped: " + why
		}
		iss, err := getIssuer()
		if err != nil {
			return "failed: " + err.Error()
		}
		if pair, err = issue(ctx, iss, names[:1]); err != nil {
			return "failed: " + err.Error()
		}
		c := &store.NodeHostCert{NodeID: n.ID, Hostname: n.Hostname, NotAfter: pair.Leaf.NotAfter, CertPEM: pair.CertPEM, KeyEnc: s.box.Seal([]byte(pair.KeyPEM), nodeKeyAD(n.ID))}
		if err := store.PutNodeHostCertificate(ctx, s.db.W, c); err != nil {
			return "failed: " + err.Error()
		}
	}
	if !slices.Contains(pair.Leaf.DNSNames, n.Hostname) {
		return "failed: the certificate does not cover " + n.Hostname
	}
	// installed on every run: a node that was set up again gets it back; the agent changes nothing when the files are the same
	res, err := s.agent.HostCertificateInstall(ctx, &agentv1.HostCertificateInstallRequest{Hostname: n.Hostname, Tls: &agentv1.TLS{CertPem: pair.CertPEM, KeyPem: pair.KeyPEM}})
	if err != nil {
		return "failed: " + err.Error()
	}
	r.Logf("node %s: %s certificate valid until %s (installed: %v)", n.Name, n.Hostname, pair.Leaf.NotAfter.Format(time.DateOnly), res.GetChanged())
	return "ok: valid until " + pair.Leaf.NotAfter.Format(time.DateOnly)
}

// nodeKeyAD binds a node's sealed host name key to the node.
func nodeKeyAD(nodeID string) []byte { return []byte("xcp node host certificate key " + nodeID) }
