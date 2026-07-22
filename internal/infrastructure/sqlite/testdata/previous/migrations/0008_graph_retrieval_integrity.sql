CREATE TABLE entity_versions (
    project_id TEXT NOT NULL,
    entity_id TEXT NOT NULL,
    version INTEGER NOT NULL CHECK (version > 0),
    canonical_key TEXT NOT NULL,
    normalized_key TEXT NOT NULL,
    display_name TEXT NOT NULL,
    attributes_json TEXT NOT NULL CHECK (json_valid(attributes_json)),
    status TEXT NOT NULL CHECK (status IN ('active', 'stale', 'invalidated')),
    valid_from TEXT NOT NULL,
    valid_until TEXT,
    created_at TEXT NOT NULL,
    PRIMARY KEY (project_id, entity_id, version),
    FOREIGN KEY (project_id, entity_id) REFERENCES entities(project_id, id) ON DELETE CASCADE,
    CHECK (valid_until IS NULL OR valid_until > valid_from)
) STRICT, WITHOUT ROWID;
CREATE UNIQUE INDEX entity_versions_current ON entity_versions(project_id, entity_id) WHERE valid_until IS NULL;
CREATE INDEX entity_versions_temporal ON entity_versions(project_id, entity_id, valid_from, valid_until);
CREATE INDEX entity_versions_key_temporal ON entity_versions(project_id, normalized_key, valid_from, valid_until);

CREATE TABLE entity_version_aliases (
    project_id TEXT NOT NULL,
    entity_id TEXT NOT NULL,
    version INTEGER NOT NULL,
    alias TEXT NOT NULL,
    normalized_alias TEXT NOT NULL,
    PRIMARY KEY (project_id, entity_id, version, normalized_alias),
    FOREIGN KEY (project_id, entity_id, version) REFERENCES entity_versions(project_id, entity_id, version) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE INDEX entity_version_aliases_lookup ON entity_version_aliases(project_id, normalized_alias, entity_id, version);

INSERT INTO entity_versions(project_id, entity_id, version, canonical_key, normalized_key, display_name, attributes_json, status, valid_from, valid_until, created_at)
SELECT project_id, id, 1, canonical_key, normalized_key, display_name, attributes_json, status, valid_from, valid_until, created_at FROM entities;
INSERT INTO entity_version_aliases(project_id, entity_id, version, alias, normalized_alias)
SELECT project_id, entity_id, 1, alias, normalized_alias FROM entity_aliases;

DROP TRIGGER memory_fts_insert;
DROP TRIGGER memory_fts_status;
DROP TRIGGER episode_fts_insert;

-- Version 0007 used SQLite lower/trim semantics. The application repopulates
-- this derived index once with its documented Go normalization.
DELETE FROM exact_search_terms;
CREATE TABLE exact_search_index_state (
    singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
    normalization_version INTEGER NOT NULL CHECK (normalization_version >= 0)
) STRICT;
INSERT INTO exact_search_index_state(singleton, normalization_version) VALUES (1, 0);

CREATE TRIGGER memory_search_insert AFTER INSERT ON memories WHEN NEW.status = 'active' BEGIN
    INSERT INTO memory_fts(project_id, memory_id, body) VALUES (NEW.project_id, NEW.id, NEW.type || ' ' || NEW.content_json);
END;
CREATE TRIGGER memory_search_status AFTER UPDATE OF status ON memories BEGIN
    DELETE FROM memory_fts WHERE project_id = OLD.project_id AND memory_id = OLD.id;
    DELETE FROM exact_search_terms WHERE project_id = OLD.project_id AND target_type = 'memory' AND target_id = OLD.id;
    INSERT INTO memory_fts(project_id, memory_id, body) SELECT NEW.project_id, NEW.id, NEW.type || ' ' || NEW.content_json WHERE NEW.status = 'active';
END;
CREATE TRIGGER episode_search_insert AFTER INSERT ON episodes BEGIN
    INSERT INTO episode_fts(project_id, episode_id, body) VALUES (NEW.project_id, NEW.id, NEW.kind || ' ' || NEW.observation_json || ' ' || NEW.metadata_json);
END;

CREATE TRIGGER graph_evidence_source_insert BEFORE INSERT ON graph_evidence BEGIN
    SELECT CASE
      WHEN NEW.source_type = 'episode' AND (NEW.source_id IS NULL OR NOT EXISTS (SELECT 1 FROM episodes WHERE project_id = NEW.project_id AND id = NEW.source_id)) THEN RAISE(ABORT, 'graph evidence episode source not found')
      WHEN NEW.source_type = 'memory' AND (NEW.source_id IS NULL OR NOT EXISTS (SELECT 1 FROM memories WHERE project_id = NEW.project_id AND id = NEW.source_id)) THEN RAISE(ABORT, 'graph evidence memory source not found')
      WHEN NEW.source_type = 'external' AND NEW.source_id IS NOT NULL THEN RAISE(ABORT, 'external graph evidence cannot have an internal source id')
    END;
END;
CREATE TRIGGER graph_evidence_memory_delete AFTER DELETE ON memories BEGIN
    DELETE FROM graph_evidence WHERE project_id = OLD.project_id AND source_type = 'memory' AND source_id = OLD.id;
END;
CREATE TRIGGER graph_evidence_episode_delete AFTER DELETE ON episodes BEGIN
    DELETE FROM graph_evidence WHERE project_id = OLD.project_id AND source_type = 'episode' AND source_id = OLD.id;
END;
CREATE TRIGGER graph_evidence_relation_unlink AFTER DELETE ON relation_evidence BEGIN
    DELETE FROM graph_evidence
    WHERE project_id = OLD.project_id AND id = OLD.evidence_id
      AND NOT EXISTS (SELECT 1 FROM relation_evidence WHERE project_id = OLD.project_id AND evidence_id = OLD.evidence_id)
      AND NOT EXISTS (SELECT 1 FROM memory_entity_links WHERE project_id = OLD.project_id AND evidence_id = OLD.evidence_id);
END;
CREATE TRIGGER graph_evidence_memory_unlink AFTER DELETE ON memory_entity_links WHEN OLD.evidence_id IS NOT NULL BEGIN
    DELETE FROM graph_evidence
    WHERE project_id = OLD.project_id AND id = OLD.evidence_id
      AND NOT EXISTS (SELECT 1 FROM relation_evidence WHERE project_id = OLD.project_id AND evidence_id = OLD.evidence_id)
      AND NOT EXISTS (SELECT 1 FROM memory_entity_links WHERE project_id = OLD.project_id AND evidence_id = OLD.evidence_id);
END;
CREATE TRIGGER graph_evidence_memory_relink AFTER UPDATE OF evidence_id ON memory_entity_links WHEN OLD.evidence_id IS NOT NULL BEGIN
    DELETE FROM graph_evidence
    WHERE project_id = OLD.project_id AND id = OLD.evidence_id
      AND NOT EXISTS (SELECT 1 FROM relation_evidence WHERE project_id = OLD.project_id AND evidence_id = OLD.evidence_id)
      AND NOT EXISTS (SELECT 1 FROM memory_entity_links WHERE project_id = OLD.project_id AND evidence_id = OLD.evidence_id);
END;
