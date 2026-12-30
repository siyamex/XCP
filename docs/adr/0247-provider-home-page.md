# ADR-0247: The hosting provider's home page

Status: accepted (2026-12-29)

## Context

A provider could sell from `/store`, but the server's own name showed nothing and the panel's address showed a sign-in form. WHMCS and others have a public page with themes. Providers asked for a home page they can edit, with prices, sign-in links, themes to choose from and themes of their own.

## Decision

- **Content, not HTML.** An owner (the admins together, and each reseller) writes sections, pages, links and words. The text allows headings, lists, bold and links; everything else is escaped (`site.Markup`). A draft saves itself; visitors see it after Publish.
- **Rendered on the server, without scripts.** The pages have `default-src 'none'` and no `script-src`. The monthly/yearly switch is CSS. Prices are read from the store on each request, so they are never out of date.
- **Themes** are a manifest, a stylesheet and optionally template blocks. Six come with the panel. Admins upload others as a zip; script files are refused, all kinds of pages are tried at upload, and a theme that fails later falls back to the default. Resellers choose, but do not upload: a template can hide or imitate parts of a page on the panel's address.
- **Where it shows.** On the panel at `/` for who has no session (and at `/home` always), for the admins or by a reseller's panel host name. For Apache, xcp-api listens on `127.0.0.1:880`: the server's name on ports 80 and 443 shows the page (or leads to the panel when there is none), and a website of the server can be chosen to show it (the virtual host then proxies there, as for an app of ADR-0059).
- **Port 880** is below 1024 so that no hosting account can take it while the panel restarts and answer in its place. xcp-api gets `CAP_NET_BIND_SERVICE` for that, its only capability.
- **Status page** at `/status`: the services' state from open `service_down` alerts, and incidents and planned work the owner writes.

## Consequences

- A chosen domain shows the page in place of its files; the files stay.
- A picture is public as soon as it is uploaded, at an address that cannot be guessed.
- Domain search shows only on the admins' page: resellers do not sell domains.
- Everything is read on each request. A page takes a few milliseconds, so there is no cache to clear.
