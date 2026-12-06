# ADR-0070: Dynamic DNS with a secret token

- Status: accepted
- Date: 2026-12-06
- Feature: USR-DNS-06 (dynamic DNS: update a record with a secret URL / token)

## Context

A home server, a camera or a router has an address that changes. Its owner
wants a name in their own domain that follows it, updated by the device
itself, without signing in to the panel.

## Decision

- **A dynamic host is a name in one of the account's zones** (`home` in
  `example.com`) with a token of its own. It needs the DNS feature, like
  the record editor, and a sub-user needs the DNS area.
- **The update is one public address**, `GET` or `POST
  /api/v1/ddns/update`, with no session. The token is the only credential.
  It is read from an `Authorization: Bearer` header, from the password of
  HTTP Basic (what routers send, whatever the user name), or from the
  `token` parameter, **never from the path**: the panel's request log keeps
  the path, and not the query or the headers. The address is `ip` (or
  `myip`) and `ip6`; with none, the one the request comes from. The answer
  is one line, `good <addresses>` or `nochg <addresses>`.
- **The tokens are 256 random bits**, prefixed `xddns_` so that a secret
  scanner can tell what it found. Only their SHA-256 is kept; with that
  much randomness a plain hash is as good as a slow one, and it lets the
  update find its host with one lookup. A token is shown once, when the
  host is made or renewed. Renewing ends the old one at once.
- **What an update does.** An IPv4 address sets the host's A record, an
  IPv6 address its AAAA record, and the other kind is left as it is. It goes
  through the same change as the record editor: the zone is checked, saved,
  the DNS server's job is queued, the change is audited (as the system, with
  the address it came from). An update that changes nothing queues nothing.
  Only unicast addresses are accepted, so not loopback, unspecified,
  multicast or link-local ones.
- **A name must be the host's alone.** It may hold one A and one AAAA
  record, which the host takes over, and nothing else: a name with a CNAME,
  MX, TXT or several addresses is refused, when the host is made and again at
  each update.
- **Limits.**
  - Wrong tokens are counted per caller address: after 20 in a minute the
    address is refused for five minutes, even with a right token. The count
    is in memory, as the sign-in's is.
  - A host's addresses change at most once in ten seconds (429).
  - At most 20 hosts per account.
  - Updates for one host are done one at a time, so two at once cannot make
    two records.
- **Account life.** A suspended account's hosts do not update. The hosts
  are part of the account's backup. Removing a host ends its token and
  leaves its records as they are.

## Consequences

- The token is a password for one name. It travels in the update address,
  so it can be in a router's configuration, a script, or the history of a
  browser that was used to try it. Renewing it is the cure.
- The panel is reached on its own port, so the caller's address is the
  connection's. Behind a proxy that would be the proxy's address.
- The TTL of a host (60 to 3600, default 120) applies to the records when
  they change.
- Not done: the dyndns2 path `/nic/update` (the endpoint does speak its
  Basic login and its one-line answer), several names per token, update
  history.
