// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

const (
	eshuSearchVectorPendingDefaultLimit = 100
	eshuSearchVectorPendingMaxLimit     = 1000
)

// EshuSearchVectorPendingRequest bounds pending vector build discovery.
type EshuSearchVectorPendingRequest struct {
	ProviderProfileID  string
	SourceClass        string
	EmbeddingModelID   string
	VectorIndexVersion string
	Limit              int
}

// EshuSearchVectorPendingScope identifies one active scope that needs
// vector rows for its curated search documents. ProjectionRevision carries the
// document-projection revision observed by the versioned scope-state store
// (#4233) so the build runner can finalize vector readiness with a
// revision/fence CAS.
type EshuSearchVectorPendingScope struct {
	ScopeID            string
	GenerationID       string
	RepoID             string
	ProjectionRevision int64
	DocumentCursor     string
}
