-- The cron job an installed app needs (ADR-0187), made by the installer and removed with the app; '' when it has none.
ALTER TABLE app_installs ADD COLUMN cron_id TEXT NOT NULL DEFAULT '';
