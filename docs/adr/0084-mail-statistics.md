# ADR-0084: Mail statistics

- Status: accepted
- Date: 2026-12-07
- Feature: ADM-MAIL-08 (mail statistics: sent, received and rejected per domain and per account; top senders)

## Context

"Track delivery" (ADR-0027 era) lists what the mail server did with single
messages. An admin who wants to know which account sends the most mail, or
whether a domain is being flooded with refused mail, had to read the list.

## Decision

- **Counted from the deliveries the server already keeps** (two weeks, one
  row per recipient, written by xcp-logd from Postfix's log). No new log
  reading, no new table: the report is a handful of `GROUP BY` queries, so it
  needs no job and costs nothing when nobody looks. A period is 1 to 14 days
  (the retention), 7 by default.
- **Five counts per domain**, from the point of view of the domain:
  - *sent*: the sender is at the domain and the delivery succeeded (to a mailbox
    here or to another server);
  - *received*: the recipient is at the domain and it was delivered into a
    mailbox (Dovecot's LMTP);
  - *rejected*: refused when it came in, to or from the domain (spam refused,
    unknown users, a sender over its limit);
  - *bounced*: sent by the domain and returned or expired;
  - *deferred*: sent by the domain and still waiting to be tried again.
  A message from one local domain to another counts as sent for the first and
  received for the second, so the totals add the two, as they should.
- **Per domain, per account, and the 20 busiest senders**: rows are the domains
  an account has on this panel (wildcards are not domains of their own); an
  account's row adds its domains up; the busiest senders are addresses at those
  domains, by deliveries sent. Mail of domains that are not an account's here
  (relayed or forwarded mail, a stranger's refused mail) is not counted, so a
  sender cannot make a row by writing to the server.
- **Admins only.** Customers have their own track delivery.

## Consequences

- Forwarded mail counts for the address it was written to as received, and for
  the address it went to as sent only if it leaves through an address of the
  panel; a forward to another server is a delivery of the forwarding domain's
  sender, which is the original sender's domain, not the forwarder's.
- Mail older than two weeks is gone from the counts; a longer history would
  need daily roll-ups, not done.
