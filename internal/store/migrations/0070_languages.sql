-- Languages the admin adds to the panel's pages (ADM-UI-02, ADR-0091): a name,
-- an on/off switch and a JSON object of translated strings by key. English is
-- built into the web app and is not stored.
CREATE TABLE languages (
    code       TEXT PRIMARY KEY,
    name       TEXT NOT NULL,
    enabled    INTEGER NOT NULL DEFAULT 0,
    strings    TEXT NOT NULL DEFAULT '{}',
    updated_at TEXT NOT NULL
);
