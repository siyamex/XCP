-- The install an app was copied from, so that the copy can be pushed back to it (ADR-0251). '' or an install that is gone: no way back.
ALTER TABLE app_installs ADD COLUMN clone_of TEXT NOT NULL DEFAULT '';
