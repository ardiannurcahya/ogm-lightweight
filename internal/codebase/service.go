package codebase

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/application"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
	storesqlite "github.com/ardiannurcahya/ogm-lightweight/internal/infrastructure/sqlite"
)

// Service coordinates codebase indexing, symbol discovery, and graph exploration.
type Service struct {
	db       *storesqlite.Database
	graph    *application.Graph
	memory   *application.Memory
	security *application.Security
	now      func() time.Time
	mu       sync.RWMutex
	lastSync map[string]time.Time
}

// NewService creates a new codebase service.
func NewService(db *storesqlite.Database, graph *application.Graph, memory *application.Memory, security *application.Security) *Service {
	return &Service{
		db:       db,
		graph:    graph,
		memory:   memory,
		security: security,
		now:      time.Now,
		lastSync: make(map[string]time.Time),
	}
}

// IndexDirectory scans and stores codebase entities and relations for a project.
func (s *Service) IndexDirectory(ctx context.Context, actor application.Principal, projectID, rootDir string, ignorePatterns []string) (domain.IndexStats, error) {
	if _, err := s.security.AuthorizeProject(ctx, actor, projectID, domain.ActionWrite); err != nil {
		return domain.IndexStats{}, err
	}

	start := s.now()
	scannedFiles, err := ScanDirectory(rootDir, ignorePatterns)
	if err != nil {
		return domain.IndexStats{}, err
	}

	stats := domain.IndexStats{
		ProjectID:    projectID,
		FilesScanned: len(scannedFiles),
	}

	repoName := filepath.Base(filepath.Clean(rootDir))
	if repoName == "." || repoName == "/" || repoName == "" {
		repoName = "default"
	}
	repoKey := domain.CanonicalEntityKey("repository", repoName, "", "", "")

	// 1. Ensure repository entity exists
	repoEntity := domain.Entity{
		ProjectID:    projectID,
		Type:         "repository",
		CanonicalKey: repoKey,
		DisplayName:  repoName,
		Attributes:   json.RawMessage(`{"root_dir":"` + filepath.ToSlash(rootDir) + `"}`),
		Status:       "active",
		ValidFrom:    start.UTC(),
		CreatedAt:    start.UTC(),
	}
	if _, err := s.graph.UpsertEntity(ctx, actor, repoEntity); err != nil {
		return stats, err
	}

	// 2. Parse and index each file
	symbolMap := make(map[string]domain.Entity) // key -> entity
	var allCalls []struct {
		callerKey string
		calleeRaw string
	}

	for _, file := range scannedFiles {
		fileKey := domain.CanonicalEntityKey("file", file.RelativePath, repoName, "", "")
		fileAttr, _ := json.Marshal(map[string]any{
			"language": file.Language,
			"hash":     file.Hash,
			"size":     file.Size,
			"mod_time": file.ModTime.Format(time.RFC3339),
		})

		fileEntity := domain.Entity{
			ProjectID:    projectID,
			Type:         "file",
			CanonicalKey: fileKey,
			DisplayName:  file.RelativePath,
			Attributes:   fileAttr,
			Status:       "active",
			ValidFrom:    start.UTC(),
			CreatedAt:    start.UTC(),
		}
		storedFile, err := s.graph.UpsertEntity(ctx, actor, fileEntity)
		if err != nil {
			continue
		}
		stats.FilesIndexed++

		// Repository contains file relation
		_, _ = s.graph.CreateRelation(ctx, actor, domain.Relation{
			ProjectID:      projectID,
			SourceEntityID: repoEntity.ID,
			TargetEntityID: storedFile.ID,
			Predicate:      "contains",
			Status:         "active",
			Confidence:     1.0,
			ValidFrom:      start.UTC(),
			CreatedAt:      start.UTC(),
		}, nil)
		stats.EdgesCount++

		// Extract symbols for supported languages (Go, TypeScript, JavaScript, Python)
		parsed, err := ParseSourceFile(file.RelativePath, file.AbsolutePath, file.Language)
		if err == nil && parsed != nil {
			for _, sym := range parsed.Symbols {
				symName := sym.Name
				if sym.Receiver != "" && !strings.Contains(symName, ".") {
					symName = sym.Receiver + "." + sym.Name
				}
				symKey := domain.CanonicalEntityKey("symbol", symName, repoName, file.RelativePath, "")
				symAttr, _ := json.Marshal(sym)

				symEntity := domain.Entity{
					ProjectID:    projectID,
					Type:         "symbol",
					CanonicalKey: symKey,
					DisplayName:  symName,
					Attributes:   symAttr,
					Status:       "active",
					ValidFrom:    start.UTC(),
					CreatedAt:    start.UTC(),
				}
				storedSym, err := s.graph.UpsertEntity(ctx, actor, symEntity)
				if err != nil {
					continue
				}
				stats.SymbolsCount++
				symbolMap[symKey] = storedSym

				// File defines symbol relation
				_, _ = s.graph.CreateRelation(ctx, actor, domain.Relation{
					ProjectID:      projectID,
					SourceEntityID: storedFile.ID,
					TargetEntityID: storedSym.ID,
					Predicate:      "defines",
					Status:         "active",
					Confidence:     1.0,
					ValidFrom:      start.UTC(),
					CreatedAt:      start.UTC(),
				}, nil)
				stats.EdgesCount++

				// Record calls for secondary linking
				for _, callee := range sym.Calls {
					allCalls = append(allCalls, struct {
						callerKey string
						calleeRaw string
					}{callerKey: symKey, calleeRaw: callee})
				}
			}
		}
	}

	// 3. Link call relations where callee matches known symbols
	for _, call := range allCalls {
		callerEntity, ok := symbolMap[call.callerKey]
		if !ok {
			continue
		}

		for calleeKey, calleeEntity := range symbolMap {
			if strings.HasSuffix(calleeKey, ":"+call.calleeRaw) || strings.HasSuffix(calleeKey, "."+call.calleeRaw) {
				if callerEntity.ID != calleeEntity.ID {
					_, _ = s.graph.CreateRelation(ctx, actor, domain.Relation{
						ProjectID:      projectID,
						SourceEntityID: callerEntity.ID,
						TargetEntityID: calleeEntity.ID,
						Predicate:      "calls",
						Status:         "active",
						Confidence:     0.9,
						ValidFrom:      start.UTC(),
						CreatedAt:      start.UTC(),
					}, nil)
					stats.EdgesCount++
				}
			}
		}
	}

	stats.Duration = s.now().Sub(start)
	s.mu.Lock()
	s.lastSync[projectID] = s.now()
	s.mu.Unlock()

	return stats, nil
}

