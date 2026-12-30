# ADR-0251: Pushing a copy of an app back to the original

Status: accepted (2026-12-30)

## Context

ADR-0180 copies an app to another folder. People use that to try changes, and then had to make them again on the live site. WP Toolkit and Softaculous can push a staging site back.

## Decision

- A copy remembers the install it was made from. "Push to live" copies its files over the original's.
- What only the original has stays, such as uploads made since. The files the recipe names in `push_skip` stay too: for WordPress `wp-config.php` (the original's database) and `.htaccess` (its folder).
- The database is replaced only when asked, with a warning that newer posts, comments and orders are lost. The addresses are read from both sites before anything changes, and the original gets its own back afterwards.
- A backup of the account first is on by default in the panel; nothing is pushed if it fails.
- Only recipes with `address` and `readdress` steps can be pushed: WordPress today.
- The same steps repair a flaw of ADR-0180: a site that moved to https after it was installed was copied with its old address inside, so the copy led back to the original.

## Consequences

- A file deleted in the copy is not deleted on the original.
- While the database is replaced, for some seconds, visitors may see errors or be led to the copy.
- Copies made before this version cannot be pushed: they do not know their original.
