# ADR-0097: A reseller's own panel host name

- Status: accepted
- Date: 2026-12-08
- Feature: RSL-UI-01 (own branding for their customers: panel URL, a custom hostname with automatic SSL)

## Context

A reseller's customers see the reseller's logo, colours and links (ADR-0046,
ADR-0083), but sign in at the server's address, which is the host's name. A
reseller who sells hosting under its own brand wants `panel.theirbrand.com`, with a
padlock, and the sign-in page there to be theirs.

## Decision

- **A host name in the reseller's branding settings** (`panel_host`, resellers only;
  an admin's panel address is the server's host name in the SSL settings). It
  is a plain, lower-case host name, not a wildcard, not the server's own name, not
  the name of a website on the server, and unique among resellers. The reseller must
  point its DNS (A or AAAA) to this server.
- **A certificate of its own**, issued by the same AutoSSL run as every other
  (HTTP-01 through the web server's challenge folder, which answers for any name that
  reaches the server): saving the name queues a run at once; the nightly run
  renews it. A name that does not point here yet is skipped, with the addresses it
  does point to; a failure is shown with the CA's reason. The reseller sees
  *pending / ready / not ready / failed* under the field. Only the name itself is
  asked for (no `www`). The certificate and its key are kept in
  `panel_host_certs`, the key sealed with the master key; changing or clearing the
  name deletes it.
- **The panel serves it by name**: the TLS listener on 2443 picks the certificate
  by the name the client asks for (SNI): the server's host name certificate for the
  server's name, a reseller's for its own, else the panel's self-signed one as
  before (a minute's cache, so strangers' requests do not each reach the database).
- **The sign-in page of that name is the reseller's**: `GET /branding` answers
  with the reseller's branding over the admin's for a request whose Host is a
  reseller's panel host, without the admin's sign-in message; any other host gets
  the admin's. Signed-in pages already followed the account's owner.
- Nothing else depends on the name: any account can sign in at any of the
  panel's names, sessions and tokens are the same, and the server's own name keeps
  working.

## Consequences

- The reseller's name reaches the panel only where DNS sends it; there is no
  redirect from the server's name.
- Not done: a customer-only restriction (a customer of another owner can sign in
  at a reseller's name and sees the reseller's branding there), a certificate
  upload for names that cannot be validated by HTTP, and a limit on how often a
  reseller may change the name (each change is one ACME order; the CA's rate limits
  apply).
