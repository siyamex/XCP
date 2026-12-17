-- Mailing list archives (ADR-0158): never (the default; Mailman's own default would archive every list in public), private (the owner
-- reads it in the panel) or public (anyone reads it at /archives/<address>). The panel's record is the truth; Mailman's archive_policy follows it.
ALTER TABLE mailing_lists ADD COLUMN archive TEXT NOT NULL DEFAULT 'never' CHECK (archive IN ('never', 'private', 'public'));
