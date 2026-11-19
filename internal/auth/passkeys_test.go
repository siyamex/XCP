package auth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"

	"github.com/siyamex/XCP/internal/store"
)

// authenticator is a software passkey: one P-256 key for one host.
type authenticator struct {
	t      *testing.T
	rp     RP
	key    *ecdsa.PrivateKey
	id     []byte
	user   []byte // the user handle it stored
	count  uint32
	noUV   bool   // answer without user verification
	origin string // "" = rp.Origin
}

func newAuthenticator(t *testing.T, rp RP) *authenticator {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 32)
	_, _ = rand.Read(id)
	return &authenticator{t: t, rp: rp, key: k, id: id}
}

var b64url = base64.RawURLEncoding

func (a *authenticator) clientData(typ string, opts PasskeyOptions) []byte {
	a.t.Helper()
	raw, _ := json.Marshal(opts.PublicKey)
	var pk struct {
		Challenge string `json:"challenge"`
		User      struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	if err := json.Unmarshal(raw, &pk); err != nil {
		a.t.Fatal(err)
	}
	if pk.User.ID != "" {
		a.user, _ = b64url.DecodeString(pk.User.ID)
	}
	origin := a.origin
	if origin == "" {
		origin = a.rp.Origin
	}
	cd, _ := json.Marshal(map[string]any{"type": typ, "challenge": pk.Challenge, "origin": origin, "crossOrigin": false})
	return cd
}

func (a *authenticator) authData(attested bool) []byte {
	h := sha256.Sum256([]byte(a.rp.ID))
	flags := byte(0x01) // user present
	if !a.noUV {
		flags |= 0x04
	}
	if attested {
		flags |= 0x40
	}
	a.count++
	out := append([]byte{}, h[:]...)
	out = append(out, flags)
	out = binary.BigEndian.AppendUint32(out, a.count)
	if attested {
		out = append(out, make([]byte, 16)...) // AAGUID
		out = binary.BigEndian.AppendUint16(out, uint16(len(a.id)))
		out = append(out, a.id...)
		x, y := a.key.X.FillBytes(make([]byte, 32)), a.key.Y.FillBytes(make([]byte, 32))
		cose, err := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: x, -3: y})
		if err != nil {
			a.t.Fatal(err)
		}
		out = append(out, cose...)
	}
	return out
}

// create answers navigator.credentials.create.
func (a *authenticator) create(opts PasskeyOptions) []byte {
	cd := a.clientData("webauthn.create", opts)
	att, err := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": a.authData(true)})
	if err != nil {
		a.t.Fatal(err)
	}
	out, _ := json.Marshal(map[string]any{
		"id": b64url.EncodeToString(a.id), "rawId": b64url.EncodeToString(a.id), "type": "public-key",
		"response":               map[string]any{"clientDataJSON": b64url.EncodeToString(cd), "attestationObject": b64url.EncodeToString(att)},
		"clientExtensionResults": map[string]any{},
	})
	return out
}

// get answers navigator.credentials.get.
func (a *authenticator) get(opts PasskeyOptions) []byte {
	cd := a.clientData("webauthn.get", opts)
	ad := a.authData(false)
	h := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), h[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, a.key, digest[:])
	if err != nil {
		a.t.Fatal(err)
	}
	out, _ := json.Marshal(map[string]any{
		"id": b64url.EncodeToString(a.id), "rawId": b64url.EncodeToString(a.id), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON": b64url.EncodeToString(cd), "authenticatorData": b64url.EncodeToString(ad),
			"signature": b64url.EncodeToString(sig), "userHandle": b64url.EncodeToString(a.user),
		},
		"clientExtensionResults": map[string]any{},
	})
	return out
}

func TestRPFor(t *testing.T) {
	for host, want := range map[string]RP{
		"panel.example.com:2443": {ID: "panel.example.com", Origin: "https://panel.example.com:2443"},
		"Localhost:2443":         {ID: "localhost", Origin: "https://localhost:2443"},
	} {
		if got, err := RPFor(host, true); err != nil || got != want {
			t.Errorf("%s: %+v %v", host, got, err)
		}
	}
	for _, host := range []string{"192.0.2.1:2443", "[2001:db8::1]:2443", ""} {
		if _, err := RPFor(host, true); !errors.Is(err, ErrPasskeyHost) {
			t.Errorf("%s: %v", host, err)
		}
	}
}

