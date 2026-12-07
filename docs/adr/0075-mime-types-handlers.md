# ADR-0075: Content types and handlers per domain

- Status: accepted
- Date: 2026-12-07
- Feature: USR-WEB-07 (MIME types and handlers, Apache only)

## Context

Customers need small changes to what the server does with a file type: a
content type for `.wasm` or `.webmanifest`, old sites that put PHP in `.html`
files, PDFs that must download instead of opening. They would otherwise need
an `.htaccess` file, which XCP's Apache does not read (AllowOverride is off for
speed and so that a customer cannot change the server's rules).

## Decision

Two lists in the domain's web settings, next to the cache rules, saved in the
same JSON and applied in the same way (ADR-0020):

- **Content types**: file types and a type like `application/wasm`, rendered
  as `AddType`. The type must look like `a/b` of letters, digits, dots, plus
  and dash, so no text can leave the line.
- **Handlers**: file types and one of three handlers. `php` runs the files as
  PHP in the account's own pool. `static` sends them as they are even where the
  server would run them (to show an `.inc` file's source, for example), and is
  refused for `php` and `phtml` so a rule cannot publish code. `download`
  forces `application/octet-stream` and `Content-Disposition: attachment`.
  There is no CGI or SSI handler: they run programs as the web user.
- A file type is in one rule of its kind; at most 20 rules of each kind and 30
  file types in a rule; file types are lower case letters and digits.
- **PHP-FPM only runs `.php` and `.phtml`** (`security.limit_extensions`, a
  protection against running uploaded images). The extra file types of the
  `php` rules of all the account's domains are added to the account's pools, so
  they are accepted, and are removed again when the rule is. Nothing else about
  the pool changes. A PHP rule on a file type that users can upload (jpg, png)
  is the customer's decision, as it is when they make the same rule elsewhere,
  and still runs as the account, inside its open_basedir.
- The rules come after the server's PHP rule, so they win where they overlap.
- Same area as the other web settings: websites, and the `domains` feature.

## Consequences

- Old sites that need `.html` as PHP work without an `.htaccess`.
- Nginx is not used by XCP; if it ever is, the rules map to `types`, `location`
  and `fastcgi_pass` the same way.
- Not done: per-folder rules (these are for the whole domain), `Options`,
  custom `AddEncoding`/`AddLanguage`, and CGI.
