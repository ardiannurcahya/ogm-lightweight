CREATE TABLE legal_holds (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    resource_type TEXT NOT NULL CHECK (resource_type IN ('project','memory','entity')),
    resource_id TEXT NOT NULL,
    reason TEXT NOT NULL,
    created_by TEXT NOT NULL REFERENCES users(id),
    created_at TEXT NOT NULL,
    released_by TEXT REFERENCES users(id),
    released_at TEXT,
    CHECK ((released_by IS NULL) = (released_at IS NULL))
) STRICT;
CREATE UNIQUE INDEX legal_holds_active_resource ON legal_holds(project_id, resource_type, resource_id) WHERE released_at IS NULL;
CREATE INDEX legal_holds_project ON legal_holds(project_id, created_at);

CREATE TABLE project_imports (
    archive_checksum TEXT PRIMARY KEY CHECK (length(archive_checksum) = 64),
    source_project_id TEXT NOT NULL,
    target_project_id TEXT NOT NULL UNIQUE REFERENCES projects(id) ON DELETE RESTRICT,
    imported_at TEXT NOT NULL
) STRICT;
