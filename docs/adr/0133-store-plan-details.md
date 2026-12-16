# ADR-0133: What a package gives, on the store page

- Status: accepted
- Date: 2026-12-16
- Feature: ADM-DEV-05, after ADR-0132

The public plan list (`GET /store/plans`) now carries `limits` for each package: disk, monthly traffic, extra domains, mailboxes, databases and FTP
accounts, read from the package itself, so the page cannot disagree with what the account gets. A limit that is not set shows as "Unlimited". A
package whose limits cannot be read shows everything as unlimited rather than failing the page. Other limits (CPU, memory, PHP versions, shell) are
not shown. Unit-tested; the page was not opened in a browser.
