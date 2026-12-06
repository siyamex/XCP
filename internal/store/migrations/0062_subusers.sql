-- Sub-users of an account (USR-DASH-07, ADR-0069): a login of role 'subuser'
-- with the account's id and the areas of the panel it may use, as a JSON
-- list. NULL for every other login.

ALTER TABLE logins ADD COLUMN permissions TEXT;
