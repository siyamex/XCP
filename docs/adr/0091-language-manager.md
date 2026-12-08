# ADR-0091: A language manager

- Status: accepted
- Date: 2026-12-08
- Feature: ADM-UI-02 (language manager: enable languages, edit translations, export/import)

## Context

Every string of the pages is a key in `web/src/locales/en.json` (the rule that
no text is written into a component), but English was the only language, and
adding one meant a new build. A host in another country, or one that sells to
customers who speak something else, wants the pages in their language without
waiting for a release.

## Decision

- **Translations live in the database** (`languages`: a code, a name, an on/off
  switch, a JSON object of strings by dotted key). English stays built into the
  web app and cannot be replaced, so a missing key, a removed language or an
  empty database always shows English text.
- **The admin manages them** (Settings, Languages card; admin only, so staff
  logins do not reach it): add a language by code (two or three letters and an
  optional region, `de`, `pt-BR`) and name, translate in the page (each English
  string next to a box, with a filter, a "not translated yet" switch and a
  progress count), switch it on, remove it. A language is **off until switched
  on**.
- **Export and import are the same JSON**: `{code, name, enabled, strings}`. The
  Export button downloads a language; Import puts a file back (under its own
  code, replacing that language); "English template" downloads every English
  string to start a new language outside the page. Anything a translator leaves
  empty is dropped, and shows in English.
- **Public to the pages, not to the world's choice of keys**: the list of
  switched-on languages (`GET /languages`) and a language's strings
  (`GET /languages/{code}/strings`, 404 while it is off) need no sign-in, so the
  sign-in page can be translated. A picker appears on the sign-in page and in
  the top bar once any language is on; the choice is kept in the browser
  (`localStorage`) and applied at start. A language that has been removed or
  switched off falls back to English.
- **Bounds**: at most 40 languages, 20000 strings, keys of letters, digits,
  dots, dashes and underscores up to 200 bytes, texts up to 4000 bytes without
  control characters (line breaks and tabs are fine), 2 MiB in all. The
  strings are text only: the pages show them through React, which escapes them,
  so a translation cannot add markup. Interpolation placeholders (`{{name}}`)
  are the translator's to keep; a missing one shows nothing in that place.
- Audit: `language.put` (name, on/off, the number of strings) and
  `language.delete`; never the texts.

## Consequences

- A key renamed in a later XCP release leaves the old translation unused and the
  English shown for the new key until it is translated; the progress count says
  how many of the current keys are done.
- Not done: right-to-left layout, per-account language (the choice is the
  browser's, not the login's), translations of emails and of the API's own error
  messages (they stay in English), and a share of translations between servers.
