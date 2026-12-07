-- Staff: a login of role admin that may use only some areas of the admin's
-- panel (ADM-RSL-07, ADR-0089), as a JSON list. NULL for a full admin and for
-- every other login.

ALTER TABLE logins ADD COLUMN staff_areas TEXT;
