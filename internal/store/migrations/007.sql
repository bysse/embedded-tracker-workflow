ALTER TABLE projects ADD COLUMN kind TEXT NOT NULL DEFAULT 'normal'
    CHECK (kind IN ('normal', 'epic'));
ALTER TABLE issues ADD COLUMN epic_id INTEGER REFERENCES issues(id) ON DELETE SET NULL;
CREATE INDEX issues_epic ON issues(epic_id);
UPDATE projects SET kind = 'epic' WHERE key = 'EPIC';
INSERT INTO projects (key, name, kind, created_at)
    SELECT 'EPIC', 'Epics', 'epic', strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
    WHERE NOT EXISTS (SELECT 1 FROM projects WHERE key = 'EPIC');
