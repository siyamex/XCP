# ADR-0043: Extra IP addresses are registered, not configured, and a dedicated one moves only the websites

- Status: accepted
- Date: 2026-11-18
- Features: ADM-IP-01 (addresses and their use), ADM-IP-02 (shared and dedicated), ADM-IP-03 (change an account's IP)

## Context

Until now the server had one IPv4 and one IPv6: those of the DNS settings,
which every site's records point to (the public ones behind NAT, ADM-IP-05),
with Apache's virtual hosts on `*:80` and `*:443`. Some customers need an
address of their own: a site shown for the bare IP, or an address kept
apart for reputation. Changing an account's address touches the virtual
hosts, the DNS records and mail's SPF.

## Decision

- **A pool of extra addresses** (`server_ips`, migration 0033): the address
  on the server's interface, and behind NAT the public address the world
  sees, with a note. Admins can only add an address that is on one of the
  interfaces now. It must not be a main address: those of the DNS settings
  and the default routes' source addresses. If an account's site were bound
  to the main address, it would replace every shared site there, because
  Apache only looks at the address's own virtual hosts once one names it.
  The panel does not change the network configuration: addresses are added
  with netplan or at the provider, and the list shows those not registered
  yet, plus a warning for a registered address that has gone.
- **Shared or dedicated:** an address is free or belongs to one account. An
  account has at most one IPv4 and one IPv6 (`UNIQUE (account_id, family)`);
  without one it uses the main addresses. A dedicated address cannot be
  removed. When the account is removed, the address is free again.
- **Websites:** the agent's site request carries the account's dedicated
  addresses. Its virtual hosts become `<VirtualHost 198.51.100.7:80 *:80>`
  (and the same on 443): on the dedicated address the account's sites are
  the only ones, and the first is shown for any name. On the shared
  addresses they are still found by name, so visitors over the other
  family, or with DNS that has not caught up, still get there.
- **DNS:** assigning or taking back moves the A or AAAA records of the
  account's website names (its domains and their www names) from the old
  address to the new one, in its zones, and those zones are served again.
  New domains, new zones and zone resets give those names the account's
  address from the start. Records for other names, and records the user
  pointed elsewhere, stay as they are.
- **Mail stays on the main addresses.** Mail leaves from the main address,
  so `mail.<domain>` keeps pointing there, and the template's `v=spf1 a mx`
  stays right through `mx`. Sending from a dedicated address (ADM-IP-06)
  would be a later step.
- AutoSSL also accepts names that point at a pool address.
- Admins only: `GET`/`POST /server/ips`, `DELETE /server/ips/{id}`,
  `PUT /accounts/{id}/ips {ipv4, ipv6}`; all audited.

## Consequences

- No step can cut the server off its own network: the panel never changes
  interfaces or routes.
- An SPF record a user wrote with `ip4:` of the main address keeps working.
  A user who points `mail` at the dedicated address breaks their own SPF,
  as they would by pointing it anywhere else.
- Not done: configuring addresses on the interfaces, the migration wizard
  (ADM-IP-04), and per-address outgoing mail (ADM-IP-06). Pool addresses
  are not in account backups; a restored account comes back on the shared
  addresses.
