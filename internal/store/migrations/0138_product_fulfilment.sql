-- Products that are not hosting limits (ADR-0230): an add-on is delivered by hand or by a module (a signed HTTP bridge).
ALTER TABLE store_addons ADD COLUMN fulfil TEXT NOT NULL DEFAULT '';      -- '' limits only, manual, module
ALTER TABLE store_addons ADD COLUMN module_url TEXT NOT NULL DEFAULT '';
ALTER TABLE store_addons ADD COLUMN module_secret BLOB;                  -- sealed
ALTER TABLE account_addons ADD COLUMN fulfil TEXT NOT NULL DEFAULT '';    -- copied when bought
ALTER TABLE account_addons ADD COLUMN fulfil_state TEXT NOT NULL DEFAULT ''; -- '' nothing to deliver, pending, done, failed
ALTER TABLE account_addons ADD COLUMN detail TEXT NOT NULL DEFAULT '';    -- what the customer is given: a licence key, login details
ALTER TABLE account_addons ADD COLUMN fulfil_error TEXT NOT NULL DEFAULT '';
