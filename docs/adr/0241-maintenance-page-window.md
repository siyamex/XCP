# ADR-0241: A maintenance page of the customer's own, and scheduled windows

- Status: accepted
- Date: 2026-12-29
- Feature: USR-WEB-12 (the parts ADR-0071 left out)

## Context

ADR-0071 shows a standard page with the customer's title and message, from the moment it is turned on until it
is turned off. Customers also want a page in their own design, and to announce work for a night when nobody is
there to press the button.

## Decision

- **Own page.** `html` (up to 6000 bytes) replaces the title and message. It stays an inline `ErrorDocument`, so
  there is no file to serve, exclude from the rule or clean up.
  - A directive is one line, so each line break and its indent becomes a space. `//` comments in scripts would
    swallow the rest of the page; the form says so.
  - Backslashes and quotes are escaped for the directive. The result may be at most 7800 bytes, because Apache
    reads configuration lines of up to 8 KB.
  - The markup is not filtered. It is shown only on the customer's own domain, where they can already publish
    any page.
- **Window.** `from` and `until` (RFC 3339, both optional) become `RewriteCond %{TIME}` conditions on the rule
  that answers 503. Apache decides at each request, so the site closes and opens on time even if the panel is
  down, and there is no job to miss.
  - `%{TIME}` is in the server's time zone. The agent converts the times when it writes the vhost, so an
    account on a node gets that node's zone.
- The page keeps saying "on" after the end time. The form then says that the maintenance ended.

## Consequences

- Images and styles must be inside the page or come from another address: everything on the domain gets 503.
- If the admin changes the server's time zone, a window already written stays in the old zone until the agent
  is restarted and the account's sites are applied again.
- In the hour that repeats when summer time ends, a window can start or end an hour off.
- The `~user` preview address is off for as long as the switch is on, also outside the window.
