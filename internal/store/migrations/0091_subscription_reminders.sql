-- Storefront (ADR-0129): the paid_until value a reminder email was sent for, so one period gets one reminder.
ALTER TABLE subscriptions ADD COLUMN reminded TEXT NOT NULL DEFAULT '';
