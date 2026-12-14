# ADR-0109: Single sign-on for admins (OpenID Connect)

- Status: accepted
- Date: 2026-12-14
- Feature: ADM-SEC-13 (external auth for admins: OIDC / SAML: Google, Microsoft, Keycloak). OIDC is done; SAML is not.

## Context

An admin team wants to sign in with the identity they already have (Google Workspace, Microsoft Entra, Keycloak),
with that provider's own two-factor and offboarding, instead of another password.

## Decision

- **Authorization code flow with PKCE (S256)**, state and nonce. `GET /auth/oidc/start` sends the browser to the
  provider; `GET /auth/oidc/callback` finishes. The state, nonce and PKCE verifier live in a short-lived (ten
  minutes), sealed, HttpOnly, SameSite=Lax cookie scoped to the flow's paths: nothing is kept on the server, and a
  callback that was not started in this browser, with another state, or too late, is refused.
- **The provider is configured by an admin** (issuer, client id and secret, redirect address, a name for the button,
  optional allowed email domains). The issuer and the redirect address must be https; http is accepted only for a
  provider on this same machine. The panel reads the provider's discovery document (its `issuer` must equal what was
  typed) and its keys, caches both for ten minutes, and fetches the keys again at most once a minute when a token names a
  key it does not have. The client secret is sealed at rest, never returned and not in the audit log. Redirects are not followed.
- **The ID token is verified by the panel**, not trusted for arriving: the signature must match a key the provider
  published (RS256 or ES256 only; "none" and keyed-hash algorithms are refused), and the issuer, audience (and `azp`
  with several), expiry, not-before and nonce must be right. The `email` must be present and `email_verified` true (a
  setting accepts providers that do not send it, with a warning), and in the allowed domains if any are listed.
- **Matching, never making.** The email is matched, ignoring case, to **one** active admin login (staff logins
  included; support helpers' temporary logins never). No account is created. Two logins with the same address, none, a
  customer or reseller with that address, or a locked login all refuse. The session is a normal one that needs no second
  factor here: the provider's own is trusted, which is why only an admin can set it up and only admin logins can be reached.
  Password sign-in stays as it was; this is an addition.
- **Failures are words, not details.** Each failure sends the browser back to `/login?sso_error=<code>`
  (`not_enabled`, `provider_unreachable`, `provider_refused`, `bad_state`, `expired`, `exchange_failed`, `bad_token`,
  `no_email`, `email_unverified`, `domain_not_allowed`, `no_account`), shown as a sentence; the audit log keeps the reason and
  the address the provider gave (`auth.sso`, denied). A success is the usual `auth.login`, marked as `sso`.

## Consequences

- Whoever controls an address at the provider can sign in as the admin who has it; the provider must be one the host
  trusts, and email addresses of admin logins must be set and unique.
- Removing an admin at the provider does not end sessions already open here, only the next sign-in.
- Not done: SAML, mapping provider groups to staff areas, creating admin logins on first sign-in, single sign-on for
  resellers and customers, and refresh or back-channel logout.
