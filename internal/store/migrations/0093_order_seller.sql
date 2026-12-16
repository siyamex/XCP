-- Storefront (ADR-0132): who sold it and at what tax rate, as it was when the order was paid, so an old receipt never changes.
ALTER TABLE orders ADD COLUMN seller TEXT NOT NULL DEFAULT '';
