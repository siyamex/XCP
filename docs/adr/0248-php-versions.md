# ADR-0248: Installing and removing PHP versions from the panel

Status: accepted (2026-12-30)

## Context

XCP offered only the PHP version the distribution has. cPanel and DirectAdmin let the admin add others from the panel.

## Decision

- On Ubuntu and Debian the agent adds the repository packages.sury.org the first time a version is installed. Its signing key must have the fingerprint built into XCP; a source that does not work is taken away again.
- Only versions apt really offers are listed. Installing takes the same extensions as the server's first PHP.
- The server's default does not move by itself: it is pinned before the first extra version is installed, and `php` on the command line stays what it was.
- A version cannot be removed while a site uses it, when it is the default, or when phpMyAdmin or webmail runs on it. What apt would remove with it is checked first; anything that is not that PHP version stops the removal.

## Consequences

- PHP then comes from a third party's repository. The card says so before the first install.
- AlmaLinux and Rocky are not covered: there the card shows only what is installed.
