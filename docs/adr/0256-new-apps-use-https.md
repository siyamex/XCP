# ADR-0256: New apps use https, and WordPress has readable links

Status: accepted (2026-12-30)

## Decision

- When an app is installed as the whole site of a domain with a certificate from AutoSSL, the domain's visitors are sent from http to https. The customer can turn this off on the SSL page.
- Not when a domain gets its first certificate: an older site on it may still work only over http. Not for an app in a folder, because the rest of the site is not the app's. Not with an uploaded certificate, which browsers may not trust.
- WordPress is installed with readable links (`/hello-world/`). WordPress writes the needed rules only when it runs inside Apache, so the recipe writes them. Without them `/wp-json/` answered 404, which the block editor and many plugins use.
- A copy of a WordPress site gets rules for its own folder. With the original's rules its links would open the original.
