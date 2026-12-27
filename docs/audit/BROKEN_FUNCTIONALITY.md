# Broken functionality

Things that exist and behave wrongly. Each has the code location and how it goes wrong. Missing features are in MISSING_FEATURES.md.

## B1. Terminating an account deletes its support history (P1)

- **Where:** `internal/store/migrations/0080_tickets.sql`: `tickets.account_id REFERENCES accounts(id) ON DELETE CASCADE`, and
  `ticket_messages` cascade from `tickets`.
- **What happens:** an admin terminates an account, or the store removes a lapsed one (`terminateLapsed`). Every ticket the customer
  opened, with every reply and internal note, is deleted. Invoices survive because `orders.account_id` has no foreign key.
- **Why it matters:** disputes and chargebacks are often argued with the support history; it is gone at the moment it is needed.
- **Fix:** a new migration that rebuilds `tickets` with `ON DELETE SET NULL` and keeps `opener_name`, which is already stored. Do not
  edit migration 0080.

## B2. Dashboard revenue counts money that never came in (P0)

- **Where:** `internal/billing/renewals.go:888` (`revenue`), used by `Summary` for "Revenue" and "Revenue this month".
- **What happens:** it sums `amount_minor` of paid invoices. `amount_minor` includes the part paid from the account's credit. Credit an
  admin adds as goodwill (`AddCredit`) and then spends on an invoice is shown as income.
- **The monthly report does it right:** `internal/billing/reports.go` shows credit in its own column ("paid from credit, not new money").
- **Fix:** subtract `credit_minor` in `revenue`, or show both figures. Test: credit added by an admin and spent on an invoice leaves
  revenue unchanged.

## B3. A refund changes past months in the reports (P1)

- **Where:** `internal/billing/reports.go:96-126`. By-package and tax figures use `refunded_at IS NULL`. The monthly table puts refunded
  amounts in the month of the sale.
- **What happens:** a sale paid in March and refunded in May disappears from March. A March report exported in April no longer matches
  one exported in June, and tax already declared for March appears to change.
- **Fix:** report refunds as negative entries in the month of `refunded_at`. Leave the original month alone.

## B4. Two renewal invoices can be raised for the same period (P1)

- **Where:** `internal/billing/renewals.go:118` checks for an open renewal invoice on the read connection; `:164` inserts the new one in a
  separate transaction. No unique index stops a second one.
- **What happens:** the daily job and a customer's "Renew now" run at the same moment, both find none and both insert. The customer
  sees two invoices. Paying both extends the hosting twice, so no money is lost, but it looks like a double charge.
- **Fix:** make the check and the insert one transaction, and add a partial unique index on `orders(account_id)` for `kind = 'renewal'`
  and `status = 'awaiting_payment'`.

## B5. The EU reverse charge is given to any tax ID (P0, compliance)

- **Where:** `internal/billing/money.go:309`.
- **What happens:** a buyer in another EU country who types anything in the tax ID field is billed without VAT. Nothing checks the number
  (no VIES lookup, no format check).
- **Why it matters:** the seller owes the VAT that was not charged.
- **Fix:** check the number with VIES when the profile is saved. Store the result and its date. Apply the reverse charge only to a
  number found valid, and print the checked number on the invoice.

## B6. "Mark as paid" always records a bank transfer (P2)

- **Where:** `internal/billing/service.go:798`: `MarkPaid` passes `"bank"` as the method.
- **What happens:** cash, cheque, or a Stripe payment whose event never arrived are all recorded as bank transfers. There is no field for
  the payment's reference or the amount actually received.
- **Fix:** take the method, a reference and the amount in the request, and store them in a payment record (see the transactions task in
  the roadmap).

## B7. An approved PayPal payment is lost if the buyer does not come back (P1)

- **Where:** `internal/billing/paypal.go:192`. Capture happens only when the buyer's browser returns to the store; there is no PayPal
  webhook.
- **What happens:** the buyer approves at PayPal and closes the tab. The order is never captured, so the money is not taken, but the
  buyer believes they paid. The invoice stays unpaid and goes on to reminders and suspension.
- **Fix:** subscribe to PayPal's CHECKOUT.ORDER.APPROVED webhook, verify it with PayPal's verify-webhook-signature call, and capture from
  there with the same `capture-<order>` idempotency key.

## B8. A billing email that fails is dropped (P1)

- **Where:** `internal/billing/service.go:111-118`.
- **What happens:** if SMTP is down when an invoice, reminder or suspension notice is sent, the error goes to the server log and the email
  is never sent again. The customer then gets suspended without the warning.
- **Fix:** send billing mail through the job queue (it already retries) and keep a log of what was sent.

## B9. Login lockout resets when xcp-api restarts (P2)

- **Where:** `internal/auth/limiter.go` keeps its counters in memory.
- **What happens:** an attacker who can make the API restart, or who waits for an update, gets a fresh set of tries.
- **Fix:** keep the failure counters in the database, or accept this and say so in the security documentation.

## B10. On AlmaLinux the panel manages SSH under Debian's name (P2, platform)

- **Where:** `internal/agent/sshd.go:21` and `internal/agent/services.go:46` use `ssh.service`. RHEL's unit is `sshd.service`.
- **What happens:** restarting or reconfiguring SSH from the panel on AlmaLinux or Rocky most likely fails. No test covers it yet.
- **Fix:** link `ssh.service` to `sshd.service` in the RHEL installer, as is already done for `apache2.service`.

## B11. One account that cannot be suspended stops the whole day's billing run (P1)

- **Where:** `internal/billing/renewals.go:466-492`. A suspension error that is not a conflict or a validation error returns from
  `renewalsFor`.
- **What happens:** the reminders, invoice nudges and terminations that come after it are skipped for that store. The job is retried
  (3 attempts, `internal/jobs/queue.go:144`), but an account that keeps failing makes every attempt stop at the same place. For example,
  an account on a node that is offline blocks every other customer's suspensions and reminders until the node is back.
- **Fix:** log the error for that account and go on with the others, as the loop over stores already does (`renewalsJob`); report the
  failures in the job result and raise an alert.

## Fixed during this session

These were broken on AlmaLinux 9 and are fixed in commits 172b644 (pushed) and e438275 (local):

- unknown names got a customer's site or mod_ssl's localhost certificate;
- Dovecot could not start xcp-mailauth, so no mail could be read or delivered to a mailbox;
- Radicale's sign-in plugin failed on Radicale 3.9;
- "Track delivery" read the wrong Postfix unit.

The full AlmaLinux 9 run with all of them passed on 2026-12-27: websites, DNS, databases, mail, FTP and calendars, 0 failures each.
