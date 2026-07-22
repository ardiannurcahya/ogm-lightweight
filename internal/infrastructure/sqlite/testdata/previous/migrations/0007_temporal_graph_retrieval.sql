CREATE TABLE entities (
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    id TEXT NOT NULL,
    type TEXT NOT NULL CHECK (type IN ('entity', 'repository', 'file', 'symbol', 'error', 'test')),
    canonical_key TEXT NOT NULL,
    normalized_key TEXT NOT NULL,
    display_name TEXT NOT NULL,
    attributes_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(attributes_json)),
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'stale', 'invalidated')),
    valid_from TEXT NOT NULL,
    valid_until TEXT,
    created_at TEXT NOT NULL,
    PRIMARY KEY (project_id, id),
    UNIQUE (project_id, type, normalized_key),
    CHECK (valid_until IS NULL OR valid_until > valid_from)
) STRICT, WITHOUT ROWID;
CREATE INDEX entities_project_temporal ON entities(project_id, status, valid_from, valid_until);

CREATE TABLE entity_aliases (
    project_id TEXT NOT NULL,
    entity_id TEXT NOT NULL,
    alias TEXT NOT NULL,
    normalized_alias TEXT NOT NULL,
    PRIMARY KEY (project_id, entity_id, normalized_alias),
    FOREIGN KEY (project_id, entity_id) REFERENCES entities(project_id, id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE INDEX entity_aliases_lookup ON entity_aliases(project_id, normalized_alias, entity_id);

CREATE TABLE graph_relations (
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    id TEXT NOT NULL,
    source_entity_id TEXT NOT NULL,
    target_entity_id TEXT NOT NULL,
    predicate TEXT NOT NULL CHECK (predicate IN ('contains', 'defines', 'depends_on', 'imports', 'calls', 'tests', 'fails_with', 'related_to')),
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'stale', 'invalidated')),
    confidence REAL NOT NULL CHECK (confidence >= 0 AND confidence <= 1),
    valid_from TEXT NOT NULL,
    valid_until TEXT,
    created_at TEXT NOT NULL,
    PRIMARY KEY (project_id, id),
    FOREIGN KEY (project_id, source_entity_id) REFERENCES entities(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, target_entity_id) REFERENCES entities(project_id, id) ON DELETE CASCADE,
    CHECK (source_entity_id <> target_entity_id),
    CHECK (valid_until IS NULL OR valid_until > valid_from)
) STRICT, WITHOUT ROWID;
CREATE INDEX graph_relations_source ON graph_relations(project_id, source_entity_id, status, valid_from, valid_until, predicate, target_entity_id);
CREATE INDEX graph_relations_target ON graph_relations(project_id, target_entity_id, status, valid_from, valid_until, predicate, source_entity_id);

CREATE TABLE graph_evidence (
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    id TEXT NOT NULL,
    source_type TEXT NOT NULL CHECK (source_type IN ('episode', 'memory', 'external')),
    source_id TEXT,
    locator TEXT NOT NULL DEFAULT '',
    excerpt TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    PRIMARY KEY (project_id, id)
) STRICT, WITHOUT ROWID;
CREATE INDEX graph_evidence_source ON graph_evidence(project_id, source_type, source_id);

