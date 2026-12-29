# ADR-0228: Customers order in their own currency, with exchange rates

- Status: accepted
- Date: 2026-12-29
- Feature: M4 multiple currencies (P1), M11 currency rate synchronisation (P2)

## Context

Each package had one price in one currency. A customer abroad could not see or pay a price in their own
money, and the panel kept no exchange rates.

## Decision

- The admins' store settings gain **currencies**: a base currency, up to 20 others, each with a rate. The rate
  is stored as `rate_micro`, millionths of the currency per unit of the base, so no floats touch money.
- The public store lists them, and the order form gets a currency chooser. A quote or order with `currency`
  converts the package price, every cycle and the setup fee from the package's currency (the base or a listed
  one) at the saved rates, rounding half up to the cent. The same rounding runs in the browser for display.
- The order stores the converted amount and currency. Renewals already reuse the order's `recurring_minor`
  and `currency`, so the customer keeps paying in that currency at that price. Later rate changes do not
  touch existing subscriptions.
- Add-ons are priced in the base currency only. `orderAddons` already refuses an add-on whose currency differs
  from the order's, and the form hides add-ons when another currency is chosen.
- Coupons in percent work in any currency. A fixed-amount coupon applies only in its own currency, as before.
- **Rate sync:** with `sync` on, the nightly billing run fetches the European Central Bank's daily reference
  rates. These are free, need no key and are quoted per euro. Each listed rate is set to ECB[code] / ECB[base].
  A currency the ECB lacks keeps its rate, and a failed fetch keeps yesterday's rates.
- Resellers' stores keep one currency. These settings are dropped when a reseller saves.

## Consequences

- Prices are converted, not set per currency. A host who wants round prices in another currency still
  lists the package again in that currency.
- `shortcut: rates follow the ECB only (about 30 currencies); add another source if a host needs one it lacks.`
