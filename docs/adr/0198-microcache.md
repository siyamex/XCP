# ADR-0198: Nginx microcache, per domain

- Status: accepted
- Date: 2026-12-27
- Feature: ADM-WEB-09 (P5)

## Context

A page that is busy for a moment, such as a post that was just shared, sends the same request to PHP many times a second. If the
front keeps the answer for a few seconds, PHP sees that burst once. With Nginx in front of Apache (ADR-0057), Nginx can do this
without another service.

## Decision

- A domain's web settings gain `microcache`, which the account turns on or off. It works only while Nginx is in front. With
  Apache alone it is stored and does nothing, and the setting's label says so.
- The agent keeps one file per account in `/etc/xcp/microcache/<user>`, listing the cached host names (the domain and its `www.`
  name, or a wildcard as it is). It writes the file on every site apply and removes it when the account has none or is removed.
  The Nginx front configuration is built from all these files.
- The rendered Nginx configuration:
  - only when some site is cached, it sets up a `proxy_cache_path` under `/var/lib/nginx/xcp-microcache` (Nginx creates it for
    its workers; 1 GB at most, unused entries go after 10 minutes);
  - it adds a `hostnames` map of the cached names;
  - both proxy locations (HTTP and HTTPS) then cache 200, 301 and 302 answers for 5 seconds, keyed by scheme, host and URI;
  - it uses `proxy_cache_lock` and serves a stale answer while one is being fetched again.
- What it skips:
  - a request with any cookie or an `Authorization` header is never answered from the cache and never stored, so a signed-in
    visitor's page can't reach anyone else;
  - Nginx's own rules still apply: only GET and HEAD, no answer that sets a cookie, nothing marked `private`, `no-cache` or
    `no-store`.
- Cached sites get an `X-Cache` header (MISS, HIT, BYPASS, EXPIRED). Other sites get none.

## Consequences

- Varnish is not offered. Nginx covers the same need without another daemon, another port or rules to keep in step with it.
- A site that shows different content to visitors without cookies (by address or by `User-Agent`, say) should not turn it on.
  The key is the host and the URI only.
- Purging is not needed: 5 seconds is the most a change waits.
- On the test server: three anonymous requests gave MISS, HIT, HIT with the same body; requests with a cookie or credentials
  gave BYPASS; the answer had EXPIRED after 6 seconds; POST was not cached; an uncached site had no header.
