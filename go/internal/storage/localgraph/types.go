// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"errors"
	"time"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/exactdeadcode"
)

// SchemaVersion is stored in PRAGMA user_version. Any mismatch fails closed
// and triggers a clean rebuild of the rebuildable SQLite cache. Version 2
// adds the normalized file_exactness, exactness_blockers, and symbol_roots
// tables owned by files via ON DELETE CASCADE.
const SchemaVersion = 2

// Extractor constants identify how facts for a file or symbol were produced.
const (
	ExtractorGoAST      = "go_ast"
	ExtractorTreeSitter = "tree_sitter"
	ExtractorLexical    = "lexical"
	ExtractorSCIP       = "scip"
)

// Edge kind constants represent structural relationships stored in localgraph.
// EdgeKindImplements is emitted exclusively by Store.AnalyzeGo
// (resolution_method compiler_go); heuristic and SCIP paths never emit it.
const (
	EdgeKindCalls      = "CALLS"
	EdgeKindImports    = "IMPORTS"
	EdgeKindInherits   = "INHERITS"
	EdgeKindReferences = "REFERENCES"
	EdgeKindImplements = "IMPLEMENTS"
)

// ResolutionMethod values form the closed ADR #2222 provenance set permitted
// in localgraph. Heuristic resolution emits only same_file, import_binding,
// scope_unique_name, or repo_unique_name; exact SCIP ingestion emits scip;
// compiler-exact Go analysis (Store.AnalyzeGo) emits compiler_go.
// Write precedence is scip > compiler_go > heuristic.
// Ambiguous calls emit no edge; never emit declared or unspecified.
const (
	ResolutionSameFile        = "same_file"
	ResolutionImportBinding   = "import_binding"
	ResolutionScopeUniqueName = "scope_unique_name"
	ResolutionRepoUniqueName  = "repo_unique_name"
	ResolutionSCIP            = "scip"
	// ResolutionCompilerGo tags edges committed by Store.AnalyzeGo from
	// go/types + combined SSA/RTA + workspace-only interface dispatch. It is a
	// localgraph-only extension of the ADR #2222 set (Arbiter Fork 1) and is
	// never emitted by hosted reducer, cypher storage, or query paths.
	ResolutionCompilerGo = "compiler_go"
)

// Typed sentinel errors surfaced by localgraph (always wrapped with %w).
var (
	ErrStoreBusy             = errors.New("localgraph store busy")
	ErrUnsupportedFilesystem = errors.New("localgraph WAL unsupported on network filesystem")
	ErrSchemaMismatch        = errors.New("localgraph schema version mismatch")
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

// DefaultGoAnalyzeTimeout bounds opt-in AnalyzeGo calls so a large or stalled
// Go module cannot hang local indexing or CLI commands indefinitely.
const DefaultGoAnalyzeTimeout = 2 * time.Minute

// IndexOptions configures one incremental or full indexing pass.
type IndexOptions struct {
	WorktreeRoot string
	Full         bool
	Workers      int
	MaxFileBytes int64
	// GoTypeCheck runs Store.AnalyzeGo (with tests included) after a
	// successful index commit when true. It defaults to false (Arbiter
	// Fork 5b); Go module or type-check failures never fail indexing.
	GoTypeCheck bool
	// GoTypeCheckTimeout overrides DefaultGoAnalyzeTimeout when > 0.
	GoTypeCheckTimeout time.Duration
}

// UnsupportedFileSummary summarizes discovered source/config files whose
// language is not yet indexed by localgraph.
type UnsupportedFileSummary struct {
	Total       int            `json:"total"`
	ByExtension map[string]int `json:"by_extension"`
}

// SkippedFileBlocker describes one supported source file skipped during
// indexing due to size cap or stat/hash error.
type SkippedFileBlocker struct {
	Path        string `json:"path"`
	BlockerKind string `json:"blocker_kind"`
	Detail      string `json:"detail"`
}

// IndexStats summarizes the work performed by one IndexWorktree pass.
type IndexStats struct {
	WorktreeID             string         `json:"worktree_id"`
	HeadSHA                string         `json:"head_sha,omitempty"`
	FilesScanned           int            `json:"files_scanned"`
	FilesIndexed           int            `json:"files_indexed"`
	FilesSkipped           int            `json:"files_skipped"`
	FilesUnchanged         int            `json:"files_unchanged,omitempty"`
	FilesIgnored           int            `json:"files_ignored,omitempty"`
	UnsupportedFiles       int            `json:"unsupported_files,omitempty"`
	UnsupportedByExtension map[string]int `json:"unsupported_by_extension,omitempty"`
	FilesDeleted           int            `json:"files_deleted"`
	NodesTotal             int            `json:"nodes_total"`
	EdgesTotal             int            `json:"edges_total"`
	AffectedFiles          int            `json:"affected_files"`
	Duration               time.Duration  `json:"duration_ns"`
	DurationMS             int64          `json:"duration_ms"`
	FullRebuild            bool           `json:"full_rebuild"`
	// GoTypeCheck holds AnalyzeGo stats when IndexOptions.GoTypeCheck
	// was true and the analysis commit succeeded; otherwise nil.
	GoTypeCheck *GoAnalyzeStats `json:"go_typecheck,omitempty"`
}

// GoAnalyzeOptions configures one Store.AnalyzeGo compiler-exact pass.
type GoAnalyzeOptions struct {
	WorktreeRoot string
	Patterns     []string
	// IncludeTests requests _test.go type-checking. Tests are included
	// by default (dead-code attribution needs test callers), so the
	// zero value still includes tests unless ExcludeTests is true.
	IncludeTests bool
	ExcludeTests bool
	Timeout      time.Duration
}

// GoAnalyzeStats summarizes one Store.AnalyzeGo pass after its commit.
type GoAnalyzeStats struct {
	ModulesFound       int      `json:"modules_found"`
	PackagesLoaded     int      `json:"packages_loaded"`
	PackagesFailed     int      `json:"packages_failed"`
	TimedOutModules    int      `json:"timed_out_modules,omitempty"`
	RTASkippedUnseeded int      `json:"rta_skipped_unseeded,omitempty"`
	CoveredFiles       int      `json:"covered_files"`
	SCIPPreservedFiles int      `json:"scip_preserved_files"`
	EdgesWritten       int      `json:"edges_written"`
	CallsWritten       int      `json:"calls_written"`
	ReferencesWritten  int      `json:"references_written"`
	ImplementsWritten  int      `json:"implements_written"`
	BlockersDetected   int      `json:"blockers_detected"`
	RootsDetected      int      `json:"roots_detected"`
	GeneratedFiles     int      `json:"generated_files"`
	DurationMS         int64    `json:"duration_ms"`
	ModuleErrors       []string `json:"module_errors,omitempty"`
}

// DeadCodeOptions configures one Store.EvaluateDeadCode pass.
type DeadCodeOptions struct {
	WorktreeRoot string
	Options      exactdeadcode.Options
}
