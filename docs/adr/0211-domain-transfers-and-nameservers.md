# ADR-0211: Domain transfers, name servers, and registrars through a bridge

- Status: accepted
- Date: 2026-12-28
- Feature: M7 domain transfers, name server management, more registrars (P0)

## Context

The store could register and renew domains, at Namecheap or by hand (ADR-0141, ADR-0177). Three things were missing:

- A domain registered elsewhere could not be moved here.
- Nobody could change a domain's name servers at the registrar from the panel.
- Namecheap was the only registrar.

## Decision

### Transfers

The store's domain search marks a sold ending that is already registered as `transferable`. The buyer can then order a transfer:

- They give the auth (EPP) code from the current registrar.
- They pay one year at the domain's price, because a transfer adds a year at most registries.
- The code is sealed in the order (`orders.transfer_code`, migration 0125).

After the payment:

- **With a registrar set:** the transfer is sent there (Namecheap `domains.transfer.create`, or the bridge's `transfer`). The code is then
  forgotten, and the order waits with a note.
- **With none:** the admin reads the code once with "Show transfer code" (each look is audited) and makes the transfer by hand.

When the registrar reports the transfer done, the admin marks the order registered. The domain's end is then read from the registry
(RDAP), because a transfer keeps the time left. If RDAP cannot be asked, the end is one year from that day.

### Name servers

- The registrar settings take a list of name servers. Each new domain is registered with them, for example this panel's own.
- The admin, and a customer who owns the domain, can read a domain's name servers at the registrar and change them (2 to 12).
- A customer owns a domain that was bought for their account, or bought with their email address once they have confirmed that
  address (ADR-0206). The customer page lists these as "My domains".
- A domain registered by hand answers `by_hand`, because a person changes those.

### Other registrars

Registrar kind `bridge` uses the signed protocol of the payment gateway bridge (ADR-0210). XCP posts these actions, and the bridge
answers 2xx with JSON:

- `register {domain, years, contact, email, nameservers}`
- `renew {domain, years}`
- `transfer {domain, years, auth_code, contact, email}`
- `get_nameservers {domain}`, answered with `{"nameservers": [...]}`
- `set_nameservers {domain, nameservers}`

## Consequences

- Any registrar (ResellerClub, OpenSRS, Enom, a ccTLD registry) can be added with a bridge, without a new XCP.
- Tested against a fake Namecheap, a fake RDAP and a fake bridge only. A live registrar was not used.
- shortcut: the end of a transfer is marked by hand; the registrar's transfer status is not polled.
- Domains bought from the public store before ADR-0206 are only manageable by the customer once their email address is confirmed.
