# ADR-0254: Mollie and Razorpay are built in

Status: accepted (2026-12-30)

## Decision

- A payment gateway (ADR-0210) can now be Mollie or Razorpay: the admin pastes the API key, and no bridge script is needed. Other gateways keep using the bridge.
- XCP never believes what a browser or a callback says about a payment. A callback is only a hint: XCP asks the provider, with its own key, whether the payment is paid, for which amount and in which currency.
- When a callback is lost, the job that already checks PayPal every 10 minutes asks about open payments of the last 15 days. The buyer's return to the panel asks at once.
- Refunds go through the provider with an idempotency key, so a repeated request pays back once.
- A second payment for a paid invoice is written to the gateway log, for the admin to refund.

## Limits

- Tested against a stand-in written from the providers' documentation, not with real Mollie or Razorpay accounts.
- Paystack and Flutterwave are not built in: their documentation could not be read, and payment code is not written from memory.
