# ADR-0088: A temporary preview name for a site

- Status: accepted
- Date: 2026-12-07
- Feature: USR-DOM-08 (site preview URL: a temporary URL before DNS points to the server)

## Context

A customer who moves a site here wants to look at it before changing the domain's
DNS, since a mistake then shows to every visitor. The usual answers are a hosts
file edit on the customer's computer, which many cannot do, or the `~user` URL of
ADM-WEB-10, which serves static files of the primary domain only and not PHP.

## Decision

- **A preview domain, set by the admin** (the server setting `web.preview_domain`,
  empty by default): a domain with a wildcard DNS record (`*.preview.example.com`)
  that points to this server. Without it there are no previews, and turning one
  on is refused (409).
- **One name per domain, made from the domain**: its name with dashes for dots,
  and the last six characters of its ID so that two domains never share a name,
  under the preview domain, such as `shop-example-com-a1b2c3.preview.example.com`.
  The label is cut to 63 characters. It is not for aliases and wildcard domains.
- **A switch per domain, off by default** (the customer's, with the web
  settings' own form and route): a preview shows the site to anyone who knows
  the name, so it is not on until asked for.
- **A virtual host of its own** next to the domain's: the same document root,
  PHP and settings, the custom directives and the maintenance page, so the
  preview is the site and not a sample of it, but over HTTP only (a wildcard
  certificate for the preview domain is the admin's to give, and a forced
  redirect to HTTPS of the real name must not apply to it). Every answer carries
  `X-Robots-Tag: noindex, nofollow`.
- **The agent only takes a plain host name** for it (lower case labels of letters,
  digits and dashes, two or more); anything else is dropped, so a bad value cannot
  put text into the configuration.
- Changing or removing the preview domain applies every site again, so every
  preview follows it.

## Consequences

- A preview for a site that redirects to its real domain by itself (WordPress's
  siteurl) will send the visitor there; it shows the site's own redirect
  behaviour as it will be. Search and replace of the address is the WordPress
  manager's job.
- Mail and DNS of the domain are not part of the preview.
- Not done: HTTPS previews, and an expiry (the switch is on until turned off).
