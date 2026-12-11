ALTER TABLE issues ADD COLUMN started_at TEXT;
ALTER TABLE issues ADD COLUMN finished_at TEXT;
UPDATE issues SET finished_at = updated_at WHERE status IN ('done', 'closed');
