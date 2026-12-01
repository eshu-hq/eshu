// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Budgeted keyed scope expansion (#11836, round-7 ruling B). A scope row names
// a (scope, generation) pair whose membership in the active set changed, so
// every finding of the pair can have moved a winner, superseded generations
// included: a stored winner's source_count counts every active copy, so a
// copy leaving with a superseded generation still changes it. The single
// CREATE TABLE AS that expanded every admitted pair at once read about 3.0M
// supports rows on QA (heap 37%, TOAST 56%) and ran past the 120 s guard on
// every tick. The tick now expands the pairs one statement each, oldest first,
// from the supports plain identifier columns (no payload, so no TOAST read),
// and stops admitting new pairs once the pairs it expanded hold
// ChunkMaxScopeRows supports rows. The first pair is always admitted and a
// pair is never split. The pairs it did not expand leave the admitted window
// before the identifier table reads it, so their dirty-log rows stay queued
// with their seq and dirty_version, the horizon stays under them, and the tick
// reports Bounded. Without that split an unexpanded pair has no expansion rows,
// and winnersKeyedAppliedPredicate reads a pair with no unapplied identifier
// as fully applied: the drain would delete the mark unapplied.

// defaultWinnersChunkMaxScopeRows is the per-tick scope-expansion budget
// (#11836 ruling B3): a keyed tick stops admitting new scope pairs once the
// pairs it expanded hold this many supports rows. Admission stops at the
// first pair that reaches the sum, so one tick reads at most the budget plus
// its largest admitted pair. It rides the same order as the 50,000-identifier
// cap, which still runs on what was expanded (B4).
const defaultWinnersChunkMaxScopeRows = 50000

// createWinnersKeyedScopeIdentsSQL creates the empty scope expansion the
// per-pair inserts fill: the pair each identifier came from (the settle and
// the remainder convert join on it) and the five identifier columns.
// Session-local to the tick transaction, like every keyed temp table.
const createWinnersKeyedScopeIdentsSQL = `
CREATE TEMP TABLE winners_keyed_scope_idents (
    scope_id text, generation_id text,
    package_id text, repository_id text, subject_digest text, c0 text, advisory_id text
) ON COMMIT DROP
`

// selectWinnersKeyedScopePairsSQL lists the admitted window's scope pairs
// oldest first by (captured_at, seq), the order admission and the horizon
// use, so the pair holding the horizon down is expanded first. The window
// holds at most ChunkMaxDirtyRows rows, so the list is small.
const selectWinnersKeyedScopePairsSQL = `
SELECT scope_id, generation_id
FROM ` + winnersKeyedConsumedTable + `
WHERE kind = 'scope'
GROUP BY scope_id, generation_id
ORDER BY MIN(captured_at), MIN(seq), scope_id, generation_id
`

// winnersKeyedScopePairIdentsSelectSQL reads one scope pair's identifiers
// from the supports plain identifier columns through the (scope_id,
// generation_id) index. The columns are NOT NULL DEFAULT ” and the writer
// fills each with COALESCE(payload->>'field', ”), so they equal the payload
// lateral's identifiers by construction (QA replica: 0 mismatches in 84,703
// rows; T4 pins every payload shape live). It reads every row of the pair
// whatever the generation's status (ruling B5).
const winnersKeyedScopePairIdentsSelectSQL = `
SELECT fact.scope_id, fact.generation_id,
       fact.package_id, fact.repository_id, fact.subject_digest,
       COALESCE(NULLIF(fact.cve_id, ''), NULLIF(fact.advisory_id, ''), ''),
       fact.advisory_id
FROM ` + winnersSupportsTable + ` AS fact
WHERE fact.scope_id = $1 AND fact.generation_id = $2
`

// insertWinnersKeyedScopePairIdentsSQL expands one scope pair ($1 scope_id,
// $2 generation_id) into the scope expansion. RowsAffected is the pair's
// supports-row count, which meters the budget.
const insertWinnersKeyedScopePairIdentsSQL = `INSERT INTO ` + winnersKeyedScopeIdentsTable + winnersKeyedScopePairIdentsSelectSQL

// deleteWinnersKeyedDeferredScopeRowsSQL removes the deferred pairs' scope
// rows ($1 scope ids, $2 generation ids) from the admitted window, before the
// identifier table and the settle read it (ruling B2). It touches only the
// transaction's own temp table: the dirty-log rows stay queued untouched and
// no row lock is taken.
const deleteWinnersKeyedDeferredScopeRowsSQL = `
DELETE FROM ` + winnersKeyedConsumedTable + ` AS c
USING unnest($1::text[], $2::text[]) AS deferred(scope_id, generation_id)
WHERE c.kind = 'scope'
  AND c.scope_id = deferred.scope_id
  AND c.generation_id = deferred.generation_id
`

// winnersKeyedBuildIdentsStmts is the ordered build_idents phase:
// the scope expansion is created, listed, filled pair by pair, split, indexed
// and analyzed before the identifier table reads it, so the identifier join
// and every later consumer plan on real statistics. buildWinnersKeyedIdentsPhase
// runs exactly these statements in this order (the per-pair insert once per
// expanded pair, the split only when a pair was deferred), the keyed tick and
// every keyed explain export call that function, and the winners contract
// pins this list.
var winnersKeyedBuildIdentsStmts = []string{
	createWinnersKeyedScopeIdentsSQL,
	selectWinnersKeyedScopePairsSQL,
	insertWinnersKeyedScopePairIdentsSQL,
	deleteWinnersKeyedDeferredScopeRowsSQL,
	indexWinnersKeyedScopeIdentsSQL,
	analyzeWinnersKeyedScopeIdentsSQL,
	buildWinnersKeyedIdentsSQL,
	analyzeWinnersKeyedIdentsSQL,
}

