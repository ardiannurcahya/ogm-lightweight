ALTER TABLE extraction_runs ADD COLUMN memory_version INTEGER NOT NULL DEFAULT 1 CHECK (memory_version > 0);
ALTER TABLE extraction_runs ADD COLUMN idempotency_key TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX extraction_runs_idempotency ON extraction_runs(project_id, memory_id, memory_version, provider, model, prompt_version, schema_version, idempotency_key);
CREATE UNIQUE INDEX extraction_runs_result ON extraction_runs(project_id, memory_id, memory_version, provider, model, prompt_version, schema_version, idempotency_key, result_hash);

CREATE TABLE ontology_versions (
    project_id TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('entity', 'relation')),
    name TEXT NOT NULL,
    version INTEGER NOT NULL CHECK (version > 0),
    description TEXT NOT NULL,
    schema_json TEXT NOT NULL CHECK (json_valid(schema_json)),
    schema_hash TEXT NOT NULL CHECK (length(schema_hash) = 64),
    status TEXT NOT NULL CHECK (status IN ('active', 'disabled')),
    created_at TEXT NOT NULL,
    actor_type TEXT NOT NULL,
    actor_id TEXT,
    PRIMARY KEY (project_id, kind, name, version),
    FOREIGN KEY (project_id, kind, name) REFERENCES ontology_types(project_id, kind, name) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

ALTER TABLE scoped_memory_traits ADD COLUMN statement_text TEXT NOT NULL DEFAULT '';
ALTER TABLE scoped_memory_traits ADD COLUMN scope_type TEXT NOT NULL DEFAULT 'project' CHECK (scope_type IN ('project', 'repository', 'file', 'symbol', 'dependency', 'error'));
ALTER TABLE scoped_memory_traits ADD COLUMN scope_key TEXT NOT NULL DEFAULT '';
ALTER TABLE scoped_memory_traits ADD COLUMN superseded_by_id TEXT;
ALTER TABLE scoped_memory_traits ADD COLUMN updated_at TEXT NOT NULL DEFAULT '';
CREATE INDEX scoped_traits_precedence ON scoped_memory_traits(project_id, state, scope_type, scope_key, kind, updated_at);
CREATE TABLE trait_history (
    project_id TEXT NOT NULL,
    trait_id TEXT NOT NULL,
    sequence INTEGER NOT NULL,
    from_state TEXT NOT NULL,
    to_state TEXT NOT NULL,
    superseded_by_id TEXT,
    occurred_at TEXT NOT NULL,
    actor_type TEXT NOT NULL,
    actor_id TEXT,
    PRIMARY KEY (project_id, trait_id, sequence),
    FOREIGN KEY (project_id, trait_id) REFERENCES scoped_memory_traits(project_id, id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

CREATE TABLE entity_resolution_rewrites (
    project_id TEXT NOT NULL,
    event_id TEXT NOT NULL,
    object_type TEXT NOT NULL CHECK (object_type IN ('entity_version', 'relation', 'memory_link', 'alias')),
    predecessor_id TEXT NOT NULL,
    successor_id TEXT,
    disposition TEXT NOT NULL CHECK (disposition IN ('successor', 'self_edge', 'duplicate', 'moved', 'copied', 'closed')),
    detail_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(detail_json)),
    PRIMARY KEY (project_id, event_id, object_type, predecessor_id, disposition),
    FOREIGN KEY (project_id, event_id) REFERENCES entity_resolution_events(project_id, id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

CREATE TABLE memory_entity_link_history (
    project_id TEXT NOT NULL,
    event_id TEXT NOT NULL,
    memory_id TEXT NOT NULL,
    entity_id TEXT NOT NULL,
    role TEXT NOT NULL,
    evidence_id TEXT,
    action TEXT NOT NULL CHECK (action IN ('closed', 'created')),
    occurred_at TEXT NOT NULL,
    PRIMARY KEY (project_id, event_id, memory_id, entity_id, role, action)
) STRICT, WITHOUT ROWID;

CREATE TRIGGER graph_relation_no_duplicate_insert BEFORE INSERT ON graph_relations
WHEN NEW.status = 'active' AND NEW.valid_until IS NULL AND EXISTS (
  SELECT 1 FROM graph_relations existing
  WHERE existing.project_id = NEW.project_id AND existing.source_entity_id = NEW.source_entity_id
    AND existing.target_entity_id = NEW.target_entity_id
    AND COALESCE(existing.ontology_predicate, existing.predicate) = COALESCE(NEW.ontology_predicate, NEW.predicate)
    AND existing.status = 'active' AND existing.valid_until IS NULL
)
BEGIN SELECT RAISE(ABORT, 'duplicate active graph relation'); END;
