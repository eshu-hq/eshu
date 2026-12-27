// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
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
	ExtractorSCIP       = "scip"
)

// Edge kind constants represent structural relationships stored in localgraph.
const (
	EdgeKindCalls      = "CALLS"
	EdgeKindImports    = "IMPORTS"
	EdgeKindInherits   = "INHERITS"
	EdgeKindReferences = "REFERENCES"
)

// ResolutionMethod values form the closed ADR #2222 provenance set permitted
// in localgraph. Heuristic resolution emits only same_file, import_binding,
// scope_unique_name, or repo_unique_name; exact SCIP ingestion emits scip.
// Ambiguous calls emit no edge; never emit declared or unspecified.
const (
	ResolutionSameFile        = "same_file"
	ResolutionImportBinding   = "import_binding"
	ResolutionScopeUniqueName = "scope_unique_name"
	ResolutionRepoUniqueName  = "repo_unique_name"
	ResolutionSCIP            = "scip"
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
