// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Shared marker statements for the online supports fills that keep a resumable
// cursor row in supply_chain_impact_finding_supports_backfill: the
// known_exploited fill (#12366) and the owner-scope fill (#11943). Each fill
// owns one marker row by name; these statements act on a marker by name and
// never read or write another fill's row. The Gen-1 supports backfill that
// introduced them retired in #12921 (migration 358 write-stops finding facts
// in fact_records, so no new support can be owed a backfill); the table and
// these statements stay because the surviving fills still run online.

// SupplyChainImpactSupportsBackfillMarker names the retired Gen-1 supports
// backfill's marker row. Nothing writes it after #12921; the winners
// maintainer still reads its completed_at to decide whether the first ready
// tick after the historical backfill owed a full resweep, so the name stays
// until that read retires with the table.
const SupplyChainImpactSupportsBackfillMarker = "supply_chain_impact_finding_supports_v1"

// supplyChainImpactSupportsBackfillDefaultVerifySlice bounds the supports one
// verification slice of an online fill reads. On QA (11.6M live findings) the
// shipped statement took 4.6 to 6.0 s cold for a 20,000-row slice starting at
// a pair boundary, and 20.3 s for one starting inside the largest pair, all on
// index range scans (#10880 (retired evidence record)).
const supplyChainImpactSupportsBackfillDefaultVerifySlice = 20000

// supplyChainImpactSupportsBackfillEnsureMarkerSQL creates a fill's marker row
// on its first step.
const supplyChainImpactSupportsBackfillEnsureMarkerSQL = `
INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version)
VALUES ($1, $2)
ON CONFLICT (marker_name) DO NOTHING`

// supplyChainImpactSupportsBackfillReadMarkerSQL reads a fill's sweep cursor,
// state, sweep count, and verification cursor with whether it belongs to the
// current sweep (migration 348).
const supplyChainImpactSupportsBackfillReadMarkerSQL = `
SELECT cursor_scope_id, cursor_generation_id, cursor_fact_id, completed_at IS NOT NULL, sweeps::bigint,
       COALESCE(verify_cursor_scope_id, ''), COALESCE(verify_cursor_generation_id, ''),
       COALESCE(verify_cursor_fact_id, ''), COALESCE(verify_sweep = sweeps, FALSE)
FROM supply_chain_impact_finding_supports_backfill
WHERE marker_name = $1`

// supplyChainImpactSupportsBackfillAdvanceSQL records a fill's sweep cursor.
const supplyChainImpactSupportsBackfillAdvanceSQL = `
UPDATE supply_chain_impact_finding_supports_backfill
SET cursor_scope_id = $2, cursor_generation_id = $3, cursor_fact_id = $4, updated_at = now()
WHERE marker_name = $1 AND completed_at IS NULL`

// supplyChainImpactSupportsBackfillRestartSQL moves a fill's sweep cursor back
// to the start after a verification found a gap and drops the verification
// cursor. The sweeps bump alone already voids that cursor (it counts only
// while verify_sweep equals sweeps), which is what keeps an older binary's
// restart, which does not clear these columns, safe.
const supplyChainImpactSupportsBackfillRestartSQL = `
UPDATE supply_chain_impact_finding_supports_backfill
SET cursor_scope_id = '', cursor_generation_id = '', cursor_fact_id = '',
    verify_cursor_scope_id = NULL, verify_cursor_generation_id = NULL,
    verify_cursor_fact_id = NULL, verify_sweep = NULL,
    sweeps = sweeps + 1, updated_at = now()
WHERE marker_name = $1 AND completed_at IS NULL`

// supplyChainImpactSupportsBackfillVerifyAdvanceSQL records the end of a clean
// verification slice as a fill's verification cursor. It is guarded by the
// sweep the step read: a restart in between (another runner, or an older
// binary) leaves the row alone.
const supplyChainImpactSupportsBackfillVerifyAdvanceSQL = `
UPDATE supply_chain_impact_finding_supports_backfill
SET verify_cursor_scope_id = $2, verify_cursor_generation_id = $3, verify_cursor_fact_id = $4,
    verify_sweep = sweeps, updated_at = now()
WHERE marker_name = $1 AND completed_at IS NULL AND sweeps = $5`

// supplyChainImpactSupportsBackfillVerifyClearSQL drops a fill's verification
// cursor in its completion transaction, before its completion statement, and
// locks the marker row. It is guarded by the sweep the step read: zero rows
// means another runner restarted the sweep (or set the marker), and the step
// does not complete. Clearing it means a marker whose completed_at is later
// reset without a sweep bump verifies from the start of the key space, never
// from a stale cursor.
const supplyChainImpactSupportsBackfillVerifyClearSQL = `
UPDATE supply_chain_impact_finding_supports_backfill
SET verify_cursor_scope_id = NULL, verify_cursor_generation_id = NULL,
    verify_cursor_fact_id = NULL, verify_sweep = NULL, updated_at = now()
WHERE marker_name = $1 AND completed_at IS NULL AND sweeps = $2`

// queryBackfillFactIDs runs a statement that selects one fact_id column.
func queryBackfillFactIDs(ctx context.Context, tx db.Transaction, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list finding facts to back up: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan finding fact to back up: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list finding facts to back up: %w", err)
	}
	return ids, nil
}
