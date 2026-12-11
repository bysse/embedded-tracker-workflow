CREATE TABLE issues_new (
    id          INTEGER PRIMARY KEY,
    project_id  INTEGER NOT NULL REFERENCES projects(id),
    number      INTEGER NOT NULL,
    title       TEXT NOT NULL,
    body        TEXT NOT NULL DEFAULT '',
    status      TEXT NOT NULL DEFAULT 'open'
                CHECK (status IN ('open', 'in_progress', 'review', 'done', 'closed')),
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL,
    started_at  TEXT,
    finished_at TEXT,
    agents      TEXT NOT NULL DEFAULT '',
    epic_id     INTEGER REFERENCES issues(id) ON DELETE SET NULL,
    UNIQUE (project_id, number)
);
INSERT INTO issues_new (id, project_id, number, title, body, status, created_at, updated_at,
                        started_at, finished_at, agents, epic_id)
    SELECT id, project_id, number, title, body, status, created_at, updated_at,
           started_at, finished_at, agents, epic_id FROM issues;
DROP TABLE issues;
ALTER TABLE issues_new RENAME TO issues;
CREATE INDEX issues_project_status ON issues(project_id, status);
CREATE INDEX issues_epic ON issues(epic_id);
