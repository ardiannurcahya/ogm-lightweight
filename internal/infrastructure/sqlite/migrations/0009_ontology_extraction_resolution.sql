CREATE TABLE ontology_types (
    project_id TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('entity', 'relation')),
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    schema_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(schema_json)),
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    built_in INTEGER NOT NULL CHECK (built_in IN (0, 1)),
    created_at TEXT NOT NULL,
    created_by_type TEXT NOT NULL,
    created_by_id TEXT,
    PRIMARY KEY (project_id, kind, name),
    CHECK ((built_in = 1 AND project_id = '') OR (built_in = 0 AND project_id <> ''))
) STRICT, WITHOUT ROWID;

INSERT INTO ontology_types(project_id, kind, name, built_in, created_at, created_by_type) VALUES
('', 'entity', 'entity', 1, '', 'system'), ('', 'entity', 'repository', 1, '', 'system'),
('', 'entity', 'file', 1, '', 'system'), ('', 'entity', 'symbol', 1, '', 'system'),
('', 'entity', 'dependency', 1, '', 'system'), ('', 'entity', 'error', 1, '', 'system'),
('', 'entity', 'test', 1, '', 'system'),
('', 'relation', 'contains', 1, '', 'system'), ('', 'relation', 'defines', 1, '', 'system'),
('', 'relation', 'depends_on', 1, '', 'system'), ('', 'relation', 'imports', 1, '', 'system'),
('', 'relation', 'calls', 1, '', 'system'), ('', 'relation', 'tests', 1, '', 'system'),
('', 'relation', 'fails_with', 1, '', 'system'), ('', 'relation', 'related_to', 1, '', 'system');

ALTER TABLE entities ADD COLUMN ontology_type TEXT;
ALTER TABLE graph_relations ADD COLUMN ontology_predicate TEXT;

CREATE TABLE ontology_audit (
    id INTEGER PRIMARY KEY,
    project_id TEXT NOT NULL,
    action TEXT NOT NULL,
    kind TEXT NOT NULL,
    name TEXT NOT NULL,
    detail_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(detail_json)),
    occurred_at TEXT NOT NULL,
    actor_type TEXT NOT NULL,
    actor_id TEXT
) STRICT;
CREATE INDEX ontology_audit_project ON ontology_audit(project_id, occurred_at, id);

CREATE TABLE extraction_runs (
    project_id TEXT NOT NULL,
    id TEXT NOT NULL,
    memory_id TEXT NOT NULL,
    provider TEXT NOT NULL,
    model TEXT NOT NULL,
    prompt_version TEXT NOT NULL,
    schema_version TEXT NOT NULL,
    result_hash TEXT NOT NULL CHECK (length(result_hash) = 64),
    created_at TEXT NOT NULL,
    PRIMARY KEY (project_id, id),
    FOREIGN KEY (project_id, memory_id) REFERENCES memories(project_id, id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE INDEX extraction_runs_memory ON extraction_runs(project_id, memory_id, created_at);

CREATE TABLE entity_resolution_events (
    project_id TEXT NOT NULL,
    id TEXT NOT NULL,
    action TEXT NOT NULL CHECK (action IN ('resolve', 'alias', 'merge', 'split', 'review')),
    source_entity_id TEXT,
    target_entity_id TEXT,
    candidate_key TEXT NOT NULL DEFAULT '',
    score REAL NOT NULL CHECK (score >= 0 AND score <= 1),
    provenance_type TEXT NOT NULL CHECK (provenance_type IN ('memory', 'episode', 'feedback', 'manual')),
    provenance_id TEXT,
    detail_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(detail_json)),
    created_at TEXT NOT NULL,
    actor_type TEXT NOT NULL,
    actor_id TEXT,
    PRIMARY KEY (project_id, id),
    FOREIGN KEY (project_id, source_entity_id) REFERENCES entities(project_id, id),
    FOREIGN KEY (project_id, target_entity_id) REFERENCES entities(project_id, id)
) STRICT, WITHOUT ROWID;
CREATE INDEX entity_resolution_history ON entity_resolution_events(project_id, source_entity_id, target_entity_id, created_at);

CREATE TABLE scoped_memory_traits (
    project_id TEXT NOT NULL,
    id TEXT NOT NULL,
    memory_id TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('preference', 'procedure', 'negative')),
    state TEXT NOT NULL CHECK (state IN ('tentative', 'verified', 'conflicted', 'stale', 'superseded', 'rejected')),
    trigger_text TEXT NOT NULL DEFAULT '',
    steps_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(steps_json) AND json_type(steps_json) = 'array'),
    prerequisites_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(prerequisites_json) AND json_type(prerequisites_json) = 'array'),
    evidence_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(evidence_json) AND json_type(evidence_json) = 'array'),
    penalty REAL NOT NULL DEFAULT 0 CHECK (penalty >= 0 AND penalty <= 1),
    warning TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    PRIMARY KEY (project_id, id),
    FOREIGN KEY (project_id, memory_id) REFERENCES memories(project_id, id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

CREATE TRIGGER ontology_custom_project_insert BEFORE INSERT ON ontology_types
WHEN NEW.built_in = 0 AND NOT EXISTS (SELECT 1 FROM projects WHERE id = NEW.project_id)
BEGIN SELECT RAISE(ABORT, 'ontology project not found'); END;
CREATE TRIGGER entity_ontology_insert BEFORE INSERT ON entities
WHEN NEW.ontology_type IS NOT NULL AND NOT EXISTS (
  SELECT 1 FROM ontology_types WHERE kind = 'entity' AND name = NEW.ontology_type AND status = 'active' AND (project_id = '' OR project_id = NEW.project_id)
)
BEGIN SELECT RAISE(ABORT, 'entity ontology type not allowed'); END;
CREATE TRIGGER relation_ontology_insert BEFORE INSERT ON graph_relations
WHEN NEW.ontology_predicate IS NOT NULL AND NOT EXISTS (
  SELECT 1 FROM ontology_types WHERE kind = 'relation' AND name = NEW.ontology_predicate AND status = 'active' AND (project_id = '' OR project_id = NEW.project_id)
)
BEGIN SELECT RAISE(ABORT, 'relation ontology type not allowed'); END;
