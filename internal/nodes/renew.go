package nodes

import (
	"context"
	"crypto/x509"
	"database/sql"
	"encoding/pem"
	"fmt"
	"time"

	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

// JobRenew renews the certificates that are about to end: the panel's own and the nodes' (ADR-0121). It runs daily.
const JobRenew = "nodes.renew"

// renewBefore is how long before a certificate ends it is replaced.
const renewBefore = 30 * 24 * time.Hour

// seenCert notes when a node's certificate ends, from the handshake of the last look at it.
func (s *Service) seenCert(id string, pr *peer.Peer) {
	ti, ok := pr.AuthInfo.(credentials.TLSInfo)
	if !ok || len(ti.State.PeerCertificates) == 0 {
		return
	}
	s.mu.Lock()
	if s.ends == nil {
		s.ends = map[string]time.Time{}
	}
	s.ends[id] = ti.State.PeerCertificates[0].NotAfter
	s.mu.Unlock()
}

// Renew replaces the panel's client certificate and any node's certificate that ends within renewBefore. A node whose certificate could not be
// replaced is tried again at the next run; the old certificate works until it ends.
func (s *Service) Renew(ctx context.Context) error {
	ca, client, err := s.pki(ctx)
	if err != nil {
		return err
	}
	now := s.Now()
	before := renewBefore
	if s.RenewBefore > 0 {
		before = s.RenewBefore
	}
	if b, _ := pem.Decode([]byte(client.Cert)); b != nil {
		if c, err := x509.ParseCertificate(b.Bytes); err == nil && c.NotAfter.Before(now.Add(before)) {
			nk, err := IssueController(ca, now)
			if err != nil {
				return err
			}
			err = s.db.Tx(ctx, func(tx *sql.Tx) error {
				if err := store.UpdateNodeClient(ctx, tx, nk.Cert, s.seal("client", nk.Key)); err != nil {
					return err
				}
				return s.audit.RecordTx(ctx, tx, audit.Event{Action: "node.client_cert.renew", Result: audit.ResultOK, TargetType: "node", Details: map[string]any{"ends": c.NotAfter.Format(time.RFC3339)}})
			})
			if err != nil {
				return err
			}
			if s.Log != nil {
				s.Log.Info("the panel's node certificate was renewed", "was_ending", c.NotAfter)
			}
		}
	}
	ns, err := s.db.Nodes(ctx)
	if err != nil {
		return err
	}
	var failed []string
	for _, n := range ns {
		s.mu.Lock()
		end, known := s.ends[n.ID]
		s.mu.Unlock()
		if !known || end.After(now.Add(before)) {
			continue
		}
		if err := s.renewNode(ctx, ca, n, now); err != nil {
			failed = append(failed, n.Name+": "+err.Error())
			if s.Log != nil {
				s.Log.Warn("a node's certificate was not renewed", "node", n.ID, "err", err)
			}
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("not renewed: %v", failed)
	}
	return nil
}

func (s *Service) renewNode(ctx context.Context, ca Keys, n store.Node, now time.Time) error {
	host, _, err := splitAddress(n.Address)
	if err != nil {
		return err
	}
	k, err := IssueNode(ca, now, host)
	if err != nil {
		return err
	}
	cc, err := s.Conn(ctx, n.ID)
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	if _, err := agentv1.NewAgentServiceClient(cc).NodeCertInstall(cctx, &agentv1.NodeCertInstallRequest{Cert: k.Cert, Key: k.Key}); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.ends, n.ID) // the next look finds the new end
	s.mu.Unlock()
	return s.audit.Record(ctx, audit.Event{Action: "node.cert.renew", Result: audit.ResultOK, TargetType: "node", TargetID: n.ID, Details: map[string]any{"name": n.Name}})
}

// RegisterRenew adds the renewal job to a worker.
func (s *Service) RegisterRenew(w *jobs.Worker) {
	w.Register(JobRenew, 1, func(ctx context.Context, _ *jobs.Job, _ jobs.Reporter) (any, error) { return nil, s.Renew(ctx) })
}
