// Package nodes is multi-node, stage 1 (ADR-0119): the panel calls the agents of other servers over mutual TLS, and every agent call about
// an account goes to the node the account lives on. This file is the panel's own certificate authority for nodes.
package nodes

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc"
)

// ControllerCN is the name in the certificate the panel dials nodes with; a node accepts no other client.
const ControllerCN = agentrpc.ControllerCN

// Lifetimes: the authority outlives the certificates it signs by a long way.
const (
	caLife   = 10 * 365 * 24 * time.Hour
	leafLife = 365 * 24 * time.Hour
)

// Keys is a certificate and its private key, PEM.
type Keys struct{ Cert, Key string }

func serial() (*big.Int, error) {
	return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
}

func encodeKey(k *ecdsa.PrivateKey) (string, error) {
	der, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})), nil
}

func encodeCert(der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// NewCA makes the authority.
func NewCA(now time.Time) (Keys, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return Keys{}, err
	}
	sn, err := serial()
	if err != nil {
		return Keys{}, err
	}
	tpl := &x509.Certificate{
		SerialNumber: sn, Subject: pkix.Name{CommonName: "XCP nodes"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(caLife),
		IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	if err != nil {
		return Keys{}, err
	}
	key, err := encodeKey(k)
	return Keys{Cert: encodeCert(der), Key: key}, err
}

func parseCA(ca Keys) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	cb, _ := pem.Decode([]byte(ca.Cert))
	kb, _ := pem.Decode([]byte(ca.Key))
	if cb == nil || kb == nil {
		return nil, nil, errors.New("the authority is not PEM")
	}
	cert, err := x509.ParseCertificate(cb.Bytes)
	if err != nil {
		return nil, nil, err
	}
	key, err := x509.ParseECPrivateKey(kb.Bytes)
	return cert, key, err
}

func issue(ca Keys, now time.Time, tpl *x509.Certificate) (Keys, error) {
	caCert, caKey, err := parseCA(ca)
	if err != nil {
		return Keys{}, err
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return Keys{}, err
	}
	if tpl.SerialNumber, err = serial(); err != nil {
		return Keys{}, err
	}
	tpl.NotBefore, tpl.NotAfter = now.Add(-time.Hour), now.Add(leafLife)
	tpl.KeyUsage = x509.KeyUsageDigitalSignature
	der, err := x509.CreateCertificate(rand.Reader, tpl, caCert, &k.PublicKey, caKey)
	if err != nil {
		return Keys{}, err
	}
	key, err := encodeKey(k)
	return Keys{Cert: encodeCert(der), Key: key}, err
}

// IssueController makes the certificate the panel dials nodes with.
func IssueController(ca Keys, now time.Time) (Keys, error) {
	return issue(ca, now, &x509.Certificate{Subject: pkix.Name{CommonName: ControllerCN}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
}

// IssueNode makes the certificate a node serves its agent with, for the host (a name or an IP address) the panel dials.
func IssueNode(ca Keys, now time.Time, host string) (Keys, error) {
	tpl := &x509.Certificate{Subject: pkix.Name{CommonName: host}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if ip := net.ParseIP(host); ip != nil {
		tpl.IPAddresses = []net.IP{ip}
	} else {
		tpl.DNSNames = []string{host}
	}
	return issue(ca, now, tpl)
}

// ClientTLS is what the panel dials a node with: its own certificate, trusting only the authority, and checking the node's name.
func ClientTLS(ca Keys, client Keys, serverName string) (*tls.Config, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(ca.Cert)) {
		return nil, errors.New("the authority is not PEM")
	}
	pair, err := tls.X509KeyPair([]byte(client.Cert), []byte(client.Key))
	if err != nil {
		return nil, err
	}
	return &tls.Config{Certificates: []tls.Certificate{pair}, RootCAs: pool, ServerName: serverName, MinVersion: tls.VersionTLS13}, nil
}

// NodeCNPrefix starts the name in the certificate of a node that dials the panel; the rest is the node's id.
const NodeCNPrefix = "xcp-node-"

// IssueOutboundNode makes the certificate a node behind NAT dials the panel with: a client certificate that names the node by its id.
func IssueOutboundNode(ca Keys, now time.Time, id string) (Keys, error) {
	return issue(ca, now, &x509.Certificate{Subject: pkix.Name{CommonName: NodeCNPrefix + id}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
}

// IssueControllerServer makes the certificate the panel's listener for nodes that dial it presents: a node checks it against the authority and the name ControllerCN.
func IssueControllerServer(ca Keys, now time.Time) (Keys, error) {
	return issue(ca, now, &x509.Certificate{Subject: pkix.Name{CommonName: ControllerCN}, DNSNames: []string{ControllerCN}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
}
