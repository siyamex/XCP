# ADR-0052: FTP, Google Drive and Dropbox destinations go through rclone

- Status: accepted
- Date: 2026-11-29
- Feature: ADM-BAK-02 (more backup destinations)

## Context

Backups could be copied to a folder, an SFTP server or S3 (ADR-0031), each
written in Go in the agent. Admins also want FTP/FTPS servers, Google Drive
and Dropbox. Each service has its own protocol or API, and Drive and Dropbox
need OAuth tokens that expire and refresh. The feature list names rclone,
which speaks all of them, is in Ubuntu's archive and is widely used.

## Decision

- **xcp-install installs rclone** (Ubuntu's package). The agent runs it
  (`/usr/bin/rclone`, on its allow-list) for the kinds `ftp`, `gdrive` and
  `dropbox`. Folder, SFTP and S3 keep their own Go code.
- **No rclone config file.** Every call describes the destination in its
  environment (`RCLONE_CONFIG_XCP_*`), which only root can read. The FTP
  password is obscured by `rclone obscure -` from its standard input, so it
  never appears on a command line.
- **What rclone does:**
  - `rcat` uploads from the local backup file with its size.
  - `cat` fetches.
  - `lsjson` lists.
  - `deletefile` removes.
  - A test makes the folder, writes a small file and removes it.
- **The same checks as before:** the upload is listed and its size compared,
  and the schedule's retention prunes copies. rclone's own messages (without
  timestamps) reach the admin.
- **OAuth without a callback:** the admin runs `rclone authorize "drive"`
  (or `"dropbox"`) on their own computer and pastes the JSON token it prints.
  - The panel keeps it sealed with the master key, like other secrets, and
    rclone refreshes access with the refresh token on each run.
  - An own OAuth app (client id and secret) is optional.
  - Google Drive uses the `drive.file` scope (only the files XCP made); a
    root folder id can be given.
- **FTP:** explicit FTPS by default, plain FTP when switched off. A
  certificate that does not verify can be accepted per destination.
- The `backup_destinations` table is made again (migration 0044) to allow the
  new kinds; `backup_remote`'s rows are kept aside meanwhile.

## Consequences

- One more program on the server, but many more destinations later at the
  cost of a kind name and its settings (B2, WebDAV, OneDrive...).
- A refreshed access token is not written back, so each run asks for a new
  one with the refresh token. Revoking access at Google or Dropbox breaks
  the destination until a new token is pasted.
- FTP is tested end to end against the server's own Pure-FTPd. Drive and
  Dropbox are tested for their settings only: their APIs need real accounts.
