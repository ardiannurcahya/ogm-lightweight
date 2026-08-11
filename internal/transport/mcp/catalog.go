package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/application"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

type tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations,omitempty"`
}

func schema(properties map[string]any, required ...string) map[string]any {
	value := map[string]any{"type": "object", "additionalProperties": false, "properties": properties}
	if len(required) > 0 {
		value["required"] = required
	}
	return value
}

func stringProperty(description string) map[string]any {
	return map[string]any{"type": "string", "description": description, "maxLength": 200}
}

func boundedString(description string, maximum int) map[string]any {
	return map[string]any{"type": "string", "description": description, "maxLength": maximum}
}

const typedContentDescription = "Strict type-specific content, bounded to 128 KiB. Allowed fields: bugfix={summary,root_cause,fix,verification}; decision={decision,rationale,alternatives}; preference={subject,preference,context}; procedure={name,steps,prerequisites}; research={question,finding,sources}; trading={instrument,thesis,risk,timeframe}; learning={topic,lesson,application}; fact={subject,value,unit}; custom=any non-empty object. Do not add undeclared top-level fields."

func tools() []tool {
	references := map[string]any{
		"type": "array", "maxItems": 100,
		"items": schema(map[string]any{
			"episode_id": boundedString("Episode ID", 200),
			"purpose":    map[string]any{"type": "string", "enum": []string{"source", "evidence", "verification"}},
		}, "episode_id", "purpose"),
	}
	return []tool{
		{Name: "memory_recall", Description: "Recall bounded, explainable memory capsules for the authorized project.", InputSchema: schema(map[string]any{"text": map[string]any{"type": "string", "maxLength": 4096}, "exact": map[string]any{"type": "object", "maxProperties": 6, "additionalProperties": map[string]any{"type": "string", "maxLength": 2048}}, "entity_key": map[string]any{"type": "string", "maxLength": 2048}, "as_of": map[string]any{"type": "string", "format": "date-time"}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 50}}), Annotations: map[string]any{"readOnlyHint": true}},
		{Name: "memory_observe", Description: "Persist one immutable, redacted evidence episode.", InputSchema: schema(map[string]any{"kind": map[string]any{"type": "string", "enum": []string{"observation", "message", "command", "command_output", "file", "code", "tool_call", "tool_result", "error", "event"}}, "observation": map[string]any{"description": "JSON evidence, bounded to 256 KiB"}, "metadata": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{"repository": boundedString("Repository", 2048), "branch": boundedString("Branch", 2048), "commit": boundedString("Commit", 2048), "file": boundedString("File", 2048), "symbol": boundedString("Symbol", 2048), "command": boundedString("Command", 2048), "runtime": boundedString("Runtime", 2048), "dependency": boundedString("Dependency", 2048), "tool": boundedString("Tool", 2048), "session": boundedString("Session", 2048)}}, "observed_at": map[string]any{"type": "string", "format": "date-time"}, "idempotency_key": stringProperty("Stable operation key")}, "kind", "observation", "idempotency_key")},
		{Name: "memory_commit", Description: "Commit a typed durable memory supported by episode evidence.", InputSchema: schema(map[string]any{"type": map[string]any{"type": "string", "enum": []string{"bugfix", "decision", "preference", "procedure", "research", "trading", "learning", "fact", "custom"}}, "content": map[string]any{"type": "object", "description": typedContentDescription}, "confidence": map[string]any{"type": "number", "minimum": 0, "maximum": 1}, "episodes": references, "idempotency_key": stringProperty("Stable operation key")}, "type", "content", "confidence", "episodes", "idempotency_key")},
		{Name: "memory_feedback", Description: "Confirm, reject, correct, merge, supersede, stale, or verify a memory.", InputSchema: schema(map[string]any{"memory_id": stringProperty("Memory ID"), "kind": map[string]any{"type": "string", "enum": []string{"confirm", "reject", "correct", "supersede", "merge", "stale", "verified"}}, "detail": map[string]any{"type": "object"}, "content": map[string]any{"type": "object"}, "confidence": map[string]any{"type": "number", "minimum": 0, "maximum": 1}, "episodes": references, "target_id": stringProperty("Merge or supersession target"), "idempotency_key": stringProperty("Stable operation key")}, "memory_id", "kind", "idempotency_key")},
		{Name: "memory_forget", Description: "Archive or invalidate by default; hard delete requires explicit mode and owner privilege.", InputSchema: schema(map[string]any{"memory_id": stringProperty("Memory ID"), "mode": map[string]any{"type": "string", "enum": []string{"archive", "invalidate", "hard_delete"}, "default": "archive"}, "idempotency_key": stringProperty("Required except for hard_delete")}, "memory_id")},
		{Name: "memory_inspect", Description: "Read bounded memory provenance and ranking explanation; never returns prompts or credentials.", InputSchema: schema(map[string]any{"memory_id": stringProperty("Memory ID"), "include_inactive": map[string]any{"type": "boolean", "default": false}}, "memory_id"), Annotations: map[string]any{"readOnlyHint": true}},
		{Name: "codebase_find_symbol", Description: "Find symbols (functions, structs, interfaces, methods) by name, kind, or file without reading source files.", InputSchema: schema(map[string]any{"query": map[string]any{"type": "string", "maxLength": 200}, "kind": map[string]any{"type": "string", "enum": []string{"function", "method", "struct", "interface", "type"}}, "file": map[string]any{"type": "string", "maxLength": 2048}}), Annotations: map[string]any{"readOnlyHint": true}},
		{Name: "codebase_call_graph", Description: "Trace callers and callees for a symbol up to 2 hops.", InputSchema: schema(map[string]any{"symbol_key": boundedString("Symbol key or name", 2048), "direction": map[string]any{"type": "string", "enum": []string{"callers", "callees", "both"}, "default": "both"}, "depth": map[string]any{"type": "integer", "minimum": 1, "maximum": 2, "default": 1}}, "symbol_key"), Annotations: map[string]any{"readOnlyHint": true}},
		{Name: "codebase_impact_analysis", Description: "Analyze downstream blast radius, affected files, and past linked incident/decision memories for a symbol.", InputSchema: schema(map[string]any{"symbol_key": boundedString("Symbol key or name", 2048)}, "symbol_key"), Annotations: map[string]any{"readOnlyHint": true}},
		{Name: "codebase_file_summary", Description: "Get high-density architectural summary of a file (package, LOC, defined symbols, signatures, and linked memories).", InputSchema: schema(map[string]any{"file": boundedString("Relative file path", 2048)}, "file"), Annotations: map[string]any{"readOnlyHint": true}},
		{Name: "codebase_index", Description: "Scan and index the local codebase directory into the knowledge graph.", InputSchema: schema(map[string]any{"path": boundedString("Root directory path", 2048), "incremental": map[string]any{"type": "boolean", "default": true}})},
	}
}

