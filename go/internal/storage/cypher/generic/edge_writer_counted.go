// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"context"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// edgeCountReturn ends a counted edge upsert with the number of rows whose
// source and target endpoints both matched and merged a relationship.
const edgeCountReturn = "\nRETURN count(rel) AS " + sourcecypher.MatchedCountColumn

// edgeTargetCountReturn ends a target-owner-fenced counted edge upsert where
// MERGE runs inside FOREACH (making rel local to FOREACH). Counting target
// still reports the exact number of rows whose source and target endpoints
// both existed, so missing endpoints defer while foreign-owned target nodes
// cleanly skip edge writes without triggering false endpoint-not-ready errors.
const edgeTargetCountReturn = "\nRETURN count(target) AS " + sourcecypher.MatchedCountColumn

// WriteEdgesCounted is WriteEdges that reports how many rows matched both
// endpoints (and merged an edge unless skipped by PreserveForeignTargetOwner).
// A row whose source or target node does not exist matches nothing and is not
// counted, so callers that require endpoint readiness can defer or fail closed
// instead of silently dropping edges. The executor chain must support counted
// writes; otherwise it fails closed with
// sourcecypher.ErrCountedWriteUnsupported.
func (w *GenericEdgeWriter) WriteEdgesCounted(
	ctx context.Context,
	spec EdgeWriteSpec,
	rows []map[string]any,
	prov Provenance,
) (int64, error) {
	stmts, err := w.buildEdgeUpsertStatements(spec, rows, prov)
	if err != nil {
		return 0, err
	}
	ret := edgeCountReturn
	if spec.PreserveForeignTargetOwner {
		ret = edgeTargetCountReturn
	}
	for i := range stmts {
		stmts[i].Cypher += ret
	}
	return dispatchCountedUpsert(ctx, w.executor, stmts)
}
