// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package write

import "context"

// Operation identifies the supported source-local Cypher write type.
type Operation string

const (
	// DefaultBatchSize is the default UNWIND batch size for source-local writes.
	DefaultBatchSize = 500
	// OperationUpsertNode writes or refreshes one source-local node.
	OperationUpsertNode Operation = "upsert_node"
	// OperationDeleteNode removes one source-local node tombstoned by the source.
	OperationDeleteNode Operation = "delete_node"
	// OperationCanonicalUpsert upserts one canonical graph node or edge.
	OperationCanonicalUpsert Operation = "canonical_upsert"
	// OperationCanonicalRetract retracts one canonical graph node or edge.
	OperationCanonicalRetract Operation = "canonical_retract"
	// OperationCanonicalProbe probes whether a canonical read would match.
	OperationCanonicalProbe Operation = "canonical_probe"
	// OperationCanonicalCountProbe counts canonical rows without mutating the graph.
	OperationCanonicalCountProbe Operation = "canonical_count_probe"
)

// Statement captures one executable Cypher statement.
type Statement struct {
	Operation  Operation
	Cypher     string
	Parameters map[string]any
	Drain      bool
	DrainVar   string
}

// Plan is the deterministic source-local write plan for one materialization.
type Plan struct {
	ScopeID      string
	GenerationID string
	Statements   []Statement
}

// Executor executes one Cypher statement.
type Executor interface {
	Execute(context.Context, Statement) error
}

// GroupExecutor executes multiple Cypher statements in a single atomic transaction.
type GroupExecutor interface {
	ExecuteGroup(ctx context.Context, stmts []Statement) error
}

// PhaseGroupExecutor executes a bounded batch of statements for one canonical write phase.
type PhaseGroupExecutor interface {
	ExecutePhaseGroup(ctx context.Context, stmts []Statement) error
}

// ProbeExecutor answers whether a read-only statement would match at least one row.
type ProbeExecutor interface {
	ExecuteProbe(ctx context.Context, stmt Statement) (bool, error)
}