func (s *Server) callTool(ctx context.Context, actor application.Principal, projectID string, raw json.RawMessage) (any, error) {
	var call struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Meta      json.RawMessage `json:"_meta,omitempty"`
	}
	if err := decodeStrict(raw, &call); err != nil {
		return nil, err
	}
	if call.Name == "" || len(call.Arguments) == 0 || len(call.Arguments) > 256<<10 {
		return nil, errors.New("invalid params")
	}
	var value any
	var err error
	switch call.Name {
	case "memory_recall":
		var input struct {
			Text      string            `json:"text"`
			Exact     map[string]string `json:"exact"`
			EntityKey string            `json:"entity_key"`
			AsOf      string            `json:"as_of"`
			Limit     int               `json:"limit"`
		}
		if err = decodeStrict(call.Arguments, &input); err == nil {
			if len(input.Text) > 4096 || len(input.EntityKey) > 2048 || len(input.Exact) > 6 || input.Limit < 0 || input.Limit > 50 {
				err = errors.New("invalid params")
			}
			for key, value := range input.Exact {
				if len(key) > 100 || len(value) > 2048 {
					err = errors.New("invalid params")
				}
			}
			var asOf time.Time
			if err == nil && input.AsOf != "" {
				asOf, err = time.Parse(time.RFC3339Nano, input.AsOf)
				if err != nil {
					err = errors.New("invalid params")
				}
			}
			if err == nil {
				value, err = s.services.Graph.Recall(ctx, actor, domain.RecallQuery{ProjectID: projectID, Text: input.Text, Exact: input.Exact, EntityKey: input.EntityKey, AsOf: asOf, Limit: min(input.Limit, 50)})
			}
		}
	case "memory_observe":
		var input struct {
			Kind           string                 `json:"kind"`
			Observation    json.RawMessage        `json:"observation"`
			Metadata       domain.EpisodeMetadata `json:"metadata"`
			ObservedAt     string                 `json:"observed_at"`
			IdempotencyKey string                 `json:"idempotency_key"`
		}
		if err = decodeStrict(call.Arguments, &input); err == nil {
			if len(input.Observation) == 0 || len(input.Observation) > 256<<10 || len(input.IdempotencyKey) > 200 {
				err = errors.New("invalid params")
			}
			var observedAt time.Time
			if err == nil && input.ObservedAt != "" {
				observedAt, err = time.Parse(time.RFC3339Nano, input.ObservedAt)
				if err != nil {
					err = errors.New("invalid params")
				}
			}
			if err == nil {
				var replayed bool
				value, replayed, err = s.services.Memory.CreateEpisode(ctx, actor, application.CreateEpisodeInput{ProjectID: projectID, Kind: input.Kind, Observation: input.Observation, Metadata: input.Metadata, ObservedAt: observedAt, IdempotencyKey: input.IdempotencyKey})
				if err == nil {
					value = map[string]any{"episode": value, "replayed": replayed}
				}
			}
		}
	case "memory_commit":
		var input struct {
			Type           string                    `json:"type"`
			Content        json.RawMessage           `json:"content"`
			Confidence     float64                   `json:"confidence"`
			Episodes       []domain.EpisodeReference `json:"episodes"`
			IdempotencyKey string                    `json:"idempotency_key"`
		}
		if err = decodeStrict(call.Arguments, &input); err == nil {
			if len(input.Content) == 0 || len(input.Content) > 128<<10 || len(input.Episodes) > 100 || len(input.IdempotencyKey) > 200 {
				err = errors.New("invalid params")
			} else {
				var replayed bool
				value, replayed, err = s.services.Memory.Commit(ctx, actor, application.CommitMemoryInput{ProjectID: projectID, Type: input.Type, Content: input.Content, Confidence: input.Confidence, References: input.Episodes, IdempotencyKey: input.IdempotencyKey})
				if err == nil {
					value = map[string]any{"memory": value, "replayed": replayed}
				}
			}
		}
	case "memory_feedback":
		var input struct {
			MemoryID       string                    `json:"memory_id"`
			Kind           string                    `json:"kind"`
			Detail         json.RawMessage           `json:"detail"`
			Content        json.RawMessage           `json:"content"`
			Confidence     *float64                  `json:"confidence"`
			Episodes       []domain.EpisodeReference `json:"episodes"`
			TargetID       string                    `json:"target_id"`
			IdempotencyKey string                    `json:"idempotency_key"`
		}
		if err = decodeStrict(call.Arguments, &input); err == nil {
			if len(input.Detail) > 32<<10 || len(input.Content) > 128<<10 || len(input.Episodes) > 100 || len(input.IdempotencyKey) > 200 {
				err = errors.New("invalid params")
			} else {
				var replayed bool
				value, replayed, err = s.services.Memory.Feedback(ctx, actor, application.FeedbackInput{ProjectID: projectID, MemoryID: input.MemoryID, Kind: input.Kind, Detail: input.Detail, Content: input.Content, Confidence: input.Confidence, References: input.Episodes, TargetID: input.TargetID, IdempotencyKey: input.IdempotencyKey})
				if err == nil {
					value = map[string]any{"detail": value, "replayed": replayed}
				}
			}
		}
	case "memory_forget":
		var input struct {
			MemoryID       string `json:"memory_id"`
			Mode           string `json:"mode"`
			IdempotencyKey string `json:"idempotency_key"`
		}
		if err = decodeStrict(call.Arguments, &input); err == nil {
			if input.Mode == "" {
				input.Mode = "archive"
			}
			switch input.Mode {
			case "archive", "invalidate":
				var replayed bool
				replayed, err = s.services.Memory.SetStatus(ctx, actor, projectID, input.MemoryID, map[string]string{"archive": "archived", "invalidate": "invalidated"}[input.Mode], input.IdempotencyKey)
				value = map[string]any{"mode": input.Mode, "replayed": replayed}
			case "hard_delete":
				err = s.services.Memory.HardDelete(ctx, actor, projectID, input.MemoryID)
				value = map[string]any{"mode": input.Mode, "deleted": err == nil}
			default:
				err = errors.New("invalid params")
			}
		}
	case "memory_inspect":
		var input struct {
			MemoryID        string `json:"memory_id"`
			IncludeInactive bool   `json:"include_inactive"`
		}
		if err = decodeStrict(call.Arguments, &input); err == nil {
			var detail domain.MemoryDetail
			detail, err = s.services.Memory.Detail(ctx, actor, projectID, input.MemoryID, input.IncludeInactive)
			if err == nil {
				value = map[string]any{
					"detail": detail,
					"explain": map[string]any{
						"status": detail.Memory.Status, "confidence": detail.Memory.Confidence,
						"evidence_count": len(detail.Evidence), "history_count": len(detail.History),
						"ranking": "Use memory_recall for query-specific score components.",
					},
				}
			}
		}
	case "codebase_find_symbol":
		if s.services.Codebase == nil {
			err = errors.New("codebase service is not configured")
			break
		}
		if s.services.Watcher != nil {
			_ = s.services.Watcher.CheckAndSyncJIT(ctx)
		}
		var input struct {
			Query string `json:"query"`
			Kind  string `json:"kind"`
			File  string `json:"file"`
		}
		if err = decodeStrict(call.Arguments, &input); err == nil {
			value, err = s.services.Codebase.FindSymbol(ctx, actor, projectID, input.Query, input.Kind, input.File)
		}
	case "codebase_call_graph":
		if s.services.Codebase == nil {
			err = errors.New("codebase service is not configured")
			break
		}
		if s.services.Watcher != nil {
			_ = s.services.Watcher.CheckAndSyncJIT(ctx)
		}
		var input struct {
			SymbolKey string `json:"symbol_key"`
			Direction string `json:"direction"`
			Depth     int    `json:"depth"`
		}
		if err = decodeStrict(call.Arguments, &input); err == nil {
			value, err = s.services.Codebase.GetCallGraph(ctx, actor, projectID, input.SymbolKey, input.Direction, input.Depth)
		}
	case "codebase_impact_analysis":
		if s.services.Codebase == nil {
			err = errors.New("codebase service is not configured")
			break
		}
		if s.services.Watcher != nil {
			_ = s.services.Watcher.CheckAndSyncJIT(ctx)
		}
		var input struct {
			SymbolKey string `json:"symbol_key"`
		}
		if err = decodeStrict(call.Arguments, &input); err == nil {
			value, err = s.services.Codebase.GetImpactAnalysis(ctx, actor, projectID, input.SymbolKey)
		}
	case "codebase_file_summary":
		if s.services.Codebase == nil {
			err = errors.New("codebase service is not configured")
			break
		}
		if s.services.Watcher != nil {
			_ = s.services.Watcher.CheckAndSyncJIT(ctx)
		}
		var input struct {
			File string `json:"file"`
		}
		if err = decodeStrict(call.Arguments, &input); err == nil {
			value, err = s.services.Codebase.GetFileSummary(ctx, actor, projectID, input.File)
		}
	case "codebase_index":
		if s.services.Codebase == nil {
			err = errors.New("codebase service is not configured")
			break
		}
		var input struct {
			Path        string   `json:"path"`
			Incremental bool     `json:"incremental"`
			Ignore      []string `json:"ignore"`
		}
		if err = decodeStrict(call.Arguments, &input); err == nil {
			if input.Path == "" {
				input.Path = "."
			}
			value, err = s.services.Codebase.IndexDirectory(ctx, actor, projectID, input.Path, input.Ignore)
		}
	default:
		return nil, errors.New("invalid params")
	}
	if err != nil {
		return nil, err
	}
	encoded, err := boundedMarshal(value)
	if err != nil {
		return nil, domain.NewError(domain.ErrorResourceExhausted, err)
	}
	structured := value
	if _, ok := value.(map[string]any); !ok {
		structured = map[string]any{"result": value}
	}
	return map[string]any{"content": []map[string]string{{"type": "text", "text": string(encoded)}}, "structuredContent": structured, "isError": false}, nil
}

