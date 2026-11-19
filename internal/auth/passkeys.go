package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Passkeys (ADR-0048).
var (
	// ErrPasskey is a passkey answer that does not verify.
	ErrPasskey = errors.New("the passkey could not be verified")
	// ErrPasskeyHost is a panel reached by IP address: passkeys need a name.
	ErrPasskeyHost = errors.New("passkeys need the panel's host name in the address bar, not an IP address")
)

// Bounds of passkeys.
const (
	MaxPasskeys      = 10
	ceremonyTTL      = 5 * time.Minute
	maxCeremonies    = 10000
	passkeyReauthFor = 10 * time.Minute
)

// RP is where a ceremony runs: the host name the browser shows and the
// page's origin. Passkeys are bound to the host name.
type RP struct {
	ID     string // host name
	Origin string // scheme://host[:port]
}

// RPFor derives the relying party from a request's Host and scheme. A host
// that is an IP address cannot have passkeys.
func RPFor(host string, secure bool) (RP, error) {
	h := host
	if hh, _, err := net.SplitHostPort(host); err == nil {
		h = hh
	}
	h = strings.ToLower(strings.Trim(h, "[]"))
	if h == "" || net.ParseIP(h) != nil {
		return RP{}, ErrPasskeyHost
	}
	scheme := "https"
	if !secure {
		scheme = "http"
	}
	return RP{ID: h, Origin: scheme + "://" + strings.ToLower(host)}, nil
}

func (s *Service) webAuthn(rp RP) (*webauthn.WebAuthn, error) {
	return webauthn.New(&webauthn.Config{
		RPDisplayName: s.opt.Issuer, RPID: rp.ID, RPOrigins: []string{rp.Origin},
	})
}

// ceremony is a WebAuthn exchange between its begin and finish.
type ceremony struct {
	kind    string // register, login, mfa
	loginID string // register and mfa
	name    string // register: the passkey's name
	rp      RP
	session webauthn.SessionData
	expires time.Time
}

type ceremonies struct {
	mu sync.Mutex
	m  map[string]*ceremony
}

func (c *ceremonies) put(cer *ceremony) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id := hex.EncodeToString(b)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]*ceremony{}
	}
	now := time.Now()
	for k, v := range c.m {
		if now.After(v.expires) {
			delete(c.m, k)
		}
	}
	if len(c.m) >= maxCeremonies {
		return "", &RateLimitedError{RetryAfter: time.Minute}
	}
	cer.expires = now.Add(ceremonyTTL)
	c.m[id] = cer
	return id, nil
}

// take returns and forgets a ceremony: each can be finished once.
func (c *ceremonies) take(id, kind string) (*ceremony, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cer, ok := c.m[id]
	delete(c.m, id)
	if !ok || cer.kind != kind || time.Now().After(cer.expires) {
		return nil, ErrPasskey
	}
	return cer, nil
}

// waUser is a login as the WebAuthn library sees it.
type waUser struct {
	l     *store.Login
	creds []webauthn.Credential
}