// FindSymbol searches symbols across the codebase graph.
func (s *Service) FindSymbol(ctx context.Context, actor application.Principal, projectID, query, kind, fileFilter string) ([]domain.CodeSymbol, error) {
	if _, err := s.security.AuthorizeProject(ctx, actor, projectID, domain.ActionRead); err != nil {
		return nil, err
	}

	query = strings.TrimSpace(query)
	var symbols []domain.CodeSymbol

	err := s.db.WithinTx(ctx, func(tx *sql.Tx) error {
		sqlQuery := `SELECT canonical_key, display_name, attributes_json FROM entities WHERE project_id = ? AND type = 'symbol' AND status = 'active'`
		var args []any
		args = append(args, projectID)

		if query != "" {
			sqlQuery += ` AND (display_name LIKE ? OR normalized_key LIKE ? OR canonical_key LIKE ?)`
			pattern := "%" + query + "%"
			args = append(args, pattern, pattern, pattern)
		}
		if fileFilter != "" {
			sqlQuery += ` AND canonical_key LIKE ?`
			args = append(args, "%"+fileFilter+"%")
		}
		sqlQuery += ` ORDER BY display_name LIMIT 100`

		rows, err := tx.QueryContext(ctx, sqlQuery, args...)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var canonicalKey, displayName, attributes string
			if err := rows.Scan(&canonicalKey, &displayName, &attributes); err != nil {
				return err
			}
			var sym domain.CodeSymbol
			if err := json.Unmarshal([]byte(attributes), &sym); err == nil {
				if kind == "" || strings.EqualFold(string(sym.Kind), kind) {
					symbols = append(symbols, sym)
				}
			}
		}
		return rows.Err()
	})
	return symbols, err
}

