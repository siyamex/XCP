-- Each login's preferences (USR-DASH-06): language, date format, theme.

ALTER TABLE logins ADD COLUMN prefs TEXT NOT NULL DEFAULT '{}';
