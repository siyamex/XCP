# ADR-0087: A customer's own web server directives

- Status: accepted
- Date: 2026-12-07
- Feature: USR-DOM-10 (per-domain custom web server snippets, if allowed by the admin)

## Context

The admin's custom Apache directives (ADM-WEB-03) are raw text: they can load
modules, include any file and map any path. XCP's Apache does not read
`.htaccess`, so a customer who wants a security header, a caching rule or an
error page for their domain had to ask the admin. Handing customers the raw
include would let one of them read another's files or run a handler of the
server's.

## Decision

- **The admin allows it per package**, with a new feature, `web_directives`,
  in the feature list. It is not in the default list. Without it the pages
  and the API refuse (403), and the stored directives of an account whose
  package loses the feature stop being applied (they are kept, and apply again
  if the feature comes back).
- **A short list of directives, checked line by line before anything runs**
  (`agent.CheckUserInclude`; 8 KiB at most): `Header` (set, append, add, merge,
  unset, edit), `ExpiresActive/ByType/Default`, `AddType`, `AddCharset`,
  `AddEncoding`, `AddLanguage`, `AddDefaultCharset`, `ForceType`,
  `DirectoryIndex`, `ErrorDocument` (a message, a path of the site or an
  address), `Redirect`, `RedirectMatch`, `RedirectPermanent`, `RedirectTemp`
  (to an address or a path), `AddOutputFilterByType DEFLATE`,
  `Require all granted|denied` and `Require [not] ip`, `LimitRequestBody` (up
  to 1 GiB), `Options` with only ±Indexes and ±MultiViews, and `FileETag`. They
  may sit in `IfModule`, `Files`, `FilesMatch`, `Location` and `LocationMatch`
  sections, four deep.
- **What is refused, with the line number**: every other directive (so no
  `SetHandler`, `AddHandler`, `Alias`, `Include`, `LoadModule`, `Rewrite*`,
  `Proxy*`, `php_*`, `SetEnv`, `Options` with anything else, authentication),
  other sections (`Directory`, `VirtualHost`, `If`), a line that continues on
  the next, a control character, and any `expr=`, `file(` or `${` anywhere
  (expressions can read files and the server's environment). Arguments are
  checked by shape: header names, content types, file types, paths and
  addresses.
- **Tried before saved**: the directives are put on the account's real
  virtual hosts through the same check as every web change (`apachectl -t`,
  rollback); only if Apache accepts them are they saved. A directive that is on
  the list but not valid in that place (a `Require` outside a section) is
  therefore refused too, and the site stays as it was.
- **Beside the admin's, not instead of them**: stored apart (`domain_user_includes`),
  appended after the admin's directives of the domain. The customer cannot read or
  replace the admin's and the admin's edits do not touch the customer's.
- Same area as the other web settings: sub-users need the websites area. An
  alias follows the domain it shows.

## Consequences

- The list is conservative on purpose. Rewrites would be the most useful
  addition and the riskiest (a substitution can name a file path), so redirects
  have their own page and these directives only redirect to addresses and
  paths of the site.
- A customer's `Header` can add headers to their own site's responses only; it
  cannot reach another account's virtual host.
- Not done: a per-package limit on the size, and a test that runs a directive
  against a copy of the site before applying it (the real check is the point of
  failure, with rollback).
