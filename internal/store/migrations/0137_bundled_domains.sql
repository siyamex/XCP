-- A domain bought or transferred with hosting (ADR-0229): its order is paid with the hosting order it names, whose invoice carries its price.
ALTER TABLE orders ADD COLUMN parent_id TEXT NOT NULL DEFAULT '';
CREATE INDEX orders_parent ON orders (parent_id) WHERE parent_id <> '';
