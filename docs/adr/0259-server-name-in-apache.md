# ADR-0259: The server's new name reaches Apache

Status: accepted (2026-12-31)

## Context

The installer writes the server's name into `sites-available/xcp.conf`.
Changing the name in the panel changed the system, mail and the certificate,
but not that file. On the new name, port 443 answered 403 instead of the home
page, and phpMyAdmin, Adminer and webmail refused too.

## Decision

`HostnameSet` also replaces the old name in that file, checks Apache's
configuration and reloads it; the old file comes back if Apache refuses it. A
test in `internal/install` compares the result with what the installer writes
for the new name, so the two cannot drift apart.

## Consequences

The old name stops leading to the panel on port 443, as it does on a new
install with the new name.
