# ADR-0139: A customer cancels at the end of the period

- Status: accepted
- Date: 2026-12-16
- Feature: ADM-DEV-05, after ADR-0138

`POST /me/billing/cancel` (a signed-in customer, role user) marks their subscription `cancelled`; `POST /me/billing/resume` takes it back. A cancelled
subscription is not reminded, and the daily job suspends its account **when the paid time ends, with no grace days** (the grace days of ADR-0128 are for
a missed payment, not for a decision), with the mail "Your hosting has ended". Paying a renewal clears the flag, and the public renewal form still works
on a suspended account. The admin list shows the flag. The account is suspended, never deleted: removing data stays the admin's decision.

Not done: no reason asked, no refund for the unused part (that is the admin's refund, ADR-0134), no deletion of the account after some time.
Unit-tested (forbidden roles, an account that does not renew, no reminder, no grace, the mail, take-back, a renewal clears it); the page was not looked at after this change.
