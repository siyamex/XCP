package sso

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
)

// A small verifier of ID tokens (JWS compact serialisation). It accepts only RS256 and ES256, the algorithms identity
// providers sign with by default, and never "none" or a keyed hash: the key must be one the provider published.

var errBadToken = errors.New("the ID token is not valid")

// jwk is a public key of a provider's key set.
type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

// rawToDER turns the 64 bytes of a JWS ES256 signature (r then s) into the DER form Go verifies.
func rawToDER(sig []byte) []byte {
	der, _ := asn1.Marshal(struct{ R, S *big.Int }{new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])})
	return der
}

func b64(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}

// publicKey turns a key of the set into a Go key.
func (k jwk) publicKey() (crypto.PublicKey, error) {
	switch k.Kty {
	case "RSA":
		n, err1 := b64(k.N)
		e, err2 := b64(k.E)
		if err1 != nil || err2 != nil || len(n) < 256 || len(e) == 0 || len(e) > 4 {
			return nil, errBadToken
		}
		ei := 0
		for _, b := range e {
			ei = ei<<8 | int(b)
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: ei}, nil
	case "EC":
		if k.Crv != "P-256" {
			return nil, errBadToken
		}
		x, err1 := b64(k.X)
		y, err2 := b64(k.Y)
		if err1 != nil || err2 != nil {
			return nil, errBadToken
		}
		pad := func(b []byte) []byte { return append(make([]byte, max(0, 32-len(b))), b...) }
		if len(x) > 32 || len(y) > 32 {
			return nil, errBadToken
		}
		pk, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append([]byte{4}, append(pad(x), pad(y)...)...)) // checks that the point is on the curve
		if err != nil {
			return nil, errBadToken
		}
		return pk, nil
	}
	return nil, errBadToken
}

// claims are what the panel reads of an ID token.
type claims struct {
	Issuer        string          `json:"iss"`
	Subject       string          `json:"sub"`
	Audience      json.RawMessage `json:"aud"`
	Expires       int64           `json:"exp"`
	IssuedAt      int64           `json:"iat"`
	NotBefore     int64           `json:"nbf"`
	Nonce         string          `json:"nonce"`
	AuthorizedFor string          `json:"azp"`
	Email         string          `json:"email"`
	EmailVerified json.RawMessage `json:"email_verified"`
}

func (c claims) audiences() []string {
	var one string
	if json.Unmarshal(c.Audience, &one) == nil {
		return []string{one}
	}
	var many []string
	_ = json.Unmarshal(c.Audience, &many)
	return many
}

// emailVerified reads the claim, which some providers send as the string "true".
func (c claims) emailVerified() bool {
	var b bool
	if json.Unmarshal(c.EmailVerified, &b) == nil {
		return b
	}
	var s string
	return json.Unmarshal(c.EmailVerified, &s) == nil && s == "true"
}

// verifyToken checks the signature of an ID token against the key set and returns its claims. Checking what the
// claims say (issuer, audience, expiry, nonce) is the caller's.
func verifyToken(raw string, keys []jwk) (*claims, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return nil, errBadToken
	}
	hb, err1 := b64(parts[0])
	pb, err2 := b64(parts[1])
	sig, err3 := b64(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return nil, errBadToken
	}
	var h struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if json.Unmarshal(hb, &h) != nil || (h.Alg != "RS256" && h.Alg != "ES256") {
		return nil, fmt.Errorf("%w: the algorithm %q is not accepted", errBadToken, h.Alg)
	}
	signed := []byte(parts[0] + "." + parts[1])
	digest := sha256.Sum256(signed)
	ok := false
	for _, k := range keys {
		if (h.Kid != "" && k.Kid != h.Kid) || (k.Use != "" && k.Use != "sig") || (k.Alg != "" && k.Alg != h.Alg) {
			continue
		}
		pub, err := k.publicKey()
		if err != nil {
			continue
		}
		switch p := pub.(type) {
		case *rsa.PublicKey:
			ok = h.Alg == "RS256" && rsa.VerifyPKCS1v15(p, crypto.SHA256, digest[:], sig) == nil
		case *ecdsa.PublicKey:
			ok = h.Alg == "ES256" && len(sig) == 64 && ecdsa.VerifyASN1(p, digest[:], rawToDER(sig))
		}
		if ok {
			break
		}
	}
	if !ok {
		return nil, fmt.Errorf("%w: the signature does not match a key of the provider", errBadToken)
	}
	var c claims
	if err := json.Unmarshal(pb, &c); err != nil {
		return nil, errBadToken
	}
	return &c, nil
}

const clockSkew = 2 * time.Minute

// checkClaims applies what an ID token must say: it is from the issuer, for this client, in date, and answers this sign-in.
func checkClaims(c *claims, issuer, clientID, nonce string, now time.Time) error {
	if c.Issuer != issuer {
		return fmt.Errorf("%w: wrong issuer", errBadToken)
	}
	auds := c.audiences()
	found := false
	for _, a := range auds {
		found = found || a == clientID
	}
	if !found || (len(auds) > 1 && c.AuthorizedFor != clientID) {
		return fmt.Errorf("%w: not issued to this panel", errBadToken)
	}
	if c.Expires == 0 || now.After(time.Unix(c.Expires, 0).Add(clockSkew)) {
		return fmt.Errorf("%w: expired", errBadToken)
	}
	if c.NotBefore != 0 && now.Add(clockSkew).Before(time.Unix(c.NotBefore, 0)) {
		return fmt.Errorf("%w: not valid yet", errBadToken)
	}
	if c.IssuedAt != 0 && now.Add(clockSkew).Before(time.Unix(c.IssuedAt, 0)) {
		return fmt.Errorf("%w: issued in the future", errBadToken)
	}
	if nonce == "" || c.Nonce != nonce {
		return fmt.Errorf("%w: it answers another sign-in", errBadToken)
	}
	return nil
}