func resources() []map[string]string {
	return []map[string]string{
		{"uri": "ogm://project/profile", "name": "Project profile", "mimeType": "application/json"},
		{"uri": "ogm://project/memories/recent?limit=20", "name": "Recent memories", "mimeType": "application/json"},
	}
}

func resourceTemplates() []map[string]string {
	return []map[string]string{
		{"uriTemplate": "ogm://project/memories/{memory_id}", "name": "Memory detail", "mimeType": "application/json"},
		{"uriTemplate": "ogm://project/entities/{entity_id}", "name": "Entity detail", "mimeType": "application/json"},
	}
}

func (s *Server) readResource(ctx context.Context, actor application.Principal, projectID string, raw json.RawMessage) (any, error) {
	var input struct {
		URI string `json:"uri"`
	}
	if err := decodeStrict(raw, &input); err != nil {
		return nil, err
	}
	parsed, err := parseResourceURI(input.URI)
	if err != nil {
		return nil, err
	}
	path := strings.Trim(parsed.Path, "/")
	query := parsed.Query()
	if query.Encode() != parsed.RawQuery || len(query) > 1 {
		return nil, errors.New("invalid params")
	}
	var value any
	switch {
	case path == "profile":
		if parsed.RawQuery != "" {
			return nil, errors.New("invalid params")
		}
		value, err = s.services.Memory.ProjectProfile(ctx, actor, projectID)
	case path == "memories/recent":
		if values := query["limit"]; len(values) > 1 {
			return nil, errors.New("invalid params")
		}
		var limit int
		limit, err = parseLimit(parsed.Query().Get("limit"), 50)
		if err == nil {
			value, err = s.services.Memory.Recent(ctx, actor, projectID, limit)
		}
	case strings.HasPrefix(path, "memories/"):
		id := strings.TrimPrefix(path, "memories/")
		if parsed.RawQuery != "" || strings.Contains(id, "/") || !domain.ValidID(id) {
			return nil, errors.New("invalid params")
		}
		value, err = s.services.Memory.Detail(ctx, actor, projectID, id, false)
	case strings.HasPrefix(path, "entities/"):
		id := strings.TrimPrefix(path, "entities/")
		if parsed.RawQuery != "" || strings.Contains(id, "/") || !domain.ValidID(id) {
			return nil, errors.New("invalid params")
		}
		value, err = s.services.Memory.EntityDetail(ctx, actor, projectID, id)
	default:
		return nil, domain.NewError(domain.ErrorNotFound, errors.New("resource not found"))
	}
	if err != nil {
		return nil, err
	}
	return resourceContent(input.URI, value)
}
