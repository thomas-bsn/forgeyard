-- The CPU an app reserves on its node, in thousandths of a core; 0 for none. Its memory limit (memory_mb)
-- is its memory reservation.
ALTER TABLE apps ADD COLUMN cpu_millis INTEGER NOT NULL DEFAULT 0;
