# ADR-0071: A maintenance page per domain

- Status: accepted
- Date: 2026-12-06
- Feature: USR-WEB-12 (maintenance mode page per domain)

## Context

A customer who updates a site, moves a database or restores a backup wants
visitors to see "back soon", and search engines to know it is temporary,
without taking the domain down or editing files.

## Decision

- **One switch per domain**, with a title, a message, a time to try again
  and a list of addresses that still see the site. It is kept in the
  domain's web options, but has an endpoint of its own
  (`PUT /domains/{id}/maintenance`): saving the other web settings keeps it
  as it is, as it keeps the protected folders, so an unrelated save can
  neither switch it off nor on.
- **What Apache does.** At the top of the domain's options, before the
  hotlink rules and the redirects, every request except the certificate
  checks (`/.well-known/acme-challenge/`) and those from the allowed
  addresses gets `RewriteRule ^ - [R=503,L]`. The page is Apache's
  `ErrorDocument 503` as one line of text, and `Retry-After` is set on 503
  answers. It is the same in the HTTP and the HTTPS vhost, so a domain that
  forces HTTPS is first sent to HTTPS and then shown the page.
  - It is checked on Apache 2.4.58 that the rule answers before a
    `ProxyPass`, so the domains served by an app are in maintenance too.
  - A 503 with `Retry-After` tells search engines that the outage is
    temporary, so the site does not lose its ranking.
- **The page has no markup of the customer's.** The title and message are
  plain text of one line (80 and 500 characters), escaped for HTML and for
  the directive. A page of their own would need its files to be served in
  maintenance too, so it is not offered.
- **Addresses.** The list takes addresses and networks (IPv4 and IPv6) and
  is matched with `-ipmatch`; not "everyone". With an empty list nobody
  sees the site, the owner included, and the page says so.
- **Aliases** show the settings of the domain they alias, so they are in
  maintenance with it. The `~user` preview address of an account is turned
  off while a domain in its public folder is in maintenance, as it is for
  blocked addresses and protected folders: it would show the site.
- **Who.** The websites area of a sub-user, like the other web settings. The
  change is audited as `domain.maintenance`.

## Consequences

- Mail, FTP, DNS and the app's own background work are not affected: it is
  only the web server's answer for that domain.
- A site behind a CDN or proxy sees the proxy's address, so the allow list
  is of no use there.
- Not done: a custom page (HTML file), scheduled maintenance windows.
