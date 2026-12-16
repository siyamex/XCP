# ADR-0129: Storefront emails

- Status: accepted
- Date: 2026-12-16
- Feature: ADM-DEV-05, after ADR-0128

## Context

ADR-0128 suspends an account that is not renewed, but told nobody. A customer found out from a dead site.

## Decision

Four emails to the address of the order, sent through the server's own Postfix like the panel's other mail (`messages.SMTP`, from
`noreply@<hostname>`):

1. **Hosting ready** when the account is made: the username (not the password, which the customer chose) and, for a renewing package, the store page.
2. **Renews soon**: once per period, in the daily job, when the paid time ends within seven days (`subscriptions.reminded` holds the `paid_until`
   a reminder went out for, so a period gets one reminder, not one a day).
3. **Suspended** when the daily job suspends the account.
4. **Renewal received** with the new date.

Sending is best effort: a mail error is logged and never undoes a payment, a suspension or an account.

## Not done

- No unsubscribe or language choice; the text is English and plain.
- A mail that Postfix cannot deliver is not retried by the store; a bounce goes nowhere.
- The customer's own address is the only contact. The mails are unit-tested (one per event, a reminder once per period, a failing mailer harmless);
  none was delivered to a real mailbox.
