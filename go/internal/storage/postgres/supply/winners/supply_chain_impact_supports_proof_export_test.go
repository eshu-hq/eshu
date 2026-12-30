// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"context"
	"errors"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"

	"github.com/eshu-hq/eshu/go/internal/facts"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
)

// Proof seams (#10880 PR-C1) for the live proofs in this package's external test
// package. They live in a _test.go file so no binary carries them: a write-capable
// function outside the test build would be a way to bypass the writer.

// supplyChainImpactSupportsProofChunkSQL lists up to $4 live finding fact ids
// of one (scope, generation) after fact id $3, in fact id order. It is the
// retired Gen-1 backfill's chunk read, kept test-local so the proof sync can
// walk seeded facts exactly as the backfill did.
const supplyChainImpactSupportsProofChunkSQL = `
SELECT fact_id
FROM fact_records
WHERE scope_id = $1 AND generation_id = $2
  AND fact_kind = '` + facts.ReducerSupplyChainImpactFindingFactKind + `'
  AND is_tombstone = FALSE
  AND fact_id > $3
ORDER BY fact_id
LIMIT $4`

// supplyChainImpactSupportsProofChunkSize bounds the facts one proof sync
// chunk writes.
const supplyChainImpactSupportsProofChunkSize = 500

// supplyChainImpactSupportsProofPairsSQL lists every (scope, generation) that holds
// a finding fact or a support.
const supplyChainImpactSupportsProofPairsSQL = `
SELECT scope_id, generation_id FROM fact_records
WHERE fact_kind = '` + facts.ReducerSupplyChainImpactFindingFactKind + `'
UNION
SELECT scope_id, generation_id FROM supply_chain_impact_finding_supports
ORDER BY 1, 2`

// ProofSyncSupportsFromFacts brings the supports table to what the writer's
// maintainer would hold for the finding facts as they are now. In production the
// impact writer changes the facts and the supports in one transaction. A live proof
// that seeds or mutates finding facts with raw SQL, as the winners proofs do to
// simulate a change no capture saw, calls this afterwards so the supports follow the
// facts exactly as the writer would have left them. It runs the writer's own
// statements, not a copy: per (scope, generation), under the pair's conflict-domain
// lock, the retraction delete of the supports of tombstoned facts, then the support
// upsert of every live finding fact in chunks of 500. It stages no winners capture and
// moves no marker.
func ProofSyncSupportsFromFacts(ctx context.Context, database db.ExecQueryer) error {
	beginner, ok := database.(db.Beginner)
	if !ok {
		return errors.New("proof support sync requires a transaction beginner")
	}
	rows, err := database.QueryContext(ctx, supplyChainImpactSupportsProofPairsSQL)
	if err != nil {
		return fmt.Errorf("list scope generations to sync supports for: %w", err)
	}
	type pair struct{ scope, generation string }
	var pairs []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.scope, &p.generation); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan scope generation: %w", err)
		}
		pairs = append(pairs, p)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range pairs {
		if err := proofSyncPair(ctx, beginner, p.scope, p.generation); err != nil {
			return err
		}
	}
	return nil
}

func proofSyncPair(ctx context.Context, beginner db.Beginner, scope, generation string) error {
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin proof support sync: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, supplychaincore.SupplyChainImpactConflictDomainLockQuery,
		supplychaincore.SupplyChainImpactConflictDomainKey(scope, generation)); err != nil {
		return fmt.Errorf("lock supply chain impact conflict domain: %w", err)
	}
	if _, err := deleteRetractedSupports(ctx, tx, scope, generation); err != nil {
		return err
	}
	after := ""
	for {
		ids, err := pgshared.QueryBackfillFactIDs(ctx, tx, supplyChainImpactSupportsProofChunkSQL, scope, generation, after, supplyChainImpactSupportsProofChunkSize)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			break
		}
		if _, err := upsertSupports(ctx, tx, ids); err != nil {
			return err
		}
		after = ids[len(ids)-1]
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit proof support sync: %w", err)
	}
	return nil
}

// WinnersProofSelects returns the winners select over the supports table.
func WinnersProofSelects() (fromFacts, fromSupports string) {
	return winners.SupplyChainImpactWinnerSelectSQL, winners.SupplyChainImpactWinnerSelectSQL
}

// WinnersProofDataColumns returns the winners table's data columns in order, the
// columns after canonical_key that the select produces.
func WinnersProofDataColumns() []string {
	return append([]string(nil), winners.SupplyChainImpactWinnerDataColumns...)
}

// WinnersProofStagingTable returns the winners dirty-capture staging table name.
func WinnersProofStagingTable() string { return winners.WinnersStagingTable }