func TestPasskeys(t *testing.T) {
	e := newEnv(t)
	e.createAdmin(t, "root", pw)
	rp := RP{ID: "panel.example.com", Origin: "https://panel.example.com:2443"}
	p := e.principal(t, e.login(t, "root", pw).Token)

	// Adding needs a recent password confirmation.
	stale := *p.Session
	old := e.now.Add(-time.Hour)
	stale.ReauthAt = &old
	if _, err := e.svc.BeginPasskeyRegistration(ctx, &Principal{Login: p.Login, Session: &stale}, rp, "Laptop"); !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("stale: %v", err)
	}
	if _, err := e.svc.BeginPasskeyRegistration(ctx, p, rp, ""); err == nil {
		t.Error("no name")
	}
	key := newAuthenticator(t, rp)
	opts, err := e.svc.BeginPasskeyRegistration(ctx, p, rp, "Laptop")
	if err != nil {
		t.Fatal(err)
	}
	pk, codes, err := e.svc.FinishPasskeyRegistration(ctx, client, p, opts.Ceremony, key.create(opts))
	if err != nil || pk.Name != "Laptop" || pk.Host != "panel.example.com" || len(codes) != recoveryCodeCount {
		t.Fatalf("register: %+v %d %v", pk, len(codes), err)
	}
	// A ceremony is used once.
	if _, _, err := e.svc.FinishPasskeyRegistration(ctx, client, p, opts.Ceremony, key.create(opts)); !errors.Is(err, ErrPasskey) {
		t.Errorf("replayed ceremony: %v", err)
	}
	// The same authenticator cannot be added twice; a second one gets no new codes.
	key2 := newAuthenticator(t, rp)
	opts, _ = e.svc.BeginPasskeyRegistration(ctx, p, rp, "Phone")
	if _, codes, err := e.svc.FinishPasskeyRegistration(ctx, client, p, opts.Ceremony, key2.create(opts)); err != nil || codes != nil {
		t.Fatalf("second: %v %v", codes, err)
	}

	// The password sign-in now asks for a second factor, a passkey among them.
	res := e.login(t, "root", pw)
	if !res.MFARequired || len(res.MFAMethods) != 2 || res.MFAMethods[0] != "passkey" {
		t.Fatalf("login: %+v", res)
	}
	if _, err := e.svc.Authenticate(ctx, res.Token); !errors.Is(err, ErrMFARequired) {
		t.Fatalf("before the passkey: %v", err)
	}
	mo, err := e.svc.BeginPasskeyMFA(ctx, res.Token, rp)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.FinishPasskeyMFA(ctx, client, res.Token, mo.Ceremony, key.get(mo)); err != nil {
		t.Fatalf("mfa: %v", err)
	}
	if _, err := e.svc.Authenticate(ctx, res.Token); err != nil {
		t.Fatalf("after the passkey: %v", err)
	}

	// A recovery code works as the second factor too.
	res = e.login(t, "root", pw)
	if err := e.svc.VerifyMFA(ctx, client, res.Token, codes0(t, e, p)); err != nil {
		t.Errorf("recovery code: %v", err)
	}

	// Signing in with the passkey alone.
	lo, err := e.svc.BeginPasskeyLogin(ctx, rp)
	if err != nil {
		t.Fatal(err)
	}
	lr, err := e.svc.FinishPasskeyLogin(ctx, client, lo.Ceremony, key2.get(lo))
	if err != nil || lr.MFARequired {
		t.Fatalf("passwordless: %+v %v", lr, err)
	}
	if got, err := e.svc.Authenticate(ctx, lr.Token); err != nil || got.Login.Username != "root" || got.Session.ReauthAt == nil {
		t.Fatalf("passwordless session: %v", err)
	}

	// Refusals: another site's origin, no user verification, a cloned key.
	for name, mod := range map[string]func(*authenticator){
		"another origin":       func(a *authenticator) { a.origin = "https://evil.example" },
		"no user verification": func(a *authenticator) { a.noUV = true },
		"a cloned key":         func(a *authenticator) { a.count = 0 },
	} {
		clone := *key
		mod(&clone)
		lo, _ := e.svc.BeginPasskeyLogin(ctx, rp)
		if _, err := e.svc.FinishPasskeyLogin(ctx, client, lo.Ceremony, clone.get(lo)); !errors.Is(err, ErrPasskey) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// An unknown authenticator.
	lo, _ = e.svc.BeginPasskeyLogin(ctx, rp)
	stranger := newAuthenticator(t, rp)
	stranger.user = []byte(p.Login.ID)
	if _, err := e.svc.FinishPasskeyLogin(ctx, client, lo.Ceremony, stranger.get(lo)); !errors.Is(err, ErrPasskey) {
		t.Errorf("stranger: %v", err)
	}

	// A suspended login cannot sign in with its passkey.
	if err := store.SetLoginStatus(ctx, e.db.W, p.Login.ID, store.LoginSuspended); err != nil {
		t.Fatal(err)
	}
	lo, _ = e.svc.BeginPasskeyLogin(ctx, rp)
	if _, err := e.svc.FinishPasskeyLogin(ctx, client, lo.Ceremony, key.get(lo)); !errors.Is(err, ErrLoginDisabled) {
		t.Errorf("suspended: %v", err)
	}
	_ = store.SetLoginStatus(ctx, e.db.W, p.Login.ID, store.LoginActive)

	// Listing and removing; the last one takes the recovery codes with it.
	list, err := e.svc.Passkeys(ctx, p)
	if err != nil || len(list) != 2 || list[0].LastUsedAt == nil {
		t.Fatalf("list: %+v %v", list, err)
	}
	for _, x := range list {
		if err := e.svc.DeletePasskey(ctx, client, p, x.ID); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := store.CountRecoveryCodes(ctx, e.db.R, p.Login.ID); n != 0 {
		t.Errorf("recovery codes left: %d", n)
	}
	if res := e.login(t, "root", pw); res.MFARequired {
		t.Errorf("no passkeys, no second factor: %+v", res)
	}
}

// codes0 makes fresh recovery codes for the test (the ones from the first
// passkey were not kept) and returns one.
func codes0(t *testing.T, e *env, p *Principal) string {
	t.Helper()
	codes, hashes := newRecoveryCodes()
	if err := store.ReplaceRecoveryCodes(ctx, e.db.W, p.Login.ID, hashes); err != nil {
		t.Fatal(err)
	}
	return codes[0]
}
