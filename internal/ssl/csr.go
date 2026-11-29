package ssl

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/pem"
	"errors"
	"math/big"
	"regexp"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/tlsx"
)

// Keys, certificate requests and self-signed certificates (USR-SSL-04).

// CSRInput is what goes into a certificate request besides the names.
type CSRInput struct {
	KeyType      string `json:"key_type"` // ecdsa (P-256, default) or rsa (2048)
	Organization string `json:"organization"`
	Country      string `json:"country"` // two letters
	State        string `json:"state"`
	City         string `json:"city"`
}

// CSR is a request to take to a certificate authority, and its key.
type CSR struct {
	CSR   string   `json:"csr"`
	Key   string   `json:"key"` // PKCS #8; also kept here for the certificate the CA sends back
	Names []string `json:"names"`
}

var (
	countryRe = regexp.MustCompile(`^[A-Z]{2}$`)
	textRe    = regexp.MustCompile(`^[\pL\pN .,'&()-]{0,64}$`)
)

// names are the names a domain's certificate covers: the domain and,
// except for a wildcard, its www name.
func names(domain string) []string {
	if strings.HasPrefix(domain, "*.") {
		return []string{domain}
	}
	return []string{domain, "www." + domain}
}

func newKey(kind string) (crypto.Signer, error) {
	switch kind {
	case "", "ecdsa":
		return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case "rsa":
		return rsa.GenerateKey(rand.Reader, 2048)
	}
	return nil, badField("key_type", "ecdsa or rsa")
}

func keyPEM(k crypto.Signer) (string, error) {
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), nil
}

func pendingAD(domainID string) []byte { return []byte("xcp pending key " + domainID) }

// MakeCSR makes a key and a certificate request for a domain. The key is
// kept (encrypted) until a certificate for it is uploaded, so the upload
// needs only the certificate; a new request replaces it.
func (s *Service) MakeCSR(ctx context.Context, c auth.Client, p *auth.Principal, domainID string, in CSRInput) (CSR, error) {
	d, a, err := s.domain(ctx, p, domainID)
	if err != nil {
		return CSR{}, err
	}
	in.Country = strings.ToUpper(strings.TrimSpace(in.Country))
	if in.Country != "" && !countryRe.MatchString(in.Country) {
		return CSR{}, badField("country", "two letters, like DE")
	}
	for field, v := range map[string]string{"organization": in.Organization, "state": in.State, "city": in.City} {
		if !textRe.MatchString(strings.TrimSpace(v)) {
			return CSR{}, badField(field, "at most 64 letters, digits, spaces and . , ' & ( ) -")
		}
	}
	key, err := newKey(in.KeyType)
	if err != nil {
		return CSR{}, err
	}
	subj := pkix.Name{CommonName: d.Name}
	add := func(dst *[]string, v string) {
		if v = strings.TrimSpace(v); v != "" {
			*dst = []string{v}
		}
	}
	add(&subj.Organization, in.Organization)
	add(&subj.Country, in.Country)
	add(&subj.Province, in.State)
	add(&subj.Locality, in.City)
	ns := names(d.Name)
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: subj, DNSNames: ns}, key)
	if err != nil {
		return CSR{}, err
	}
	kp, err := keyPEM(key)
	if err != nil {
		return CSR{}, err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.PutPendingKey(ctx, tx, d.ID, s.box.Seal([]byte(kp), pendingAD(d.ID)), time.Now().UTC()); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "ssl.csr", a.ID, "domain", d.ID, map[string]any{"domain": d.Name, "names": ns, "key_type": in.KeyType}))
	})
	if err != nil {
		return CSR{}, err
	}
	return CSR{CSR: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})), Key: kp, Names: ns}, nil
}

// pendingKey returns the kept key of a domain's last request, "" if none.
func (s *Service) pendingKey(ctx context.Context, domainID string) (string, error) {
	enc, err := store.PendingKey(ctx, s.db.R, domainID)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	b, err := s.box.Open(enc, pendingAD(domainID))
	return string(b), err
}

// SelfSigned makes and installs a self-signed certificate for a domain
// (and its www name), valid for days (1 to 825). Browsers warn about it;
// it serves tests and services that pin it.
func (s *Service) SelfSigned(ctx context.Context, c auth.Client, p *auth.Principal, domainID string, days int) (DomainSSL, error) {
	d, a, err := s.domain(ctx, p, domainID)
	if err != nil {
		return DomainSSL{}, err
	}
	if days == 0 {
		days = 365
	}
	if days < 1 || days > 825 {
		return DomainSSL{}, badField("days", "1 to 825")
	}
	key, err := newKey("ecdsa")
	if err != nil {
		return DomainSSL{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 126))
	if err != nil {
		return DomainSSL{}, err
	}
	now := time.Now().Add(-time.Minute)
	tmpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: d.Name}, DNSNames: names(d.Name),
		NotBefore: now, NotAfter: now.AddDate(0, 0, days),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		return DomainSSL{}, err
	}
	kp, err := keyPEM(key)
	if err != nil {
		return DomainSSL{}, err
	}
	pair, err := tlsx.Parse(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), "", kp)
	if err != nil {
		return DomainSSL{}, err
	}
	cert := s.record(d.ID, store.CertUpload, pair)
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.PutCertificate(ctx, tx, cert); err != nil {
			return err
		}
		if jobID, err = s.domains.EnqueueSite(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "ssl.self_signed", a.ID, "domain", d.ID, map[string]any{"domain": d.Name, "days": days}))
	})
	if err != nil {
		return DomainSSL{}, err
	}
	v := domainView(*d, cert)
	v.JobID = jobID
	return v, nil
}