CREATE TABLE relation_evidence (
    project_id TEXT NOT NULL,
    relation_id TEXT NOT NULL,
    evidence_id TEXT NOT NULL,
    PRIMARY KEY (project_id, relation_id, evidence_id),
    FOREIGN KEY (project_id, relation_id) REFERENCES graph_relations(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, evidence_id) REFERENCES graph_evidence(project_id, id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

CREATE TABLE memory_entity_links (
    project_id TEXT NOT NULL,
    memory_id TEXT NOT NULL,
    entity_id TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('subject', 'context', 'root_cause', 'solution', 'verification')),
    evidence_id TEXT,
    PRIMARY KEY (project_id, memory_id, entity_id, role),
    FOREIGN KEY (project_id, memory_id) REFERENCES memories(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, entity_id) REFERENCES entities(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, evidence_id) REFERENCES graph_evidence(project_id, id) ON DELETE SET NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX memory_entity_links_entity ON memory_entity_links(project_id, entity_id, memory_id);

CREATE TABLE exact_search_terms (
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    target_type TEXT NOT NULL CHECK (target_type IN ('episode', 'memory')),
    target_id TEXT NOT NULL,
    field TEXT NOT NULL CHECK (field IN ('error', 'repository', 'file', 'symbol', 'dependency', 'tag')),
    normalized_value TEXT NOT NULL,
    PRIMARY KEY (project_id, target_type, target_id, field, normalized_value)
) STRICT, WITHOUT ROWID;
CREATE INDEX exact_search_lookup ON exact_search_terms(project_id, field, normalized_value, target_type, target_id);

CREATE VIRTUAL TABLE memory_fts USING fts5(project_id UNINDEXED, memory_id UNINDEXED, body, tokenize = 'unicode61 remove_diacritics 2');
CREATE VIRTUAL TABLE episode_fts USING fts5(project_id UNINDEXED, episode_id UNINDEXED, body, tokenize = 'unicode61 remove_diacritics 2');

CREATE TRIGGER memory_fts_insert AFTER INSERT ON memories WHEN NEW.status = 'active' BEGIN
    INSERT INTO memory_fts(project_id, memory_id, body) VALUES (NEW.project_id, NEW.id, NEW.type || ' ' || NEW.content_json);
    INSERT OR IGNORE INTO exact_search_terms(project_id, target_type, target_id, field, normalized_value)
      SELECT NEW.project_id, 'memory', NEW.id, key, lower(trim(CAST(value AS TEXT)))
      FROM json_each(NEW.content_json) WHERE key IN ('error', 'repository', 'file', 'symbol', 'dependency') AND typeof(value) = 'text' AND trim(value) <> '';
    INSERT OR IGNORE INTO exact_search_terms(project_id, target_type, target_id, field, normalized_value)
      SELECT NEW.project_id, 'memory', NEW.id, 'tag', lower(trim(CAST(value AS TEXT)))
      FROM json_each(NEW.content_json, '$.tags') WHERE json_type(NEW.content_json, '$.tags') = 'array' AND typeof(value) = 'text' AND trim(value) <> '';
END;
CREATE TRIGGER memory_fts_status AFTER UPDATE OF status ON memories BEGIN
    DELETE FROM memory_fts WHERE project_id = OLD.project_id AND memory_id = OLD.id;
    INSERT INTO memory_fts(project_id, memory_id, body) SELECT NEW.project_id, NEW.id, NEW.type || ' ' || NEW.content_json WHERE NEW.status = 'active';
END;
CREATE TRIGGER memory_fts_delete AFTER DELETE ON memories BEGIN
    DELETE FROM memory_fts WHERE project_id = OLD.project_id AND memory_id = OLD.id;
    DELETE FROM exact_search_terms WHERE project_id = OLD.project_id AND target_type = 'memory' AND target_id = OLD.id;
END;

CREATE TRIGGER episode_fts_insert AFTER INSERT ON episodes BEGIN
    INSERT INTO episode_fts(project_id, episode_id, body) VALUES (NEW.project_id, NEW.id, NEW.kind || ' ' || NEW.observation_json || ' ' || NEW.metadata_json);
    INSERT OR IGNORE INTO exact_search_terms(project_id, target_type, target_id, field, normalized_value)
      SELECT NEW.project_id, 'episode', NEW.id, key, lower(trim(CAST(value AS TEXT)))
      FROM json_each(NEW.metadata_json) WHERE key IN ('repository', 'file', 'symbol', 'dependency') AND typeof(value) = 'text' AND trim(value) <> '';
    INSERT OR IGNORE INTO exact_search_terms(project_id, target_type, target_id, field, normalized_value)
      SELECT NEW.project_id, 'episode', NEW.id, 'error', lower(trim(CAST(json_extract(NEW.observation_json, '$.error') AS TEXT)))
      WHERE json_type(NEW.observation_json, '$.error') = 'text';
END;
CREATE TRIGGER episode_fts_delete AFTER DELETE ON episodes BEGIN
    DELETE FROM episode_fts WHERE project_id = OLD.project_id AND episode_id = OLD.id;
    DELETE FROM exact_search_terms WHERE project_id = OLD.project_id AND target_type = 'episode' AND target_id = OLD.id;
END;

INSERT INTO memory_fts(project_id, memory_id, body) SELECT project_id, id, type || ' ' || content_json FROM memories WHERE status = 'active';
INSERT INTO episode_fts(project_id, episode_id, body) SELECT project_id, id, kind || ' ' || observation_json || ' ' || metadata_json FROM episodes;
INSERT OR IGNORE INTO exact_search_terms(project_id, target_type, target_id, field, normalized_value)
  SELECT m.project_id, 'memory', m.id, j.key, lower(trim(CAST(j.value AS TEXT))) FROM memories m, json_each(m.content_json) j
  WHERE j.key IN ('error', 'repository', 'file', 'symbol', 'dependency') AND typeof(j.value) = 'text' AND trim(j.value) <> '';
INSERT OR IGNORE INTO exact_search_terms(project_id, target_type, target_id, field, normalized_value)
  SELECT m.project_id, 'memory', m.id, 'tag', lower(trim(CAST(j.value AS TEXT))) FROM memories m, json_each(m.content_json, '$.tags') j
  WHERE json_type(m.content_json, '$.tags') = 'array' AND typeof(j.value) = 'text' AND trim(j.value) <> '';
INSERT OR IGNORE INTO exact_search_terms(project_id, target_type, target_id, field, normalized_value)
  SELECT e.project_id, 'episode', e.id, j.key, lower(trim(CAST(j.value AS TEXT))) FROM episodes e, json_each(e.metadata_json) j
  WHERE j.key IN ('repository', 'file', 'symbol', 'dependency') AND typeof(j.value) = 'text' AND trim(j.value) <> '';
INSERT OR IGNORE INTO exact_search_terms(project_id, target_type, target_id, field, normalized_value)
  SELECT project_id, 'episode', id, 'error', lower(trim(CAST(json_extract(observation_json, '$.error') AS TEXT))) FROM episodes
  WHERE json_type(observation_json, '$.error') = 'text';
