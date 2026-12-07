-- Links an admin or a reseller adds to the menu of their pages (ADM-UI-04,
-- RSL-UI-01, ADR-0083): a JSON list of {label, url}.
ALTER TABLE branding ADD COLUMN links TEXT NOT NULL DEFAULT '[]';
