# ADR-0143: The words on the public store page

- Status: accepted
- Date: 2026-12-16
- Feature: ADM-DEV-05, after ADR-0142

The admin can set a heading, a short introduction and the address of their terms (`page` in `PUT /billing/settings`; left out keeps what is saved). The public
`GET /store/plans` returns them with the plans; the store page shows the heading and introduction in place of its default text, and when a terms address is set
the order form says "By ordering you accept the terms" with the link. Plain text only (no markup, so nothing to escape or sanitize); title up to 80, introduction
up to 600, terms an http(s) address up to 300. The header logo and name still come from the panel's branding page (ADR-0033).

Not done: no per-language text (one set of words), and the terms are only a link: ordering does not record that they were accepted. Unit-tested; seen in a browser
on the laptop panel.
