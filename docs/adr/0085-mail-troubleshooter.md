# ADR-0085: Mail troubleshooter

- Status: accepted
- Date: 2026-12-07
- Feature: ADM-MAIL-09 (trace how an address is routed)

## Context

"My mail does not arrive" has many causes: the domain's MX points elsewhere,
the address is a forwarder that loops, the mailbox is set not to receive mail,
a default address takes everything, the account is suspended. The admin had to
look at each in turn.

## Decision

- **One call that decides like the mail server does**, read from the panel's own
  settings: `GET /server/mail/trace?address=`. It reports, as a list of steps:
  1. the domain's MX records in public DNS, compared with this server's
     addresses (the same check as the deliverability report);
  2. whether the domain is one of the server's, whose account it belongs to, and
     for an alias domain the domain it shows (mail to an alias is mail to the
     same name at the domain it shows);
  3. where the domain's DNS sends its mail: here, or to another server (then the
     trace stops, "external");
  4. the account's state;
  5. in the order the server tries them: a mailbox (one set not to receive mail
     is a refusal), a forwarder (refusing with its message, handing to a script,
     or forwarding), the default address, a forward of unknown names to another
     domain, and otherwise a refusal as an unknown user.
  Each destination of a forwarder is followed in turn, up to five levels, and an
  address met twice is reported as a loop.
- **Outcome of the address itself**: delivered (into a mailbox or a script),
  forwarded (at least one destination takes it), external, or rejected. Steps are
  `ok`, `warning`, `error` or `info`, with a sentence each, so the page can show
  why and the API can be scripted.
- **What happened lately**: the last ten deliveries to or from the address from
  track delivery, since the rules say what should happen and the log says what did.
- **Admins only**: it reads the settings of every account.

## Consequences

- It follows the panel's rules, not a live SMTP conversation: a problem at
  the other end (a server that refuses, a full disk) shows in the recent
  deliveries, not in the steps.
- Plus-addressing and Postfix's other address rewriting are not modelled.
