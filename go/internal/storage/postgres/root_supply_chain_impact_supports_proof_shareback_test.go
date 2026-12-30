// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// root_supply_chain_impact_supports_proof_shareback_test.go holds a copy of
// ProofSyncSupportsFromFacts for root-retained proofs after the supports
// proof exports moved to supply/winners; the original lives there.

const supplyChainImpactSupportsProofPairsSQL = `
SELECT scope_id, generation_id FROM fact_records
WHERE fact_kind = '` + facts.ReducerSupplyChainImpactFindingFactKind + `'
UNION
SELECT scope_id, generation_id FROM supply_chain_impact_finding_supports
ORDER BY 1, 2`

const supplyChainImpactSupportsProofChunkSQL = `
SELECT fact_id
FROM fact_records
WHERE scope_id = $1 AND generation_id = $2
  AND fact_kind = '` + facts.ReducerSupplyChainImpactFindingFactKind + `'
  AND is_tombstone = FALSE
  AND fact_id > $3
ORDER BY fact_id
LIMIT $4`

const supplyChainImpactSupportsProofChunkSize = 500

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

func deleteRetractedSupports(ctx context.Context, tx db.Transaction, scopeID, generationID string) (int64, error) {
	return newSupplyChainImpactTxForTest(tx, nil).DeleteRetractedImpactSupports(ctx, scopeID, generationID)
}

func upsertSupports(ctx context.Context, tx db.Transaction, factIDs []string) (supplychaincore.SupplyChainImpactSupportsWrite, error) {
	return newSupplyChainImpactTxForTest(tx, nil).UpsertImpactSupports(ctx, factIDs)
}
