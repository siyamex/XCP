-- Nodes behind NAT (ADR-0154): an outbound node dials the panel instead of being dialled. Its address is then the panel's address as the node reaches it.
ALTER TABLE nodes ADD COLUMN outbound INTEGER NOT NULL DEFAULT 0;
