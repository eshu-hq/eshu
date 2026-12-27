// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"errors"
	"time"
)

// SchemaVersion is stored in PRAGMA user_version. Any mismatch fails closed
// and triggers a clean rebuild of the rebuildable SQLite cache.
const SchemaVersion = 1

// Extractor constants identify how facts for a file or symbol were produced.
const (
	ExtractorGoAST      = "go_ast"
	ExtractorTreeSitter = "tree_sitter"
	ExtractorLexical    = "lexical"
)

// Edge kind constants represent structural relationships stored in localgraph.
const (
	EdgeKindCalls      = "CALLS"
	EdgeKindImports    = "IMPORTS"
	EdgeKindInherits   = "INHERITS"
	EdgeKindReferences = "REFERENCES"
)

// ResolutionMethod values form the closed ADR #2222 provenance set permitted
// in localgraph. Ambiguous calls emit no edge; never emit scip, declared, or
// unspecified.
const (
	ResolutionSameFile        = "same_file"
	ResolutionImportBinding   = "import_binding"
	ResolutionScopeUniqueName = "scope_unique_name"
	ResolutionRepoUniqueName  = "repo_unique_name"
)

// Typed sentinel errors surfaced by localgraph (always wrapped with %w).
var (
	ErrStoreBusy             = errors.New("localgraph store busy")
	ErrUnsupportedFilesystem = errors.New("localgraph WAL unsupported on network filesystem")
	ErrSchemaMismatch        = errors.New("localgraph schema version mismatch")
	ErrNotIndexed            = errors.New("localgraph worktree not indexed")
)

// WorktreeIdentity identifies one git worktree (or standalone directory) and
// its isolated SQLite cache path under ${ESHU_HOME}/local/codegraph/.
type WorktreeIdentity struct {
	CommonDir    string `json:"common_dir"`
	WorktreeRoot string `json:"worktree_root"`
	CommonDirID  string `json:"common_dir_id"`
	WorktreeID   string `json:"worktree_id"`
	DBPath       string `json:"db_path"`
}

// LineRange is a 1-based inclusive source line interval.
type LineRange struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// IndexOptions configures one incremental or full indexing pass.
type IndexOptions struct {
	WorktreeRoot string
	Full         bool
	Workers      int
	MaxFileBytes int64
}

// IndexStats summarizes the work performed by one IndexWorktree pass.
type IndexStats struct {
	WorktreeID    string        `json:"worktree_id"`
	HeadSHA       string        `json:"head_sha,omitempty"`
	FilesScanned  int           `json:"files_scanned"`
	FilesIndexed  int           `json:"files_indexed"`
	FilesSkipped  int           `json:"files_skipped"`
	FilesDeleted  int           `json:"files_deleted"`
	NodesTotal    int           `json:"nodes_total"`
	EdgesTotal    int           `json:"edges_total"`
	AffectedFiles int           `json:"affected_files"`
	Duration      time.Duration `json:"duration_ns"`
	DurationMS    int64         `json:"duration_ms"`
	FullRebuild   bool          `json:"full_rebuild"`
}

// SymbolRecord represents one indexed code symbol node.
type SymbolRecord struct {
	UID         string `json:"uid"`
	Path        string `json:"path"`
	Name        string `json:"name"`
	Qualified   string `json:"qualified"`
	Kind        string `json:"kind"`
	Language    string `json:"language"`
	Extractor   string `json:"extractor"`
	Exported    bool   `json:"exported"`
	IsTest      bool   `json:"is_test"`
	StartLine   int    `json:"start_line"`
	EndLine     int    `json:"end_line"`
	Signature   string `json:"signature,omitempty"`
	Receiver    string `json:"receiver,omitempty"`
	ModulePath  string `json:"module_path,omitempty"`
	ContentHash string `json:"content_hash,omitempty"`
}

// SymbolQuery specifies filters for FindSymbols.
type SymbolQuery struct {
	Symbol      string
	MatchMode   string // "exact" (default) or "fuzzy"
	EntityTypes []string
	Language    string
	Limit       int
	Offset      int
}

// TraversalHit is one caller or callee discovered by a bounded recursive CTE.
type TraversalHit struct {
	Symbol           SymbolRecord `json:"symbol"`
	Depth            int          `json:"depth"`
	ResolutionMethod string       `json:"resolution_method"`
	CallLine         int          `json:"call_line,omitempty"`
}

