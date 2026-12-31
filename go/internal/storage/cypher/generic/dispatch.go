// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"context"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// dispatchUpsert runs prepared upsert statements as one atomic group when the
// executor implements GroupExecutor, otherwise sequentially. Transient backend
// errors are wrapped via WrapRetryableNeo4jError so the durable reducer queue
// requeues idempotent batches instead of dead-lettering them.
func dispatchUpsert(ctx context.Context, executor sourcecypher.Executor, stmts []sourcecypher.Statement) error {
	if len(stmts) == 0 {
		return nil
	}
	if ge, ok := executor.(sourcecypher.GroupExecutor); ok {
		if err := ge.ExecuteGroup(ctx, stmts); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
		return nil
	}
	for _, stmt := range stmts {
		if err := executor.Execute(ctx, stmt); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	return nil
}

// dispatchRetract always runs retract statements sequentially through Execute,
// never ExecuteGroup, keeping each retract statement independently scoped and
// idempotent (matching CloudResourceNodeWriter, CloudResourceEdgeWriter, and
// EC2BlockDeviceKMSPostureNodeWriter).
func dispatchRetract(ctx context.Context, executor sourcecypher.Executor, stmts []sourcecypher.Statement) error {
	if len(stmts) == 0 {
		return nil
	}
	for _, stmt := range stmts {
		if err := executor.Execute(ctx, stmt); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	return nil
}

func resolveBatchSize(batchSize int) int {
	if batchSize <= 0 {
		return sourcecypher.DefaultBatchSize
	}
	return batchSize
}
