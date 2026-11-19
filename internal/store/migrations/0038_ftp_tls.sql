-- FTP logins that may only sign in over TLS (USR-FTP-03).

ALTER TABLE ftp_accounts ADD COLUMN require_tls INTEGER NOT NULL DEFAULT 0 CHECK (require_tls IN (0, 1));
