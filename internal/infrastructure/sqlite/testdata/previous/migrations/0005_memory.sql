CREATE TABLE episodes (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    kind TEXT NOT NULL,
    observation_json TEXT NOT NULL CHECK (json_valid(observation_json)),
    metadata_json TEXT NOT NULL CHECK (json_valid(metadata_json)),
    content_hash TEXT NOT NULL CHECK (length(content_hash) = 64),
    idempotency_key TEXT,
    observed_at TEXT NOT NULL,
    created_at TEXT NOT NULL,
    created_by_type TEXT NOT NULL,
    created_by_id TEXT,
    UNIQUE (project_id, idempotency_key)
) STRICT;
CREATE INDEX episodes_project_hash ON episodes(project_id, content_hash);

CREATE TABLE memories (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    type TEXT NOT NULL,
    content_json TEXT NOT NULL CHECK (json_valid(content_json)),
    content_hash TEXT NOT NULL CHECK (length(content_hash) = 64),
    confidence REAL NOT NULL CHECK (confidence >= 0 AND confidence <= 1),
    status TEXT NOT NULL CHECK (status IN ('active', 'stale', 'archived', 'invalidated', 'superseded')),
    version INTEGER NOT NULL CHECK (version > 0),
    root_id TEXT NOT NULL,
    supersedes_id TEXT,
    idempotency_key TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    created_by_type TEXT NOT NULL,
    created_by_id TEXT,
    UNIQUE (project_id, idempotency_key),
    UNIQUE (project_id, root_id, version),
    FOREIGN KEY (supersedes_id) REFERENCES memories(id)
) STRICT;
CREATE INDEX memories_project_status ON memories(project_id, status, created_at);

CREATE TABLE memory_episode_references (
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    memory_id TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    episode_id TEXT NOT NULL REFERENCES episodes(id),
    purpose TEXT NOT NULL CHECK (purpose IN ('source', 'evidence', 'verification')),
    PRIMARY KEY (memory_id, episode_id, purpose)
) STRICT, WITHOUT ROWID;
CREATE INDEX memory_episode_references_project ON memory_episode_references(project_id, memory_id);

CREATE TABLE memory_feedback (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    memory_id TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    kind TEXT NOT NULL,
    detail_json TEXT NOT NULL CHECK (json_valid(detail_json)),
    created_at TEXT NOT NULL,
    actor_type TEXT NOT NULL,
    actor_id TEXT
) STRICT;
CREATE INDEX memory_feedback_memory ON memory_feedback(project_id, memory_id, created_at);

CREATE TABLE memory_history (
    id INTEGER PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    memory_id TEXT NOT NULL,
    action TEXT NOT NULL,
    snapshot_json TEXT NOT NULL CHECK (json_valid(snapshot_json)),
    occurred_at TEXT NOT NULL,
    actor_type TEXT NOT NULL,
    actor_id TEXT
) STRICT;
CREATE INDEX memory_history_memory ON memory_history(project_id, memory_id, occurred_at);