// winnersScopeExpansion is what one tick's scope expansion did: the pairs it
// expanded (pairsEmpty of them held no supports row), the pairs it deferred,
// and the supports rows the expanded pairs held.
type winnersScopeExpansion struct {
	pairsExpanded int64
	pairsEmpty    int64
	pairsDeferred int64
	rowsExpanded  int64
}

// winnersScopePair is one admitted (scope, generation) pair.
type winnersScopePair struct{ scope, generation string }

// buildWinnersKeyedIdentsPhase runs the build_idents statements of a keyed
// tick over the admitted window in winners_keyed_consumed: the budgeted scope
// expansion, the deferred split, and the identifier table. scopeRows is the
// supports-row budget; a non-positive value takes the default, so admission
// is always bounded. It returns what the expansion did; the caller reports
// it and treats any deferred pair as a bounded tick.
func buildWinnersKeyedIdentsPhase(ctx context.Context, tx db.Transaction, scopeRows int64) (winnersScopeExpansion, error) {
	return buildWinnersKeyedIdentsPhaseWith(ctx, tx, scopeRows, func(ctx context.Context, tx db.Transaction, pair winnersScopePair) (int64, error) {
		res, err := tx.ExecContext(ctx, insertWinnersKeyedScopePairIdentsSQL, pair.scope, pair.generation)
		if err != nil {
			return 0, fmt.Errorf("expand supply chain impact winners keyed scope pair: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("count supply chain impact winners keyed scope pair rows: %w", err)
		}
		return n, nil
	})
}

// buildWinnersKeyedIdentsPhaseWith runs the budgeted build_idents phase using
// expandPair to populate winners_keyed_scope_idents for each admitted pair.
// K=1 passes insertWinnersKeyedScopePairIdentsSQL; K=16 passes the
// shard-filtered insertWinnersKeyedScopePairIdentsShardSQL (#11940).
func buildWinnersKeyedIdentsPhaseWith(
	ctx context.Context,
	tx db.Transaction,
	scopeRows int64,
	expandPair func(context.Context, db.Transaction, winnersScopePair) (int64, error),
) (winnersScopeExpansion, error) {
	var out winnersScopeExpansion
	if scopeRows <= 0 {
		scopeRows = defaultWinnersChunkMaxScopeRows
	}
	if _, err := tx.ExecContext(ctx, createWinnersKeyedScopeIdentsSQL); err != nil {
		return out, fmt.Errorf("create supply chain impact winners keyed scope expansion: %w", err)
	}
	pairs, err := listWinnersKeyedScopePairs(ctx, tx)
	if err != nil {
		return out, err
	}
	var deferredScopes, deferredGenerations []string
	for i, pair := range pairs {
		if i > 0 && out.rowsExpanded >= scopeRows {
			for _, rest := range pairs[i:] {
				deferredScopes = append(deferredScopes, rest.scope)
				deferredGenerations = append(deferredGenerations, rest.generation)
			}
			break
		}
		if err := ctx.Err(); err != nil {
			return out, fmt.Errorf("expand supply chain impact winners keyed scope pairs: %w", err)
		}
		n, err := expandPair(ctx, tx, pair)
		if err != nil {
			return out, err
		}
		out.pairsExpanded++
		if n == 0 {
			out.pairsEmpty++
		}
		out.rowsExpanded += n
	}
	out.pairsDeferred = int64(len(deferredScopes))
	if out.pairsDeferred > 0 {
		if _, err := tx.ExecContext(ctx, deleteWinnersKeyedDeferredScopeRowsSQL, deferredScopes, deferredGenerations); err != nil {
			return out, fmt.Errorf("defer supply chain impact winners keyed scope pairs: %w", err)
		}
	}
	for _, stmt := range []string{
		indexWinnersKeyedScopeIdentsSQL,
		analyzeWinnersKeyedScopeIdentsSQL,
		buildWinnersKeyedIdentsSQL,
		analyzeWinnersKeyedIdentsSQL,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return out, fmt.Errorf("build supply chain impact winners keyed identifiers: %w", err)
		}
	}
	return out, nil
}

// listWinnersKeyedScopePairs reads the admitted window's scope pairs oldest
// first and drains the cursor before the first insert runs.
func listWinnersKeyedScopePairs(ctx context.Context, tx db.Transaction) ([]winnersScopePair, error) {
	rows, err := tx.QueryContext(ctx, selectWinnersKeyedScopePairsSQL)
	if err != nil {
		return nil, fmt.Errorf("list supply chain impact winners keyed scope pairs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var pairs []winnersScopePair
	for rows.Next() {
		var p winnersScopePair
		if err := rows.Scan(&p.scope, &p.generation); err != nil {
			return nil, fmt.Errorf("scan supply chain impact winners keyed scope pair: %w", err)
		}
		pairs = append(pairs, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list supply chain impact winners keyed scope pairs: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close supply chain impact winners keyed scope pairs: %w", err)
	}
	return pairs, nil
}