// GetCallGraph retrieves callers and callees for a given symbol up to depth.
func (s *Service) GetCallGraph(ctx context.Context, actor application.Principal, projectID, symbolKey string, direction string, depth int) (*domain.CallGraphNode, error) {
	if _, err := s.security.AuthorizeProject(ctx, actor, projectID, domain.ActionRead); err != nil {
		return nil, err
	}

	symbols, err := s.FindSymbol(ctx, actor, projectID, symbolKey, "", "")
	if err != nil || len(symbols) == 0 {
		return nil, domain.NewError(domain.ErrorNotFound, errors.New("symbol not found"))
	}
	target := symbols[0]

	node := &domain.CallGraphNode{
		SymbolKey:   symbolKey,
		DisplayName: target.Name,
		Kind:        string(target.Kind),
		File:        target.File,
		Line:        target.StartLine,
		Signature:   target.Signature,
		Callees:     target.Calls,
	}

	// Query callers from graph_relations
	_ = s.db.WithinTx(ctx, func(tx *sql.Tx) error {
		callerRows, err := tx.QueryContext(ctx, `SELECT DISTINCT src.display_name FROM graph_relations r
JOIN entities src ON src.project_id = r.project_id AND src.id = r.source_entity_id
JOIN entities tgt ON tgt.project_id = r.project_id AND tgt.id = r.target_entity_id
WHERE r.project_id = ? AND r.predicate = 'calls' AND r.status = 'active'
  AND (tgt.display_name = ? OR tgt.canonical_key LIKE ?)`, projectID, target.Name, "%"+target.Name)
		if err != nil {
			return err
		}
		defer callerRows.Close()

		for callerRows.Next() {
			var callerName string
			if err := callerRows.Scan(&callerName); err == nil {
				if callerName != target.Name {
					node.Callers = append(node.Callers, callerName)
				}
			}
		}
		return nil
	})

	return node, nil
}

// GetImpactAnalysis performs blast-radius analysis and surfaces linked memories.
func (s *Service) GetImpactAnalysis(ctx context.Context, actor application.Principal, projectID, symbolKey string) (*domain.ImpactAnalysisResult, error) {
	if _, err := s.security.AuthorizeProject(ctx, actor, projectID, domain.ActionRead); err != nil {
		return nil, err
	}

	callGraph, err := s.GetCallGraph(ctx, actor, projectID, symbolKey, "both", 2)
	if err != nil {
		return nil, err
	}

	result := &domain.ImpactAnalysisResult{
		TargetSymbol:  callGraph.DisplayName,
		TargetFile:    callGraph.File,
		DirectCallers: callGraph.Callers,
		IndirectFlow:  callGraph.Callees,
		AffectedFiles: []string{callGraph.File},
	}

	// Query past memories linked to this symbol or file
	memories, err := s.graph.Recall(ctx, actor, domain.RecallQuery{
		ProjectID: projectID,
		Text:      callGraph.DisplayName,
		Limit:     10,
	})
	if err == nil {
		for _, m := range memories {
			result.LinkedMemories = append(result.LinkedMemories, domain.MemoryCapsuleSummary{
				MemoryID:   m.MemoryID,
				Type:       m.Type,
				Summary:    m.Summary,
				Confidence: m.Confidence,
				Status:     m.Status,
			})
		}
	}

	return result, nil
}

// GetFileSummary returns a high-density summary of a file's structure.
func (s *Service) GetFileSummary(ctx context.Context, actor application.Principal, projectID, filePath string) (*domain.FileSummaryCapsule, error) {
	if _, err := s.security.AuthorizeProject(ctx, actor, projectID, domain.ActionRead); err != nil {
		return nil, err
	}

	symbols, err := s.FindSymbol(ctx, actor, projectID, "", "", filePath)
	if err != nil {
		return nil, err
	}

	summary := &domain.FileSummaryCapsule{
		File:     filePath,
		Language: "go",
		Symbols:  symbols,
	}

	if len(symbols) > 0 {
		summary.Package = symbols[0].Package
	}

	_ = s.db.WithinTx(ctx, func(tx *sql.Tx) error {
		var attributes string
		if err := tx.QueryRowContext(ctx, `SELECT attributes_json FROM entities WHERE project_id = ? AND type = 'file' AND (display_name = ? OR canonical_key LIKE ?) AND status = 'active'`, projectID, filePath, "%"+filePath+"%").Scan(&attributes); err == nil {
			var attrMap map[string]any
			if json.Unmarshal([]byte(attributes), &attrMap) == nil {
				if l, ok := attrMap["loc"].(float64); ok {
					summary.LOC = int(l)
				}
				if h, ok := attrMap["hash"].(string); ok {
					summary.Hash = h
				}
			}
		}
		return nil
	})

	return summary, nil
}
