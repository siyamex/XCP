# ADR-0048: Passkeys sign in alone or as the second factor, bound to the host the browser used

- Status: accepted
- Date: 2026-11-19
- Feature: 07-security §2 (WebAuthn/passkeys); roadmap P2 "passkeys"

## Context

Two-factor sign-in so far meant TOTP codes and recovery codes. Passkeys
(WebAuthn) resist phishing and are easier to use. The panel is reached at
`https://<host>:2443`, sometimes by more than one name, and sometimes by IP
address.

## Decision

- **Library:** `github.com/go-webauthn/webauthn` checks the ceremonies.
  Passkeys are kept in `passkeys` (migration 0037): the credential record as
  JSON (public key, sign count, flags), the host it was made for, and when
  it was last used. They are not in account backups.
- **The relying party is the host in the address bar.** Each ceremony gets
  its own WebAuthn instance, with the RP ID set to the request's host name
  and the only allowed origin set to `https://<Host>`. A passkey works on
  the name it was added on. An IP address cannot have passkeys (WebAuthn
  needs a domain), so the panel says so (409 `passkey_host`). Ceremonies
  live in xcp-api's memory for five minutes and can be finished once.
- **Registration** is from the Security page:
  - The password must have been confirmed in the last ten minutes (as for
    other 2FA changes). A fresh password sign-in counts.
  - User verification and a discoverable credential are required; the
    panel asks for no attestation.
  - At most 10 passkeys per login.
  - A login without an authenticator app or recovery codes gets ten
    recovery codes, shown once.
  - Removing a passkey also needs the recent confirmation. Removing the
    last one (with no app) removes the recovery codes; turning off the app
    keeps them while passkeys remain.
- **Sign-in:**
  - **With a passkey alone** (`/auth/passkey/*`): the browser offers its
    passkeys for the host, and the server finds the login from the
    credential. User verification is required (PIN, fingerprint, face), so
    a passkey sign-in counts as both factors: the session is complete and
    counts as a fresh password confirmation.
  - **As the second factor** after the password (`/auth/2fa/passkey/*`):
    allowed for the login's own passkeys only.
  - The login answer says which second factors a login has
    (`mfa_methods`).
  - Refused are a wrong signature, another origin, missing user
    verification, a sign count that went backwards (a cloned key), unknown
    keys and suspended logins. The usual rate limits apply.
- **The 2FA policy** (ADM-SEC-08) counts a passkey as two-factor set up. A
  login that must enrol can add one before anything else.

## Consequences

- An admin who reaches the panel by several names needs a passkey for
  each. Reaching it by IP address means password and TOTP only.
- Passkeys are verified in CI by a pure-Python software authenticator
  (`passkeys.py`), and in a real browser with Chrome's virtual
  authenticator.
- Not done: admins resetting another login's passkeys (they can suspend
  it or reset its password), passkey names after creation, and conditional
  UI (autofill).
