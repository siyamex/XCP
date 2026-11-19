# ADR-0050: Mail apps find their settings through Apache and a loopback responder in xcp-api

- Status: accepted
- Date: 2026-11-19
- Feature: USR-MAIL-12 (mail client setup: autoconfig, autodiscover, Apple profile)

## Context

Customers set up mail apps by hand from the settings on the mail page. Mail
apps can find the settings by themselves:
- Thunderbird asks `https://autoconfig.<domain>/mail/config-v1.1.xml` and
  `https://<domain>/.well-known/autoconfig/mail/config-v1.1.xml`.
- Outlook POSTs an XML request to `/autodiscover/autodiscover.xml` on the
  domain or on `autodiscover.<domain>`.
- iPhones and Macs install configuration profiles.

A static file cannot answer Outlook's POST, and these paths live on the
customers' websites.

## Decision

- **Apache passes the three paths to xcp-api**, for every site: the
  `ProxyPass` lines sit in `xcp.conf` outside the virtual hosts, like the
  ACME challenge path, and xcp-install enables `proxy_http`. xcp-api answers
  them on `127.0.0.1:2444`, a plain-HTTP listener that only Apache reaches
  (`mail.AutoconfigHandler`). It needs no session and shows only the
  server's public mail settings.
- **Only the server's own domains are answered:** the address's domain (or
  the forwarded host, without `autoconfig.`) must be one of the server's
  domains, otherwise 404.
  - Thunderbird gets IMAP 993 and POP3 995 (SSL), and SMTP 465 (SSL) and
    587 (STARTTLS), on the server's mail host name, with the full address
    as user name.
  - Outlook gets IMAP and SMTP with the address as login.
- **Apple:** `GET /mailboxes/{id}/profile` downloads an unsigned
  `.mobileconfig` for one mailbox, for its owner only. It has no password;
  the device asks for it.
- No DNS records are added. `autoconfig.<domain>` works where the zone
  points that name here (a wildcard or a record the user adds), and the
  `.well-known` path works on every website hosted here.

## Consequences

- A customer site cannot serve its own file at these three paths; they
  were made for this.
- Unsigned profiles show as "Unverified" on Apple devices.
- Not done: `autodiscover` SRV records and DNS entries in the zone
  template, and signed profiles.
