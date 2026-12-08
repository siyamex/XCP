# ADR-0093: Own backup destinations and schedules

- Status: accepted
- Date: 2026-12-08
- Features: RSL-BAK-01 (a reseller schedules backups of its customers to its own
  remote destination), RSL-BAK-02 (a reseller restores customers from those
  backups), USR-BAK-04 (a customer's own scheduled backups to an own remote
  destination, if allowed)

## Context

Destinations (SFTP, S3, FTP, Google Drive, Dropbox, a folder) and the one backup
schedule were the admin's. A reseller who sells backups, or a customer who wants
a copy at a provider of their choice, had to ask the admin. Resellers could not
reach their customers' backups at all.

## Decision

- **An owner**: the admin ("", the server's), a reseller (its login ID) or a
  customer (`a:<account id>`). Destinations and a schedule belong to one owner
  (`backup_destinations.owner_id`, `backup_owner_schedules`); nobody sees or uses
  another's, the admin included: the admin's list shows the server's only, and
  an owner's credentials are never shown to the admin. Names are unique per
  owner (stored behind `<owner>/`, which the admin's names cannot contain).
- **Who may**: a reseller always; a customer only when the package has the new
  `backup_remote` feature (off by default, and the Default package leaves it
  out) together with `backups`. Sub-users may not (closed, like the team).
- **What an own destination may be**: sftp, s3, ftp, gdrive or dropbox. Never a
  folder on this server. The agent connects as root, so the host or endpoint
  must be a name that resolves, or an address that is, **public**: loopback,
  private, link-local, carrier-grade NAT, multicast and unspecified addresses
  are refused, and so is a name with any such address among its answers. At most
  five per owner. Each is tested before it is saved, as the admin's are. The
  check is made when it is saved or changed, not at every upload (a name can be
  pointed elsewhere later; the cost of that is a connection from the server, and
  the protocols the agent speaks do not return a response body to the owner).
- **An own schedule** has the admin's fields (daily, weekly or monthly, hour,
  how many to keep, a destination, how many to keep there) with at most 14 kept
  per account. A reseller's covers all of its customers' active or suspended
  accounts; a customer's, its own. It is checked by the same hourly job as the
  server's and starts at most once an hour per owner. Its backups are marked with
  the owner (`backups.owner_run`) so that each schedule prunes only its own, local
  and remote, and the manual backups and the server's are never touched by it.
  A removed account takes its destinations and schedule with it; the copies at
  the destinations stay where they are.
- **A reseller reaches its customers' backups**: list, make, delete, download,
  browse and restore files and databases of a customer's account, and send a
  backup to its own destination. Not the backups of accounts of others, and
  not the removed accounts' (those, and the whole-account restore, stay the
  admin's: a restored account carries its own settings rows, so restoring is
  not given to a reseller). Remote copies are shown only at the viewer's own
  destinations.
- **No listing or fetching from an own destination**: bringing a file back from a
  place the owner controls would let the owner hand the server an archive of
  their own making, which restoring then unpacks and, for databases, executes.
  Owners restore from the backups that are on the server; a copy they need back
  from their own destination they upload by hand to the file manager or ask
  the admin to restore.

## Consequences

- RSL-BAK-02 is met for restoring files, mail and databases of a customer from the
  backups the server holds (the scheduled ones, kept up to 14); restoring a
  customer account that no longer exists, or from a copy that is only at the
  reseller's destination, is the admin's.
- A reseller's destinations survive the reseller (there is no reseller removal);
  a customer's go with the account.
- Not done: encryption of the archives before they leave the server, per-reseller
  quotas on the destinations' use, and a check at every upload that the
  destination still resolves to public addresses.