func (u *waUser) WebAuthnID() []byte                         { return []byte(u.l.ID) }
func (u *waUser) WebAuthnName() string                       { return u.l.Username }
func (u *waUser) WebAuthnDisplayName() string                { return u.l.Username }
func (u *waUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

func (s *Service) waUser(ctx context.Context, l *store.Login) (*waUser, []store.Passkey, error) {
	pks, err := store.LoginPasskeys(ctx, s.db.R, l.ID)
	if err != nil {
		return nil, nil, err
	}
	u := &waUser{l: l}
	for _, pk := range pks {
		var c webauthn.Credential
		if err := json.Unmarshal([]byte(pk.Credential), &c); err != nil {
			return nil, nil, err
		}
		u.creds = append(u.creds, c)
	}
	return u, pks, nil
}

// HasPasskeys reports whether a login has any passkey.
func (s *Service) HasPasskeys(ctx context.Context, loginID string) bool {
	if s.db == nil {
		return false
	}
	n, err := store.CountPasskeys(ctx, s.db.R, loginID)
	return err == nil && n > 0
}

// Passkey is a passkey as its owner sees it.
type Passkey struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Host       string     `json:"host"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

// Passkeys lists the caller's passkeys.
func (s *Service) Passkeys(ctx context.Context, p *Principal) ([]Passkey, error) {
	pks, err := store.LoginPasskeys(ctx, s.db.R, p.Login.ID)
	if err != nil {
		return nil, err
	}
	out := make([]Passkey, 0, len(pks))
	for _, pk := range pks {
		out = append(out, Passkey{ID: pk.ID, Name: pk.Name, Host: pk.RPID, CreatedAt: pk.CreatedAt, LastUsedAt: pk.LastUsedAt})
	}
	return out, nil
}

// PasskeyOptions are what the browser passes to navigator.credentials.
type PasskeyOptions struct {
	Ceremony  string `json:"ceremony"`
	PublicKey any    `json:"publicKey"`
}

// BeginPasskeyRegistration starts adding a passkey to the caller's login.
// The password must have been confirmed in the last ten minutes.
func (s *Service) BeginPasskeyRegistration(ctx context.Context, p *Principal, rp RP, name string) (PasskeyOptions, error) {
	if err := s.RequireReauth(p, passkeyReauthFor); err != nil {
		return PasskeyOptions{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 64 || strings.ContainsAny(name, "\r\n") {
		return PasskeyOptions{}, &validate.Error{Field: "name", Code: validate.CodeRequired, Message: "a name of at most 64 characters, like \"Laptop\""}
	}
	u, pks, err := s.waUser(ctx, p.Login)
	if err != nil {
		return PasskeyOptions{}, err
	}
	if len(pks) >= MaxPasskeys {
		return PasskeyOptions{}, apperr.NewConflict("too_many", "at most 10 passkeys")
	}
	w, err := s.webAuthn(rp)
	if err != nil {
		return PasskeyOptions{}, err
	}
	exclude := make([]protocol.CredentialDescriptor, 0, len(u.creds))
	for _, c := range u.creds {
		exclude = append(exclude, c.Descriptor())
	}
	creation, sess, err := w.BeginRegistration(u,
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey: protocol.ResidentKeyRequirementRequired, RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification: protocol.VerificationRequired,
		}),
		webauthn.WithExclusions(exclude),
		webauthn.WithConveyancePreference(protocol.PreferNoAttestation),
	)
	if err != nil {
		return PasskeyOptions{}, err
	}
	id, err := s.cer.put(&ceremony{kind: "register", loginID: p.Login.ID, name: name, rp: rp, session: *sess})
	if err != nil {
		return PasskeyOptions{}, err
	}
	return PasskeyOptions{Ceremony: id, PublicKey: creation.Response}, nil
}

// FinishPasskeyRegistration checks the browser's answer and stores the
// passkey. A login that had neither an authenticator app nor recovery codes
// gets recovery codes, returned once.
func (s *Service) FinishPasskeyRegistration(ctx context.Context, c Client, p *Principal, ceremonyID string, answer []byte) (Passkey, []string, error) {
	cer, err := s.cer.take(ceremonyID, "register")
	if err != nil || cer.loginID != p.Login.ID {
		return Passkey{}, nil, ErrPasskey
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(answer)
	if err != nil {
		return Passkey{}, nil, ErrPasskey
	}
	u, _, err := s.waUser(ctx, p.Login)
	if err != nil {
		return Passkey{}, nil, err
	}
	w, err := s.webAuthn(cer.rp)
	if err != nil {
		return Passkey{}, nil, err
	}
	cred, err := w.CreateCredential(u, cer.session, parsed)
	if err != nil {
		s.opt.Log.Info("passkey registration refused", "login", p.Login.Username, "err", err)
		return Passkey{}, nil, ErrPasskey
	}
	raw, err := json.Marshal(cred)
	if err != nil {
		return Passkey{}, nil, err
	}
	pk := store.Passkey{ID: ids.New(), LoginID: p.Login.ID, Name: cer.name, CredentialID: cred.ID, Credential: string(raw), RPID: cer.rp.ID, CreatedAt: s.now().UTC()}
	var codes []string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.InsertPasskey(ctx, tx, &pk); errors.Is(err, store.ErrConflict) {
			return apperr.NewConflict("exists", "this passkey is registered already")
		} else if err != nil {
			return err
		}
		if !p.Login.TOTPEnabled() {
			n, err := store.CountRecoveryCodes(ctx, tx, p.Login.ID)
			if err != nil {
				return err
			}
			if n == 0 {
				var hashes [][]byte
				codes, hashes = newRecoveryCodes()
				if err := store.ReplaceRecoveryCodes(ctx, tx, p.Login.ID, hashes); err != nil {
					return err
				}
			}
		}
		return s.audit.RecordTx(ctx, tx, s.event(c, p, "auth.passkey.add", map[string]any{"name": pk.Name, "host": pk.RPID}))
	})
	if err != nil {
		return Passkey{}, nil, err
	}
	return Passkey{ID: pk.ID, Name: pk.Name, Host: pk.RPID, CreatedAt: pk.CreatedAt}, codes, nil
}

// DeletePasskey removes one of the caller's passkeys, after a recent
// password confirmation. Without passkeys and an authenticator app, the
// recovery codes go too.
func (s *Service) DeletePasskey(ctx context.Context, c Client, p *Principal, id string) error {
	if err := s.RequireReauth(p, passkeyReauthFor); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeletePasskey(ctx, tx, p.Login.ID, id); err != nil {
			return err
		}
		if n, err := store.CountPasskeys(ctx, tx, p.Login.ID); err != nil {
			return err
		} else if n == 0 && !p.Login.TOTPEnabled() {
			if err := store.ReplaceRecoveryCodes(ctx, tx, p.Login.ID, nil); err != nil {
				return err
			}
		}
		return s.audit.RecordTx(ctx, tx, s.event(c, p, "auth.passkey.remove", map[string]any{"id": id}))
	})
}

// BeginPasskeyLogin starts a sign-in with a passkey alone: the browser
// offers the passkeys it has for this host.
func (s *Service) BeginPasskeyLogin(_ context.Context, rp RP) (PasskeyOptions, error) {
	w, err := s.webAuthn(rp)
	if err != nil {
		return PasskeyOptions{}, err
	}
	assertion, sess, err := w.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return PasskeyOptions{}, err
	}
	id, err := s.cer.put(&ceremony{kind: "login", rp: rp, session: *sess})
	if err != nil {
		return PasskeyOptions{}, err
	}
	return PasskeyOptions{Ceremony: id, PublicKey: assertion.Response}, nil
}

// verifyAssertion checks a sign-in answer against the login that owns the
// passkey and stores the passkey's new sign count.
func (s *Service) verifyAssertion(ctx context.Context, cer *ceremony, answer []byte, discoverable bool) (*store.Login, *store.Passkey, error) {
	parsed, err := protocol.ParseCredentialRequestResponseBytes(answer)
	if err != nil {
		return nil, nil, ErrPasskey
	}
	pk, err := store.PasskeyByCredentialID(ctx, s.db.R, parsed.RawID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, ErrPasskey
	}
	if err != nil {
		return nil, nil, err
	}
	if !discoverable && pk.LoginID != cer.loginID {
		return nil, nil, ErrPasskey
	}
	l, err := s.db.LoginByID(ctx, pk.LoginID)
	if err != nil {
		return nil, nil, ErrPasskey
	}
	u, _, err := s.waUser(ctx, l)
	if err != nil {
		return nil, nil, err
	}
	w, err := s.webAuthn(cer.rp)
	if err != nil {
		return nil, nil, err
	}
	var cred *webauthn.Credential
	if discoverable {
		_, cred, err = w.ValidatePasskeyLogin(func(_, handle []byte) (webauthn.User, error) {
			if !bytes.Equal(handle, u.WebAuthnID()) {
				return nil, ErrPasskey
			}
			return u, nil
		}, cer.session, parsed)
	} else {
		cred, err = w.ValidateLogin(u, cer.session, parsed)
	}
	if err != nil || cred.Authenticator.CloneWarning {
		s.opt.Log.Info("passkey sign-in refused", "login", l.Username, "err", err)
		return l, nil, ErrPasskey
	}
	raw, err := json.Marshal(cred)
	if err != nil {
		return nil, nil, err
	}
	if err := store.UsePasskey(ctx, s.db.W, pk.ID, string(raw), s.now()); err != nil {
		return nil, nil, err
	}
	return l, pk, nil
}

// FinishPasskeyLogin signs in with a passkey alone and starts a full
// session (the passkey verified its user: two factors in one).
func (s *Service) FinishPasskeyLogin(ctx context.Context, c Client, ceremonyID string, answer []byte) (LoginResult, error) {
	ipKey := "ip:" + c.IP
	if ok, wait := s.ipLimit.Allowed(ipKey); !ok {
		return LoginResult{}, &RateLimitedError{RetryAfter: wait}
	}
	cer, err := s.cer.take(ceremonyID, "login")
	if err != nil {
		s.ipLimit.Fail(ipKey)
		return LoginResult{}, err
	}
	l, pk, err := s.verifyAssertion(ctx, cer, answer, true)
	if err != nil {
		s.ipLimit.Fail(ipKey)
		if errors.Is(err, ErrPasskey) {
			s.record(ctx, c, l, "auth.login", audit.ResultDenied, map[string]any{"reason": "bad_passkey"})
		}
		return LoginResult{}, err
	}
	if l.Status != store.LoginActive {
		s.record(ctx, c, l, "auth.login", audit.ResultDenied, map[string]any{"reason": "login_" + l.Status})
		return LoginResult{}, ErrLoginDisabled
	}
	now := s.now()
	token, idHash := newToken()
	sess := &store.Session{
		IDHash: idHash, LoginID: l.ID, MFAPassed: true, IP: c.IP, UserAgent: truncate(c.UserAgent, 512),
		CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(s.sessionMax()), ReauthAt: &now,
	}
	if err := s.db.CreateSession(ctx, sess); err != nil {
		return LoginResult{}, err
	}
	_ = s.db.TouchLastLogin(ctx, l.ID, now)
	s.record(ctx, c, l, "auth.login", audit.ResultOK, map[string]any{"mfa": "passkey", "passkey": pk.Name})
	return LoginResult{Token: token, MustChangePassword: l.MustChangePassword}, nil
}

// BeginPasskeyMFA starts the second factor of a password sign-in with one
// of the login's passkeys.
func (s *Service) BeginPasskeyMFA(ctx context.Context, token string, rp RP) (PasskeyOptions, error) {
	sess, err := s.sessionFor(ctx, token)
	if err != nil {
		return PasskeyOptions{}, err
	}
	if sess.MFAPassed {
		return PasskeyOptions{}, ErrTOTPState
	}
	l, err := s.db.LoginByID(ctx, sess.LoginID)
	if err != nil {
		return PasskeyOptions{}, err
	}
	u, _, err := s.waUser(ctx, l)
	if err != nil {
		return PasskeyOptions{}, err
	}
	if len(u.creds) == 0 {
		return PasskeyOptions{}, ErrTOTPState
	}
	w, err := s.webAuthn(rp)
	if err != nil {
		return PasskeyOptions{}, err
	}
	assertion, ws, err := w.BeginLogin(u, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return PasskeyOptions{}, err
	}
	id, err := s.cer.put(&ceremony{kind: "mfa", loginID: l.ID, rp: rp, session: *ws})
	if err != nil {
		return PasskeyOptions{}, err
	}
	return PasskeyOptions{Ceremony: id, PublicKey: assertion.Response}, nil
}

// FinishPasskeyMFA completes a password sign-in with a passkey.
func (s *Service) FinishPasskeyMFA(ctx context.Context, c Client, token, ceremonyID string, answer []byte) error {
	sess, err := s.sessionFor(ctx, token)
	if err != nil {
		return err
	}
	if sess.MFAPassed {
		return nil
	}
	key := "mfa:" + sess.LoginID
	if ok, wait := s.userLimit.Allowed(key); !ok {
		return &RateLimitedError{RetryAfter: wait}
	}
	cer, err := s.cer.take(ceremonyID, "mfa")
	if err != nil || cer.loginID != sess.LoginID {
		s.userLimit.Fail(key)
		return ErrPasskey
	}
	l, pk, err := s.verifyAssertion(ctx, cer, answer, false)
	if err != nil {
		s.userLimit.Fail(key)
		if errors.Is(err, ErrPasskey) {
			s.record(ctx, c, l, "auth.login", audit.ResultDenied, map[string]any{"reason": "bad_passkey"})
		}
		return err
	}
	s.userLimit.Reset(key)
	now := s.now()
	if err := s.db.PassSessionMFA(ctx, sess.IDHash, now, now.Add(s.sessionMax())); err != nil {
		return err
	}
	_ = s.db.TouchLastLogin(ctx, l.ID, now)
	s.record(ctx, c, l, "auth.login", audit.ResultOK, map[string]any{"mfa": "passkey", "passkey": pk.Name})
	return nil
}
