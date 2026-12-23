# ADR-0187: Cron jobs for installed apps

- Status: accepted
- Date: 2026-12-23
- Feature: TODO-whmcs-parity B2

## Context

Several apps need a scheduled job to work well:
- Nextcloud runs its background jobs on page views unless a cron job calls `cron.php`.
- OpenCart's scheduled tasks need `cron.php` run.
- Moodle and Matomo need one before they can be offered.

Customers had to find out about each one and add it by hand on the cron page.

## Decision

- A recipe may name one cron job: `cron: {schedule, argv}`.
  - `argv` starts with `php` and has at most 7 plain arguments (letters, digits and `_./:=-`), so the shell reads nothing in it.
  - The schedule is checked like a customer's.
  - The job's command is `cd '<install folder>' && <argv>`; cron jobs start in the home folder.
- After a successful install the installer adds the job through the cron service (`ForApp`). It is the account's like any other:
  - it needs the package's cron feature and counts against its cron jobs;
  - it shows on the cron page, where the customer can change or delete it;
  - the audit log records it with `by: app installer` and the login that started the install.
- When the package has the feature off or no jobs left, the app installs all the same. The job's result says why there is no cron job.
- The install remembers the job (`app_installs.cron_id`, migration 0109). Removing the app deletes the job (`RemoveForApp`); one the
  customer deleted already is no error.
- An app with a cron job may not be cloneable yet: a copy would need its own job.
- **Nextcloud**: every 5 minutes, `php -f cron.php`; an install step sets `occ background:cron`.
- **OpenCart**: hourly, `php cron.php`.

## Consequences

- Nextcloud and OpenCart installs made before this have no cron job; their customers can add one on the cron page.
- On the test server, a new Nextcloud install got its job; the job ran (exit 0) and Nextcloud recorded the run. Removing Nextcloud
  deleted the job.
