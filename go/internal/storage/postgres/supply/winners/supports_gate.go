// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"context"
	"fmt"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// selectSupplyChainImpactWinnersSupportsGateSQL reads the winners maintainer's
// supports gate in one statement and so one snapshot (#10880 PR-C1 R2). ready
// is unconditionally true since #12921 retired the supports readiness gate
// (migration 358 write-stops finding facts, so the supports table can no
// longer fall behind fact_records); the column stays so the maintainer's gate
// contract keeps its shape. full_needed is true when the retired Gen-1
// backfill's marker completed after both the winners watermark and the
// S_start of the last finished bounded full sweep (#11119 round-3 ruling
// decision 3): the winners were last fully written before the table they read
// was complete, so one full must run. The sweep term discharges the full even
// when the sweep's final stamp is capped under a queued mark older than the
// marker, since every batch ran after S_start and so after the marker.
// A watermark, a sweep row or a finished sweep that was never written reads
// as -infinity (the contract decision runs the full for a missing watermark
// already); a marker that has not completed — including on installs where the
// retired backfill never ran — reads as -infinity too, so it never asks for
// a full.
// Arguments: $1 retired backfill marker name.
const selectSupplyChainImpactWinnersSupportsGateSQL = `
SELECT TRUE AS ready,
       COALESCE(
           (SELECT completed_at FROM supply_chain_impact_finding_supports_backfill WHERE marker_name = $1),
           '-infinity'::timestamptz)
         > GREATEST(
           COALESCE(
             (SELECT MIN(m.materialized_at)
              FROM supply_chain_impact_winners_materialization AS m
              WHERE m.singleton = 1
                AND m.shard_id >= 0
                AND m.shard_id < (SELECT MAX(shard_count) FROM supply_chain_impact_winners_materialization WHERE singleton = 1)
              HAVING COUNT(*) = (SELECT MAX(shard_count) FROM supply_chain_impact_winners_materialization WHERE singleton = 1)),
             '-infinity'::timestamptz),
           COALESCE(
             (SELECT last_full_s_start FROM ` + winnersFullSweepTable + ` WHERE singleton = 1),
             '-infinity'::timestamptz)) AS full_needed
`

// WinnersSupportsGate reports whether the supports table the maintainer's inputs
// read is ready, and whether the first ready tick after a not-ready period still
// owes a full. Implemented for the winners maintainer's SupportsGate.
func (s SupplyChainImpactWinnersStore) WinnersSupportsGate(ctx context.Context) (contractsupply.SupplyChainImpactWinnersSupportsGate, error) {
	if s.DB == nil {
		return contractsupply.SupplyChainImpactWinnersSupportsGate{}, fmt.Errorf("supply chain impact winners database is required")
	}
	return readWinnersSupportsGate(ctx, s.DB)
}

// readWinnersSupportsGate runs the gate statement through q. An empty answer is an
// error: a gate that read nothing must not be taken for a ready table.
func readWinnersSupportsGate(ctx context.Context, q db.Queryer) (contractsupply.SupplyChainImpactWinnersSupportsGate, error) {
	var gate contractsupply.SupplyChainImpactWinnersSupportsGate
	rows, err := q.QueryContext(ctx, selectSupplyChainImpactWinnersSupportsGateSQL,
		pgshared.SupplyChainImpactSupportsBackfillMarker)
	if err != nil {
		return gate, fmt.Errorf("read supply chain impact winners supports gate: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return gate, fmt.Errorf("read supply chain impact winners supports gate: %w", err)
		}
		return gate, fmt.Errorf("read supply chain impact winners supports gate: no row")
	}
	if err := rows.Scan(&gate.Ready, &gate.FullNeeded); err != nil {
		return gate, fmt.Errorf("scan supply chain impact winners supports gate: %w", err)
	}
	return gate, rows.Err()
}

var _ contractsupply.SupplyChainImpactWinnersSupportsGateReader = SupplyChainImpactWinnersStore{}
