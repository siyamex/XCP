-- The address help links of the panel's pages point at: <help_url>/<page> (USR-SUP-01, ADR-0113). Empty: no help links.
ALTER TABLE branding ADD COLUMN help_url TEXT NOT NULL DEFAULT '';
