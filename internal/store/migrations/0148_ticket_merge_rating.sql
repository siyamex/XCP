-- A ticket merged into another keeps its row, closed, and points at it; its messages moved there. The opener may rate the help, 1 to 5; 0: not rated (ADR-0250).
ALTER TABLE tickets ADD COLUMN merged_into TEXT NOT NULL DEFAULT '';
ALTER TABLE tickets ADD COLUMN rating INTEGER NOT NULL DEFAULT 0 CHECK (rating BETWEEN 0 AND 5);
ALTER TABLE tickets ADD COLUMN rating_note TEXT NOT NULL DEFAULT '';
