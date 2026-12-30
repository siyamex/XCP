# ADR-0257: PostgreSQL databases open in Adminer

Status: accepted (2026-12-30)

## Decision

- Customers with PostgreSQL databases get a web tool for them, as phpMyAdmin is for MariaDB (ADR-0006). It is Adminer 6.3.4: one PHP file, pinned by its SHA-256. phpPgAdmin has no maintained release, and pgAdmin needs its own Python service and user list.
- Sign-in works as for phpMyAdmin. The agent makes a temporary role for four hours and a ticket that works once, for two minutes. The role is a member of the owner role of each of the account's databases and works as it, so tables made in Adminer belong to the database and the customer's applications can use them.
- PostgreSQL itself refuses the role after four hours (`VALID UNTIL`). The job that drops phpMyAdmin's expired users drops these roles too. Suspending an account drops them at once.
- Adminer by itself signs in to any database server. Apache serves only a small page that loads it, fixed to this server's PostgreSQL and the ticket's role. The Adminer file is outside the served folder.
- It runs in phpMyAdmin's PHP pool, as the same system user. The `phpmyadmin` feature of a package allows both tools.
- PHP's PostgreSQL extension is now installed with the server. Before, sites could not use the PostgreSQL databases the panel made unless the admin installed it.
