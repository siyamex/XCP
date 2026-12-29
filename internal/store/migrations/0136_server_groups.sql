-- Server groups and capacity (ADR-0227): a package names a group, and a new account goes to the online node of that group with the fewest accounts that is not full.
ALTER TABLE nodes ADD COLUMN group_name TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN max_accounts INTEGER NOT NULL DEFAULT 0; -- 0: no limit
