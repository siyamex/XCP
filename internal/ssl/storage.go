package ssl

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/tlsx"
	"github.com/siyamex/XCP/internal/validate"
)

// SSL storage (ADM-SSL-03): certificates the admin keeps, with their keys
// encrypted, to install on any domain they cover.

// MaxStored bounds the SSL storage.
const MaxStored = 500

// StoredView is a stored certificate as the API shows it (never its key).
type StoredView struct {
	CertView
	Label   string  `json:"label"`
	Matches []Match `json:"matches"` // the server's domains it covers
}

// Match is a domain a stored certificate covers.
type Match struct {
	DomainID string `json:"domain_id"`
	Domain   string `json:"domain"`
	Account  string `json:"account"`
}

// StoreInput adds a certificate to the storage.
type StoreInput struct {
	Label       string `json:"label"`
	Certificate string `json:"certificate"`
	Chain       string `json:"chain"`
	Key         string `json:"key"`
}

// InstallResult is a stored certificate installed on domains.
type InstallResult struct {
	Installed []DomainSSL `json:"installed"`
}

func storeAD(id string) []byte { return []byte("xcp stored certificate key " + id) }

func adminOnly(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return apperr.ErrForbidden
	}
	return nil
}

// covered lists the server's domains a stored certificate covers.
func covered(c *store.StoredCert, domains []store.ServerDomain) []Match {
	out := []Match{}
	for _, d := range domains {
		if namesCover(c.Names, d.Name) {
			out = append(out, Match{DomainID: d.ID, Domain: d.Name, Account: d.Username})
		}
	}
	return out
}

// namesCover reports whether certificate names cover a domain: the same
// name, or a wildcard one level up ("*.example.com" covers a.example.com
// and *.example.com, not example.com).
func namesCover(names []string, domain string) bool {
	domain = strings.ToLower(domain)
	for _, n := range names {
		n = strings.ToLower(n)
		if n == domain {
			return true
		}
		if base, ok := strings.CutPrefix(n, "*."); ok {
			if rest, ok := strings.CutSuffix(domain, "."+base); ok && rest != "" && !strings.Contains(rest, ".") {
				return true
			}
		}
	}
	return false
}

func (s *Service) storedView(c store.StoredCert, domains []store.ServerDomain) StoredView {
	v := StoredView{CertView: certView(c.Certificate), Label: c.Label, Matches: covered(&c, domains)}
	v.Source = store.CertUpload
	return v
}

// StoredCerts lists the SSL storage with the domains each one covers.
func (s *Service) StoredCerts(ctx context.Context, p *auth.Principal) ([]StoredView, error) {
	if err := adminOnly(p); err != nil {
		return nil, err
	}
	list, err := s.db.StoredCerts(ctx)
	if err != nil {
		return nil, err
	}
	doms, err := store.ServerDomains(ctx, s.db.R)
	if err != nil {
		return nil, err
	}
	out := make([]StoredView, 0, len(list))
	for _, c := range list {
		out = append(out, s.storedView(c, doms))
	}
	return out, nil
}

// StoreCert adds a certificate and its key to the storage after checking
// that they belong together; an expired one is refused.
func (s *Service) StoreCert(ctx context.Context, c auth.Client, p *auth.Principal, in StoreInput) (StoredView, error) {
	if err := adminOnly(p); err != nil {
		return StoredView{}, err
	}
	label := strings.TrimSpace(in.Label)
	if label == "" || len(label) > 100 || strings.ContainsAny(label, "\r\n\x00") {
		return StoredView{}, badField("label", "a name of 1 to 100 characters")
	}
	pair, err := tlsx.Parse(in.Certificate, in.Chain, in.Key)
	if err != nil {
		return StoredView{}, badField("certificate", err.Error())
	}
	if time.Now().After(pair.Leaf.NotAfter) {
		return StoredView{}, badField("certificate", "the certificate has expired")
	}
	if len(pair.Leaf.DNSNames) == 0 {
		return StoredView{}, badField("certificate", "the certificate names no domain")
	}
	list, err := s.db.StoredCerts(ctx)
	if err != nil {
		return StoredView{}, err
	}
	if len(list) >= MaxStored {
		return StoredView{}, apperr.NewConflict("limit", "the SSL storage is full")
	}
	sc := &store.StoredCert{Label: label, Certificate: *s.record("", store.CertUpload, pair)}
	sc.ID = ids.New()
	sc.KeyEnc = s.box.Seal([]byte(pair.KeyPEM), storeAD(sc.ID))
	sc.CreatedAt = time.Now().UTC()
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.PutStoredCert(ctx, tx, sc); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "ssl.store", "", "ssl_store", sc.ID, map[string]any{
			"label": label, "names": sc.Names, "issuer": sc.Issuer, "not_after": sc.NotAfter,
		}))
	})
	if err != nil {
		return StoredView{}, err
	}
	doms, err := store.ServerDomains(ctx, s.db.R)
	if err != nil {
		return StoredView{}, err
	}
	return s.storedView(*sc, doms), nil
}

// DeleteStoredCert removes a certificate from the storage; domains keep
// the copy installed on them.
func (s *Service) DeleteStoredCert(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if err := adminOnly(p); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		ok, err := store.DeleteStoredCert(ctx, tx, id)
		if err != nil {
			return err
		}
		if !ok {
			return store.ErrNotFound
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "ssl.store_delete", "", "ssl_store", id, nil))
	})
}

// InstallStored installs a stored certificate on domains (of any account):
// each must be covered by it. A domain's own certificate is replaced.
func (s *Service) InstallStored(ctx context.Context, c auth.Client, p *auth.Principal, id string, domainIDs []string) (InstallResult, error) {
	if err := adminOnly(p); err != nil {
		return InstallResult{}, err
	}
	if len(domainIDs) == 0 || len(domainIDs) > 100 {
		return InstallResult{}, badField("domain_ids", "give 1 to 100 domains")
	}
	sc, err := s.db.StoredCert(ctx, id)
	if err != nil {
		return InstallResult{}, err
	}
	key, err := s.box.Open(sc.KeyEnc, storeAD(sc.ID))
	if err != nil {
		return InstallResult{}, err
	}
	// Check every domain first, so that nothing is half done.
	for _, did := range domainIDs {
		d, err := s.db.DomainByID(ctx, did)
		if err != nil {
			return InstallResult{}, err
		}
		if !namesCover(sc.Names, d.Name) {
			return InstallResult{}, &validate.Error{Field: "domain_ids", Code: validate.CodeFormat, Message: "the certificate does not cover " + d.Name}
		}
	}
	out := InstallResult{Installed: []DomainSSL{}}
	for _, did := range domainIDs {
		v, err := s.Upload(ctx, c, p, did, UploadInput{Certificate: sc.CertPEM, Key: string(key)})
		if err != nil {
			return out, err
		}
		out.Installed = append(out.Installed, v)
	}
	return out, nil
}
