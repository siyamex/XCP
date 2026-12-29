# ADR-0239: Dynamic DNS for dyndns2 routers, and an update history

- Status: accepted
- Date: 2026-12-29
- Feature: USR-DNS-06 (the parts ADR-0070 left for later)

## Context

ADR-0070 gave dynamic hosts an update address at `/api/v1/ddns/update`. Most home routers cannot call any
address you give them. They offer a "DynDNS" or "Custom" choice that speaks the dyndns2 protocol: it calls
`/nic/update` on a server name, sends the password by HTTP Basic, and reads one word back. The owner also could
not see when or from where a name last changed, beyond the most recent change.

## Decision

- `/nic/update` (GET or POST), outside `/api/v1` because these clients expect plain words, never JSON:
  - it reads `hostname` (the first one when several are given), `myip`, and the token as the Basic password,
    with any user name;
  - it uses the same update as `/api/v1/ddns/update`, including the count of wrong tokens per address and the
    10-second limit between changes;
  - when `hostname` is given, it must be the token's host, compared in any case and with or without the
    trailing dot;
  - the answer is always 200 with `good <addresses>`, `nochg <addresses>`, `badauth`, `nohost` (another name,
    or a host that is switched off), `dnserr` (a bad address, or the name has other records now) or `911` (rate
    limited, with Retry-After, or an internal error).
- Every change of a host's addresses is recorded in `ddns_updates` (migration 0144): the time, the addresses
  and the address the change came from. The newest 50 per host are kept. Calls that change nothing are not
  recorded, so a router that checks in every five minutes does not fill the list.
  `GET /api/v1/ddns/{id}/history` returns them, and the Dynamic DNS page has a History button on each name.
- The token box on the page shows the dyndns2 settings (server, host name, password) next to the others.

## Consequences

- A router whose dyndns2 settings take only a server name, with no port, calls port 443. The panel must be
  reachable there, directly or through a proxy, for those routers. Routers that take a full address can use
  the panel's own port.
- dyndns2's `abuse` and `!yours` answers are not used. Clients treat `abuse` as permanent, and a rate limit here
  passes within seconds.
