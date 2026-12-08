package ssl

import (
	"context"
	"crypto/tls"
	"errors"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

// Certificates for resellers' own panel host names (RSL-UI-01, ADR-0097).

func panelKeyAD(owner string) []byte { return []byte("xcp panel host key " + owner) }

// QueueAutoSSL asks for an AutoSSL run now (a new panel host name wants its certificate).
func (s *Service) QueueAutoSSL(ctx context.Context) {
	_, _ = s.jobs.Enqueue(ctx, JobAutoSSL, runPayload{}, jobs.EnqueueOptions{LockKey: "ssl:autossl", Coalesce: true})
}

// panelHosts keeps the certificates of the resellers' panel host names and
// records how each went, for the reseller to see; it returns how many are ready.
func (s *Service) panelHosts(ctx context.Context, r jobs.Reporter, ours []string, getIssuer func() (issuer, error)) int {
	hosts, err := store.PanelHosts(ctx, s.db.R)
	if err != nil {
		r.Logf("panel host names: %v", err)
		return 0
	}
	ready := 0
	for _, h := range hosts {
		status, detail := s.panelHost(ctx, h, ours, getIssuer)
		r.Logf("panel host %s: %s %s", h.Host, status, detail)
		if err := store.SetPanelHostStatus(ctx, s.db.W, h.OwnerID, status, detail); err != nil {
			r.Logf("record the state of %s: %v", h.Host, err)
		}
		if status == store.SSLOK {
			ready++
		}
	}
	return ready
}

func (s *Service) panelHost(ctx context.Context, h store.PanelHostOwner, ours []string, getIssuer func() (issuer, error)) (status, detail string) {
	cur, err := store.PanelHostCertOf(ctx, s.db.R, h.OwnerID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return store.SSLFailed, err.Error()
	}
	if cur != nil && cur.Hostname == h.Host && cur.NotAfter.After(time.Now().Add(RenewBefore)) {
		return store.SSLOK, "valid until " + cur.NotAfter.Format(time.DateOnly)
	}
	names, why := s.reachable(ctx, h.Host, ours)
	if len(names) == 0 {
		return store.SSLSkipped, why
	}
	iss, err := getIssuer()
	if err != nil {
		return store.SSLFailed, err.Error()
	}
	pair, err := issue(ctx, iss, names[:1])
	if err != nil {
		return store.SSLFailed, err.Error()
	}
	c := &store.PanelHostCert{
		OwnerID: h.OwnerID, Hostname: h.Host, CertPEM: pair.CertPEM, KeyEnc: s.box.Seal([]byte(pair.KeyPEM), panelKeyAD(h.OwnerID)),
		NotAfter: pair.Leaf.NotAfter,
	}
	if err := store.PutPanelHostCert(ctx, s.db.W, c); err != nil {
		return store.SSLFailed, err.Error()
	}
	return store.SSLOK, "issued, valid until " + pair.Leaf.NotAfter.Format(time.DateOnly)
}

// PanelHostTLS returns the certificate for a reseller's panel host name, for
// the panel's TLS listener; ErrNotFound when the name is not one.
func (s *Service) PanelHostTLS(ctx context.Context, host string) (*tls.Certificate, error) {
	c, err := store.PanelHostCertByHost(ctx, s.db.R, strings.ToLower(host))
	if err != nil {
		return nil, err
	}
	key, err := s.box.Open(c.KeyEnc, panelKeyAD(c.OwnerID))
	if err != nil {
		return nil, err
	}
	pair, err := tls.X509KeyPair([]byte(c.CertPEM), key)
	if err != nil {
		return nil, err
	}
	return &pair, nil
}
