-- B11 (ADR-0204): why the billing run could not suspend an account that is past its grace days, kept until a suspension works,
-- so one failing account no longer stops the run and the admin hears of it through the alerts.
ALTER TABLE subscriptions ADD COLUMN suspend_error TEXT NOT NULL DEFAULT '';
