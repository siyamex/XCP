-- The invoice an email is about (ADR-0219): its PDF is attached when the email is sent.
ALTER TABLE billing_emails ADD COLUMN order_id TEXT NOT NULL DEFAULT '';
