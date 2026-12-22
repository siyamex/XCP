-- Reports (ADR-0173 addendum): when a customer stopped their service renewing. Kept apart from subscriptions, whose row goes with the
-- account; taking the cancellation back removes it.
CREATE TABLE subscription_cancellations (
    account_id TEXT PRIMARY KEY,
    at         TEXT NOT NULL
) STRICT;
