// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package semantic

import "context"

// EntityRow holds one canonical semantic-entity materialization row.
type EntityRow struct {
	RepoID       string
	EntityID     string
	EntityType   string
	EntityName   string
	FilePath     string
	RelativePath string
	Language     string
	StartLine    int
	EndLine      int
	Metadata     map[string]any
}

// EntityWrite captures one canonical semantic-entity write request.
type EntityWrite struct {
	RepoIDs         []string
	Rows            []EntityRow
	SkipRetract     bool
	DeltaProjection bool
	DeltaFilePaths  []string
	ScopeID         string
	GenerationID    string
}

// EntityWriteResult captures the canonical semantic-entity write outcome.
type EntityWriteResult struct {
	CanonicalWrites      int
	Groups               int
	RowsAttemptedByLabel map[string]int
	RowsMatchedByLabel   map[string]int
	UnmatchedEntityIDs   []string
}

// EntityWriter persists semantic nodes.
type EntityWriter interface {
	WriteSemanticEntities(context.Context, EntityWrite) (EntityWriteResult, error)
}
