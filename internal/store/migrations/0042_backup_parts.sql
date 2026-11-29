-- What a partial backup holds (USR-BAK-02): files, mail and databases,
-- comma-separated; '' is a full backup.

ALTER TABLE backups ADD COLUMN parts TEXT NOT NULL DEFAULT '';
