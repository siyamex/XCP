# ADR-0167: AlmaLinux and Rocky Linux 9, stage 1 (web server, PHP, MariaDB)

- Status: accepted
- Date: 2026-12-20
- Feature: P2, "Debian and AlmaLinux drivers" (AlmaLinux part; Debian: ADR-0157)

## Context

The RHEL family differs from Debian in nearly every path XCP touches: httpd instead of apache2 (`/etc/httpd`, no `a2enmod`/`a2ensite`), PHP from
Remi's repository with its own layout (`/etc/opt/remi/php83/php-fpm.d`, `/opt/remi/php83/root/usr/sbin/php-fpm`, `php83-php-fpm.service`), the web
server's user `apache`, MariaDB's socket in `/var/lib/mysql` and its configuration in `/etc/my.cnf.d`, firewalld on by default, SELinux enforcing,
and mail, DNS and FTP packages with other configuration layouts. Teaching the agent a second layout everywhere is a large change; most of it is paths.

## Decision

- **The installer gives these systems the layout the agent already uses**, so the agent is unchanged:
  - httpd loads XCP's site file `/etc/apache2/sites-available/xcp.conf` (and with it `/etc/apache2/xcp/...`) from `/etc/httpd/conf.d/zz-xcp.conf`,
    which also defines Debian's `${APACHE_RUN_DIR}`; its default modules cover what XCP enables with `a2enmod` on Debian;
  - httpd runs as `www-data` (made by the installer), the user the agent gives web files and sockets to;
  - Remi's PHP 8.3 also reads pools from `/etc/php/8.3/fpm/pool.d` (an `include=` line in its `php-fpm.conf`) and ini files from
    `/etc/php/8.3/fpm/conf.d` (`PHP_INI_SCAN_DIR` in a systemd drop-in); `/usr/sbin/php-fpm8.3` and `/usr/bin/php` are links to Remi's programs;
  - systemd aliases: `apache2.service` is httpd, `php8.3-fpm.service` is Remi's unit;
  - MariaDB listens on `/run/mysqld/mysqld.sock` (tmpfiles makes the folder) and reads `/etc/mysql/mariadb.conf.d`, from `/etc/my.cnf.d/zz-xcp.cnf`;
  - packages come from AlmaLinux's repositories, EPEL and Remi's (`dnf`; the base tools leniently, so one the repositories lack is left out);
  - firewalld is turned off: XCP has its own firewall, and firewalld would keep the panel's and the websites' ports shut.
- **What stage 1 installs**: the panel, the agent, httpd, PHP-FPM 8.3, MariaDB and phpMyAdmin, Composer and WP-CLI, and the base tools (dbus,
  nftables, bubblewrap, git, goaccess, rclone where EPEL has them). `xcp-install` accepts AlmaLinux 9 and Rocky Linux 9 and refuses to go on unless
  `--no-mail --no-dns --no-ftp` are given (a node: `--no-mail --no-ftp`), and while SELinux is enforcing (it needs a policy for XCP's layout first; the
  message says how to make it permissive).

## Not done

Mail (Postfix, Dovecot and Rspamd from their own repository, Roundcube), DNS (PowerDNS from EPEL, `/etc/pdns`), FTP (Pure-FTPd from EPEL, one
configuration file instead of Debian's folder), Nginx in front, Redis, PostgreSQL, ClamAV, Node.js and Python apps, the WAF (mod_security), PHP extension
switching (Remi's `php.d` instead of `mods-available`), more PHP versions than 8.3, an SELinux policy, and AlmaLinux 8.

## Verification

Unit tests: the OS check accepts AlmaLinux and Rocky Linux 9 and not 8, and the roles a full install would ask for are named. `test/e2e/install/alma.sh`
(an AlmaLinux 9 container) checks that a full install is refused with the flags to add, installs web, PHP and MariaDB, checks the services run, and runs the
websites and databases suites and a second install: written, not yet run.
