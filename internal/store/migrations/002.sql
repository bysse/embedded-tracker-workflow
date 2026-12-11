ALTER TABLE projects ADD COLUMN glossary TEXT NOT NULL DEFAULT ''
    CHECK (glossary IN ('', 'repo', 'off'));
ALTER TABLE projects ADD COLUMN adrs TEXT NOT NULL DEFAULT ''
    CHECK (adrs IN ('', 'et', 'repo', 'off'));
ALTER TABLE projects ADD COLUMN notes TEXT NOT NULL DEFAULT '';