// CallChain is one bounded call path from start to end symbol.
type CallChain struct {
	Depth             int            `json:"depth"`
	Nodes             []SymbolRecord `json:"nodes"`
	ResolutionMethods []string       `json:"resolution_methods"`
}

// DeadCodeQuery specifies filters for FindDeadCode.
type DeadCodeQuery struct {
	ExcludeDecoratedWith []string
	Limit                int
	Offset               int
}

// HubRecord describes a high fan-in symbol for get_repo_map.
type HubRecord struct {
	Symbol   SymbolRecord `json:"symbol"`
	InDegree int          `json:"in_degree"`
	OutCount int          `json:"out_degree"`
}

// ModuleCluster describes one cohesive directory/module summary for get_repo_map.
type ModuleCluster struct {
	ModulePath   string   `json:"module_path"`
	FileCount    int      `json:"file_count"`
	SymbolCount  int      `json:"symbol_count"`
	Languages    []string `json:"languages"`
	TopSymbols   []string `json:"top_symbols"`
	ImportsOut   []string `json:"imports_out,omitempty"`
	IncomingRefs int      `json:"incoming_refs"`
}

// FreshnessReport reports whether the SQLite index matches the working tree.
type FreshnessReport struct {
	State          string `json:"state"` // "fresh", "stale", "unavailable"
	IndexedHeadSHA string `json:"indexed_head_sha,omitempty"`
	CurrentHeadSHA string `json:"current_head_sha,omitempty"`
	ChangedFiles   int    `json:"changed_files"`
	DeletedFiles   int    `json:"deleted_files"`
	Reason         string `json:"reason,omitempty"`
}

// StoreMetrics holds operator telemetry counters for a Store instance.
type StoreMetrics struct {
	IndexRuns       int64 `json:"index_runs"`
	FilesIndexed    int64 `json:"files_indexed"`
	FilesSkipped    int64 `json:"files_skipped"`
	FilesDeleted    int64 `json:"files_deleted"`
	BusyRetries     int64 `json:"busy_retries"`
	LastIndexMS     int64 `json:"last_index_ms"`
	GoASTFiles      int64 `json:"go_ast_files"`
	TreeSitterFiles int64 `json:"tree_sitter_files"`
	LexicalFiles    int64 `json:"lexical_files"`
}

// IndexStatus summarizes the current persisted state of a localgraph Store.
type IndexStatus struct {
	Store         string       `json:"store"` // always "sqlite"
	SchemaVersion int          `json:"schema_version"`
	WorktreeID    string       `json:"worktree_id"`
	WorktreeRoot  string       `json:"worktree_root"`
	HeadSHA       string       `json:"head_sha,omitempty"`
	IndexedAt     string       `json:"indexed_at,omitempty"`
	FileCount     int          `json:"file_count"`
	NodeCount     int          `json:"node_count"`
	EdgeCount     int          `json:"edge_count"`
	Languages     []string     `json:"languages,omitempty"`
	Extractors    []string     `json:"extractors,omitempty"`
	Metrics       StoreMetrics `json:"metrics"`
}

// Reader defines the read-only query seam consumed by go/internal/localgraphquery.
// *Store implements Reader.
type Reader interface {
	WorktreeRoot() string
	CheckFreshness(ctx context.Context, worktreeRoot string) (FreshnessReport, error)
	FindSymbols(ctx context.Context, req SymbolQuery) ([]SymbolRecord, int, error)
	SymbolsByFileRanges(ctx context.Context, relPath string, ranges []LineRange) ([]SymbolRecord, error)
	GetCallers(ctx context.Context, uid string, maxDepth, limit, offset int) ([]TraversalHit, int, error)
	GetCallees(ctx context.Context, uid string, maxDepth, limit, offset int) ([]TraversalHit, int, error)
	FindCallChains(ctx context.Context, startUID, endUID string, maxDepth, limit, offset int) ([]CallChain, int, error)
	FindDeadCode(ctx context.Context, req DeadCodeQuery) ([]SymbolRecord, int, error)
	TopHubs(ctx context.Context, limit int) ([]HubRecord, error)
	ModuleClusters(ctx context.Context, limit int) ([]ModuleCluster, error)
	Status(ctx context.Context) (IndexStatus, error)
}
