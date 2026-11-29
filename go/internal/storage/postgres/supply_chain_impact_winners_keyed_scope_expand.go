// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// defaultWinnersChunkMaxScopeRows is the per-tick scope-expansion budget
// (#11836): a keyed tick stops admitting new scope pairs once the pairs it
// expanded hold this many supports rows.
const defaultWinnersChunkMaxScopeRows = 50000

// createWinnersKeyedScopeIdentsSQL creates the empty scope expansion the
// per-pair inserts fill.
const createWinnersKeyedScopeIdentsSQL = `
CREATE TEMP TABLE winners_keyed_scope_idents (
    scope_id text, generation_id text,
    package_id text, repository_id text, subject_digest text, c0 text, advisory_id text
) ON COMMIT DROP
`

// selectWinnersKeyedScopePairsSQL lists the admitted window's scope pairs
// oldest first by (captured_at, seq).
const selectWinnersKeyedScopePairsSQL = `
SELECT scope_id, generation_id
FROM ` + winnersKeyedConsumedTable + `
WHERE kind = 'scope'
GROUP BY scope_id, generation_id
ORDER BY MIN(captured_at), MIN(seq), scope_id, generation_id
`

// winnersKeyedScopePairIdentsSelectSQL reads one scope pair's identifiers
// from the supports plain identifier columns.
const winnersKeyedScopePairIdentsSelectSQL = `
SELECT fact.scope_id, fact.generation_id,
       fact.package_id, fact.repository_id, fact.subject_digest,
       COALESCE(NULLIF(fact.cve_id, ''), NULLIF(fact.advisory_id, ''), ''),
       fact.advisory_id
FROM ` + winnersSupportsTable + ` AS fact
WHERE fact.scope_id = $1 AND fact.generation_id = $2
`

// insertWinnersKeyedScopePairIdentsSQL expands one scope pair.
const insertWinnersKeyedScopePairIdentsSQL = `INSERT INTO ` + winnersKeyedScopeIdentsTable + winnersKeyedScopePairIdentsSelectSQL

// deleteWinnersKeyedDeferredScopeRowsSQL removes the deferred pairs' scope
// rows from the admitted window.
const deleteWinnersKeyedDeferredScopeRowsSQL = `
DELETE FROM ` + winnersKeyedConsumedTable + ` AS c
USING unnest($1::text[], $2::text[]) AS deferred(scope_id, generation_id)
WHERE c.kind = 'scope'
  AND c.scope_id = deferred.scope_id
  AND c.generation_id = deferred.generation_id
`

// winnersScopeExpansion is what one tick's scope expansion did.
type winnersScopeExpansion struct {
	pairsExpanded int64
	pairsEmpty    int64
	pairsDeferred int64
	rowsExpanded  int64
}

// buildWinnersKeyedIdentsPhase runs the build_idents statements of a keyed
// tick.
func buildWinnersKeyedIdentsPhase(ctx context.Context, tx db.Transaction, scopeRows int64) (winnersScopeExpansion, error) {
	_ = scopeRows
	for _, stmt := range winnersKeyedBuildIdentsStmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return winnersScopeExpansion{}, fmt.Errorf("build supply chain impact winners keyed identifiers: %w", err)
		}
	}
	return winnersScopeExpansion{}, nil
}
