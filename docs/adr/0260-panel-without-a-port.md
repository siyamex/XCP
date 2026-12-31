# ADR-0260: The panel without a port

Status: accepted (2026-12-31)

## Context

The panel's address was `https://panel.example.com:2443`. People do not expect
a port, some networks block it, and port 443 of the same name showed only the
home page, phpMyAdmin and webmail. First loads were slow as well: the web UI
was one file of 1.6 MB, sent uncompressed. A short loss of the connection
showed "Cannot reach the server" at once.

## Decision

- Apache's port 443 of the server's name passes everything to the panel, web
  sockets included. The panel listens for it on `127.0.0.1:881`.
- Every local user can reach that address, so Apache adds a secret header
  (`/etc/xcp/secrets/front.key`, not readable by customers). Without it the
  panel answers 403. The visitor's address is the last one in
  `X-Forwarded-For`, which Apache wrote itself.
- phpMyAdmin, Adminer, webmail and `/~user` pages move to port **2096**. On the
  panel's own origin, a script hole in any of them would act as the signed-in
  person. Old addresses on 443 redirect. A saved firewall that has 443 gets 2096.
- Port 2443 stays: for the IP address, for a stopped Apache, for the API and for
  resellers' own panel names. A page opened there by the server's name is
  redirected to the address without a port when 443 answers.
- The web UI has one file per page, compressed: the first load is 0.25 MB.
- The web UI repeats a read (never a change) twice when the connection is lost
  or the web server answers 502 to 504, and only a real connection failure is
  called one.

## Consequences

- The panel's normal address needs Apache. When it is stopped, use port 2443.
- Webmail and phpMyAdmin show port 2096. A name of their own would hide it, at
  the price of one more DNS record and certificate for every server.
- Resellers' own panel names still show :2443.
