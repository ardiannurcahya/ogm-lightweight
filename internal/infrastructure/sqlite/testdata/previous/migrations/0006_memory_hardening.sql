PRAGMA secure_delete = ON;

CREATE TABLE memory_history_v6 (
    id INTEGER PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    memory_id TEXT NOT NULL,
    action TEXT NOT NULL,
    occurred_at TEXT NOT NULL,
    actor_type TEXT NOT NULL,
    actor_id TEXT
) STRICT;
INSERT INTO memory_history_v6(id, project_id, memory_id, action, occurred_at, actor_type, actor_id)
SELECT id, project_id, memory_id, action, occurred_at, actor_type, actor_id FROM memory_history;
DROP TABLE memory_history;
ALTER TABLE memory_history_v6 RENAME TO memory_history;
CREATE INDEX memory_history_memory ON memory_history(project_id, memory_id, occurred_at);

CREATE TABLE memory_mutations (
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    idempotency_key TEXT NOT NULL,
    operation TEXT NOT NULL,
    payload_hash TEXT NOT NULL CHECK (length(payload_hash) = 64),
    memory_id TEXT NOT NULL,
    successor_id TEXT,
    created_at TEXT NOT NULL,
    PRIMARY KEY (project_id, idempotency_key)
) STRICT;

CREATE UNIQUE INDEX memories_project_id ON memories(project_id, id);
CREATE UNIQUE INDEX episodes_project_id ON episodes(project_id, id);

CREATE TABLE memory_episode_references_v6 (
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    memory_id TEXT NOT NULL,
    episode_id TEXT NOT NULL,
    purpose TEXT NOT NULL CHECK (purpose IN ('source', 'evidence', 'verification')),
    PRIMARY KEY (memory_id, episode_id, purpose),
    FOREIGN KEY (project_id, memory_id) REFERENCES memories(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, episode_id) REFERENCES episodes(project_id, id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
INSERT INTO memory_episode_references_v6(project_id, memory_id, episode_id, purpose)
SELECT project_id, memory_id, episode_id, purpose FROM memory_episode_references;
DROP TABLE memory_episode_references;
ALTER TABLE memory_episode_references_v6 RENAME TO memory_episode_references;
CREATE INDEX memory_episode_references_project ON memory_episode_references(project_id, memory_id);

CREATE TABLE memory_feedback_v6 (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    memory_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    detail_json TEXT NOT NULL CHECK (json_valid(detail_json)),
    created_at TEXT NOT NULL,
    actor_type TEXT NOT NULL,
    actor_id TEXT,
    FOREIGN KEY (project_id, memory_id) REFERENCES memories(project_id, id) ON DELETE CASCADE
) STRICT;
INSERT INTO memory_feedback_v6(id, project_id, memory_id, kind, detail_json, created_at, actor_type, actor_id)
SELECT id, project_id, memory_id, kind, detail_json, created_at, actor_type, actor_id FROM memory_feedback;
DROP TABLE memory_feedback;
ALTER TABLE memory_feedback_v6 RENAME TO memory_feedback;
CREATE INDEX memory_feedback_memory ON memory_feedback(project_id, memory_id, created_at);

CREATE TABLE memory_relationships (
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    predecessor_id TEXT NOT NULL,
    successor_id TEXT NOT NULL,
    relationship TEXT NOT NULL CHECK (relationship IN ('supersedes', 'merges')),
    PRIMARY KEY (project_id, predecessor_id, successor_id, relationship),
    CHECK (predecessor_id <> successor_id),
    FOREIGN KEY (project_id, predecessor_id) REFERENCES memories(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, successor_id) REFERENCES memories(project_id, id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

CREATE TRIGGER episodes_immutable_update BEFORE UPDATE OF id, project_id, kind, observation_json, metadata_json, content_hash, idempotency_key, observed_at, created_at, created_by_type, created_by_id ON episodes
BEGIN SELECT RAISE(ABORT, 'episode immutable fields cannot be updated'); END;
CREATE TRIGGER memories_immutable_update BEFORE UPDATE OF id, project_id, type, content_json, content_hash, version, root_id, supersedes_id, idempotency_key, created_at, created_by_type, created_by_id ON memories
BEGIN SELECT RAISE(ABORT, 'memory immutable fields cannot be updated'); END;
CREATE TRIGGER memory_supersedes_project_insert BEFORE INSERT ON memories
WHEN NEW.supersedes_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM memories WHERE project_id = NEW.project_id AND id = NEW.supersedes_id)
BEGIN SELECT RAISE(ABORT, 'memory supersedes project mismatch'); END;
CREATE TRIGGER memory_reference_project_insert BEFORE INSERT ON memory_episode_references
WHEN NOT EXISTS (SELECT 1 FROM memories WHERE project_id = NEW.project_id AND id = NEW.memory_id)
  OR NOT EXISTS (SELECT 1 FROM episodes WHERE project_id = NEW.project_id AND id = NEW.episode_id)
BEGIN SELECT RAISE(ABORT, 'memory reference project mismatch'); END;
CREATE TRIGGER memory_feedback_project_insert BEFORE INSERT ON memory_feedback
WHEN NOT EXISTS (SELECT 1 FROM memories WHERE project_id = NEW.project_id AND id = NEW.memory_id)
BEGIN SELECT RAISE(ABORT, 'memory feedback project mismatch'); END;
