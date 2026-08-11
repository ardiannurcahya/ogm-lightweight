package domain

import (
	"time"
)

// CodeSymbolKind represents the syntactic kind of a code symbol.
type CodeSymbolKind string

const (
	SymbolKindFunction  CodeSymbolKind = "function"
	SymbolKindMethod    CodeSymbolKind = "method"
	SymbolKindStruct    CodeSymbolKind = "struct"
	SymbolKindInterface CodeSymbolKind = "interface"
	SymbolKindType      CodeSymbolKind = "type"
	SymbolKindConst     CodeSymbolKind = "const"
	SymbolKindVar       CodeSymbolKind = "var"
)

// CodeSymbol holds extracted structural metadata for a code symbol.
type CodeSymbol struct {
	Name         string         `json:"name"`
	Kind         CodeSymbolKind `json:"kind"`
	Package      string         `json:"package"`
	Receiver     string         `json:"receiver,omitempty"`
	Signature    string         `json:"signature"`
	Doc          string         `json:"doc,omitempty"`
	File         string         `json:"file"`
	StartLine    int            `json:"start_line"`
	EndLine      int            `json:"end_line"`
	Exported     bool           `json:"exported"`
	Calls        []string       `json:"calls,omitempty"`
	References   []string       `json:"references,omitempty"`
	Dependencies []string       `json:"dependencies,omitempty"`
}

// CodeFile holds file-level metadata and extracted symbols.
type CodeFile struct {
	Path     string       `json:"path"`
	Language string       `json:"language"`
	LOC      int          `json:"loc"`
	Hash     string       `json:"hash"`
	ModTime  time.Time    `json:"mod_time"`
	Package  string       `json:"package"`
	Imports  []string     `json:"imports,omitempty"`
	Symbols  []CodeSymbol `json:"symbols,omitempty"`
}

// CallGraphNode represents a node in a symbol call hierarchy.
type CallGraphNode struct {
	SymbolKey   string   `json:"symbol_key"`
	DisplayName string   `json:"display_name"`
	Kind        string   `json:"kind"`
	File        string   `json:"file"`
	Line        int      `json:"line"`
	Signature   string   `json:"signature"`
	Callers     []string `json:"callers,omitempty"`
	Callees     []string `json:"callees,omitempty"`
}

// ImpactAnalysisResult contains the blast radius of modifying a symbol.
type ImpactAnalysisResult struct {
	TargetSymbol   string                 `json:"target_symbol"`
	TargetFile     string                 `json:"target_file"`
	DirectCallers  []string               `json:"direct_callers"`
	IndirectFlow   []string               `json:"indirect_flow"`
	AffectedFiles  []string               `json:"affected_files"`
	LinkedMemories []MemoryCapsuleSummary `json:"linked_memories,omitempty"`
}

// MemoryCapsuleSummary is a lightweight reference to a memory linked to a symbol.
type MemoryCapsuleSummary struct {
	MemoryID   string  `json:"memory_id"`
	Type       string  `json:"type"`
	Summary    string  `json:"summary"`
	Confidence float64 `json:"confidence"`
	Status     string  `json:"status"`
}

// IndexStats reports the outcome of a codebase indexing run.
type IndexStats struct {
	ProjectID    string        `json:"project_id"`
	FilesScanned int           `json:"files_scanned"`
	FilesIndexed int           `json:"files_indexed"`
	FilesSkipped int           `json:"files_skipped"`
	SymbolsCount int           `json:"symbols_count"`
	EdgesCount   int           `json:"edges_count"`
	Duration     time.Duration `json:"duration"`
}

// FileSummaryCapsule gives a high-density summary of a file's public contract.
type FileSummaryCapsule struct {
	File           string                 `json:"file"`
	Package        string                 `json:"package"`
	Language       string                 `json:"language"`
	LOC            int                    `json:"loc"`
	Hash           string                 `json:"hash"`
	Imports        []string               `json:"imports"`
	Symbols        []CodeSymbol           `json:"symbols"`
	LinkedMemories []MemoryCapsuleSummary `json:"linked_memories,omitempty"`
}
