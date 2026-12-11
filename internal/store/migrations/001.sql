CREATE TABLE projects (
    id          INTEGER PRIMARY KEY,
    key         TEXT NOT NULL UNIQUE,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    glossary    TEXT NOT NULL DEFAULT ''
                CHECK (glossary IN ('', 'repo', 'off')),
    adrs        TEXT NOT NULL DEFAULT ''
                CHECK (adrs IN ('', 'et', 'repo', 'off')),
    notes       TEXT NOT NULL DEFAULT '',
    kind        TEXT NOT NULL DEFAULT 'normal'
                CHECK (kind IN ('normal', 'epic')),
    created_at  TEXT NOT NULL
);

INSERT INTO projects (key, name, kind, created_at)
    VALUES ('EPIC', 'Epics', 'epic', strftime('%Y-%m-%dT%H:%M:%SZ', 'now'));

CREATE TABLE issues (
    id          INTEGER PRIMARY KEY,
    project_id  INTEGER NOT NULL REFERENCES projects(id),
    number      INTEGER NOT NULL,
    title       TEXT NOT NULL,
    body        TEXT NOT NULL DEFAULT '',
    status      TEXT NOT NULL DEFAULT 'open'
                CHECK (status IN ('open', 'in_progress', 'review', 'done', 'closed')),
    kind        TEXT NOT NULL DEFAULT 'normal'
                CHECK (kind IN ('normal', 'epic')),
    agents      TEXT NOT NULL DEFAULT '',
    epic_id     INTEGER REFERENCES issues(id) ON DELETE SET NULL,
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL,
    started_at  TEXT,
    finished_at TEXT,
    UNIQUE (project_id, number)
);

CREATE INDEX issues_project_status ON issues(project_id, status);
CREATE INDEX issues_epic ON issues(epic_id);

CREATE TABLE comments (
    id         INTEGER PRIMARY KEY,
    issue_id   INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    author     TEXT NOT NULL DEFAULT '',
    body       TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE INDEX comments_issue ON comments(issue_id);

CREATE TABLE issue_labels (
    issue_id INTEGER NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    label    TEXT NOT NULL,
    PRIMARY KEY (issue_id, label)
);

CREATE INDEX issue_labels_label ON issue_labels(label);

CREATE TABLE adrs (
    id         INTEGER PRIMARY KEY,
    project_id INTEGER NOT NULL REFERENCES projects(id),
    number     INTEGER NOT NULL,
    title      TEXT NOT NULL,
    body       TEXT NOT NULL DEFAULT '',
    status     TEXT NOT NULL DEFAULT 'accepted'
               CHECK (status IN ('accepted', 'superseded', 'deprecated')),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE (project_id, number)
);
