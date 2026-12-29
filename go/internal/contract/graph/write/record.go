// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package write

import "context"

// Record captures one source-local graph write candidate.
type Record struct {
	RecordID   string
	Kind       string
	Attributes map[string]string
	Deleted    bool
}

// Materialization is the source-local graph payload for one scope generation.
type Materialization struct {
	ScopeID      string
	GenerationID string
	SourceSystem string
	Records      []Record
}

// Result summarizes one source-local graph write.
type Result struct {
	ScopeID      string
	GenerationID string
	RecordCount  int
	DeletedCount int
}

// Writer is the narrow source-local graph write contract.
type Writer interface {
	Write(context.Context, Materialization) (Result, error)
}
