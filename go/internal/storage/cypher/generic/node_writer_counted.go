// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"context"
	"fmt"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// ownedNodeCountReturn ends a PreserveForeignOwner upsert with the number of
// rows whose node this writer owns once the statement has run. It reads the
// node, not the row, because the infra search-key clause ends in a WITH that
// drops row. The owner values arrive as parameters; a created node was stamped
// with them and a matched owned node already equals them, so the count equals
// the rows the guard let write. A matched node another writer owns (or one
// with no provenance) fails the comparison and is not counted.
const ownedNodeCountReturn = "\nRETURN count(CASE WHEN n.evidence_source = $owner_evidence_source AND coalesce(n.rule_pack, $owner_rule_pack) = $owner_rule_pack THEN 1 END) AS " + sourcecypher.MatchedCountColumn

// WriteNodesCounted is WriteNodes that reports how many rows the upsert
// actually wrote. With PreserveForeignOwner, a matched node owned by another
// writer is left untouched and is not counted, so the caller can tell
// submitted from written rows. The executor chain must support counted writes;
// otherwise it fails closed with sourcecypher.ErrCountedWriteUnsupported
// instead of running an unverifiable write. Without PreserveForeignOwner every
// row is written, so it runs the plain upsert and reports len(rows).
func (w *GenericNodeWriter) WriteNodesCounted(
	ctx context.Context,
	spec NodeWriteSpec,
	rows []map[string]any,
	prov Provenance,
) (int64, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	if !spec.PreserveForeignOwner {
		if err := w.WriteNodes(ctx, spec, rows, prov); err != nil {
			return 0, err
		}
		return int64(len(rows)), nil
	}
	stmts, err := w.buildNodeUpsertStatements(spec, rows, prov, true)
	if err != nil {
		return 0, err
	}
	return dispatchCountedUpsert(ctx, w.executor, stmts)
}

// dispatchCountedUpsert runs stmts through the counted-write capability,
// grouped when available, and sums the reported counts. Errors are wrapped
// retryable like dispatchUpsert; a missing capability is not.
func dispatchCountedUpsert(ctx context.Context, executor sourcecypher.Executor, stmts []sourcecypher.Statement) (int64, error) {
	if len(stmts) == 0 {
		return 0, nil
	}
	var total int64
	if cg, ok := executor.(sourcecypher.CountedWriteGroupExecutor); ok {
		counts, err := cg.ExecuteCountedWriteGroup(ctx, stmts)
		if err != nil {
			return 0, sourcecypher.WrapRetryableNeo4jError(err)
		}
		if err := sourcecypher.CountedWriteCounts(stmts, counts); err != nil {
			return 0, fmt.Errorf("generic node writer: %w", err)
		}
		for _, n := range counts {
			total += n
		}
		return total, nil
	}
	cw, ok := executor.(sourcecypher.CountedWriteExecutor)
	if !ok {
		return 0, fmt.Errorf("generic node writer: %w", sourcecypher.ErrCountedWriteUnsupported)
	}
	for _, stmt := range stmts {
		n, err := cw.ExecuteCountedWrite(ctx, stmt)
		if err != nil {
			return total, sourcecypher.WrapRetryableNeo4jError(err)
		}
		total += n
	}
	return total, nil
}