// WinnersProofKeyedProbeSQL returns the keyed narrow probe statement the winners
// maintainer runs over the supports table. The probe moved verbatim into the
// narrow statement in the watermark-stall split; the final fetch reads the
// persisted narrow rows and equates nothing.
func WinnersProofKeyedProbeSQL() string { return winners.BuildWinnersKeyedNarrowSQL }

// WinnersProofKeyedIdentsTable returns the session table the keyed probe reads its
// identifiers from.
func WinnersProofKeyedIdentsTable() string { return winners.WinnersKeyedIdentsTable }

// ProofUpsertSupports runs one supports upsert over the fact ids of a single (scope,
// generation) in a transaction under the pair's conflict-domain lock, as the writer's maintainer
// does, and returns how many rows it inserted and how many it updated. shipped selects the
// statement the writer runs now; false selects the statement of the C1 head (the guard compares
// the payload verbatim), which stands in for an old-version writer in the transition and
// mixed-version proofs of #10880 B3a (the guard ignores the per-pass keys intent_id and cause).
func ProofUpsertSupports(
	ctx context.Context, database db.ExecQueryer, scope, generation string, ids []string, shipped bool,
) (inserted, updated int64, err error) {
	beginner, ok := database.(db.Beginner)
	if !ok {
		return 0, 0, errors.New("proof supports upsert requires a transaction beginner")
	}
	statement := supplyfanout.UpsertSupplyChainImpactSupportsSQL
	if !shipped {
		statement = supplyfanout.SupplyChainImpactUpsertSupportsStatementGuarded(
			supplyfanout.SupplyChainImpactSupportsSelectSQL("fact.fact_id = ANY($1::text[])"), supplyfanout.SupplyChainImpactSupportFillOnlyColumns, nil)
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("begin proof supports upsert: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, supplychaincore.SupplyChainImpactConflictDomainLockQuery,
		supplychaincore.SupplyChainImpactConflictDomainKey(scope, generation)); err != nil {
		return 0, 0, fmt.Errorf("lock supply chain impact conflict domain: %w", err)
	}
	rows, err := tx.QueryContext(ctx, statement, array.Of(ids))
	if err != nil {
		return 0, 0, fmt.Errorf("proof supports upsert: %w", err)
	}
	for rows.Next() {
		var wasInserted bool
		if err := rows.Scan(&wasInserted); err != nil {
			_ = rows.Close()
			return 0, 0, err
		}
		if wasInserted {
			inserted++
		} else {
			updated++
		}
	}
	if err := rows.Close(); err != nil {
		return 0, 0, err
	}
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, fmt.Errorf("commit proof supports upsert: %w", err)
	}
	return inserted, updated, nil
}

// upsertSupports runs the maintainer's statement over a transaction.
func upsertSupports(ctx context.Context, tx db.Transaction, factIDs []string) (supplychaincore.SupplyChainImpactSupportsWrite, error) {
	return newSupplyChainImpactTxForTest(tx, nil).UpsertImpactSupports(ctx, factIDs)
}

// deleteRetractedSupports runs the maintainer's retraction delete over a transaction.
func deleteRetractedSupports(ctx context.Context, tx db.Transaction, scopeID, generationID string) (int64, error) {
	return newSupplyChainImpactTxForTest(tx, nil).DeleteRetractedImpactSupports(ctx, scopeID, generationID)
}

// ProofSupportRowsUpsertSQL returns the statement the impact writer runs
// to upsert its supports, for the external live proofs.
func ProofSupportRowsUpsertSQL() string { return supplyfanout.UpsertSupplyChainImpactSupportRowsSQL }

// ProofSupportRowsUpsertSQLCastPerReference returns the in-memory supports
// upsert as it shipped before the cast-once change, the live proof's
// seeded violation and its row-set baseline.
func ProofSupportRowsUpsertSQLCastPerReference() string {
	return supplyfanout.SupplyChainImpactUpsertSupportsStatement(
		supportRowsSelectSQLCastPerReference(supplyfanout.SupplyChainImpactSupportFillOnlyColumns))
}

func supportRowsSelectSQLCastPerReference(fillOnly []supplyfanout.SupplyChainImpactSupportColumn) string {
	return supplyfanout.SupplyChainImpactSupportsProjectionSQL(fillOnly) + `
FROM (
    SELECT t.fact_id, t.scope_id, t.generation_id, t.source_confidence, t.stable_fact_key,
           t.payload::jsonb AS payload
    FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[], $6::text[])
        AS t(fact_id, scope_id, generation_id, source_confidence, stable_fact_key, payload)
) AS fact
ORDER BY fact.fact_id`
}
