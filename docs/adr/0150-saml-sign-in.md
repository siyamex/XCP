# ADR-0150: SAML 2.0 sign-in for admins

- Status: accepted
- Date: 2026-12-16
- Feature: ADM-SEC-13 (external auth for admins), after ADR-0109 (OpenID Connect)

## Decision

The panel can be a SAML 2.0 **service provider** for an admin's company identity provider (Entra ID, Okta, Keycloak, ADFS, ...), next to OpenID Connect. It uses
`github.com/crewjam/saml` (BSD-2) for the protocol and its XML signature checks, **a new dependency** (with `goxmldsig`, `etree`, `clockwork`); the panel's own code only decides
who may sign in.

- **Settings** (`/server/saml`, admin only): the panel's address, the provider's metadata (an https address, or pasted), a button label, an optional attribute that holds the
  email, optional allowed domains. The panel makes an RSA key pair the first time (the key sealed with the panel's secret box) and publishes its metadata at
  `/api/v1/auth/saml/metadata`, with the entity id and the assertion consumer address to register. Switching on needs metadata that parses and names an identity provider.
- **Start** (`GET /auth/saml/start`): an AuthnRequest by HTTP-Redirect; its id is kept in a sealed cookie for ten minutes.
- **Answer** (`POST /auth/saml/acs`): the one public POST that may come from another site (a `crossSite` flag on that route; every other public POST still refuses a cross-site origin),
  because the provider's page posts it. It is accepted only if the response is signed by a key in the provider's metadata, answers *this browser's* request (the id in the cookie), is
  fresh and addressed to this panel (the library's checks), and **has not been used before** (a request id is good once; kept in memory, so a restart forgets it, while the cookie still
  expires in ten minutes). Encrypted assertions are decrypted with the panel's key.
- **Who signs in**: the email is the configured attribute, else `email`/`mail`/the usual claim names, else a NameID that is an address. It must belong to exactly one **existing, active
  admin login** (as for OpenID Connect): no account is made, a customer or reseller email never matches, and the session is the same as the OIDC one (no second factor, the provider is trusted
  for it, which is why only the admin chooses it).
- Failures go back to `/login?sso_error=<code>` (not_enabled, provider_unreachable, expired, bad_response, no_email, domain_not_allowed, no_account); the reason of a refused answer is logged on
  the server and not shown to the browser. Every attempt is audited.

## Not done

- **Requests are not signed** (many providers do not require it) and **single logout is not implemented**. IdP-initiated sign-in is off (only a sign-in the panel started is accepted).
- The provider's metadata is read when saved and cached for an hour; a certificate rollover at the provider shows up after that hour or after saving again. No automatic metadata signature check.
- Tested against a real SAML identity provider implementation (crewjam's own, on a local port): a full round trip with an encrypted, signed assertion; a replayed answer, an answer to another
  request, a damaged answer, an answer signed by an unknown key, no or garbled cookie, an unknown or non-admin email, domain limit, switched off. **Not tried against Entra ID, Okta, Keycloak or ADFS**,
  and not in a browser.
