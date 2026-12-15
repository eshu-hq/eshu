// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package vulnerabilitystore

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// NVDBaselineUndrainedGenerationRowsSQL is the shared row source of the
// undrained-generation set both the batch-claim gate and the drain probe
// path mean by "undrained generation of an incomplete year"
// (eshu-hq/eshu#11380): every older live window of the year's baseline
// family, beside the checkpoint's last committed chunk.
//
// A row qualifies while its scope names its year's baseline family (the
// pinned vuln-intel://nvd/_baseline/<run>/<year>/ form, matched by strpos
// prefix so run ids with pattern characters stay literal) and the row is
// live; terminal rows never join, and a completed year drops out by the
// year_complete fence on its checkpoint row, exactly like the checkpoint's
// own last generation. The static prefix predicate
// strpos(work.scope_id, 'vuln-intel://nvd/_baseline/') = 1 is implied by the
// year-scoped prefix predicate and matches partial index
// fact_work_items_nvd_baseline_live_idx (migration 510) so PostgreSQL scans
// only live NVD baseline rows instead of all active reducer work items. It is
// the FROM/JOIN/WHERE core only: the batch claim's gate_waited_generations CTE
// projects its waited generations over it, and the checkpoint family read below
// projects its probe keys over it. Neither side may restate these fences; a
// re-split that inlines a divergent copy fails
// TestClaimGateAndCheckpointShareOneUndrainedSet.
const NVDBaselineUndrainedGenerationRowsSQL = `
    FROM vulnerability_nvd_baseline_checkpoints AS c
    JOIN fact_work_items AS work
      ON work.stage = 'reducer'
     AND work.status IN ('pending', 'retrying', 'claimed', 'running')
     AND work.generation_id <> ''
     AND work.generation_id <> c.last_generation_id
     AND strpos(work.scope_id, 'vuln-intel://nvd/_baseline/') = 1
     AND strpos(work.scope_id, 'vuln-intel://nvd/_baseline/' || c.baseline_run_id || '/' || c.year::text || '/') = 1
    WHERE NOT c.year_complete`

// NVDBaselineUndrainedGenerationsQuery lists the older undrained windows of
// every incomplete year of one baseline run, for the coordinator's drain
// loader to probe beside each checkpoint's last chunk. One row per live
// older window; a year with none contributes no row. It reads the same
// tables with the same fences as the claim gate's older-window arm, so
// both sides name the same set by construction.
const NVDBaselineUndrainedGenerationsQuery = `
SELECT c.year, work.scope_id, work.generation_id` + NVDBaselineUndrainedGenerationRowsSQL + `
  AND c.baseline_run_id = $1
ORDER BY c.year, work.scope_id, work.generation_id`

// NVDBaselineUndrainedGeneration is one older undrained window of an
// incomplete baseline year: a live generation in the year's baseline
// family that is not the checkpoint's last committed chunk.
type NVDBaselineUndrainedGeneration struct {
	// ScopeID is the window's chunk scope in the year's baseline family.
	ScopeID string
	// GenerationID is the window's live generation, still waiting on its
	// reducer work.
	GenerationID string
}

// ReadNVDBaselineUndrainedGenerations returns the older undrained windows
// of every incomplete year of one baseline run, keyed by year. An empty
// map means no year has an older live window: the loader probes each
// year's last chunk alone. A query failure is returned, never answered
// with an empty map: probing last chunks alone on an error would mistake
// the unreadable set for a year with nothing behind it.
func (s NVDBaselineCheckpointStore) ReadNVDBaselineUndrainedGenerations(
	ctx context.Context,
	baselineRunID string,
) (map[int][]NVDBaselineUndrainedGeneration, error) {
	if s.database == nil {
		return nil, fmt.Errorf("nvd baseline checkpoint database is required")
	}
	if strings.TrimSpace(baselineRunID) == "" {
		return nil, fmt.Errorf("nvd baseline checkpoint requires baseline_run_id")
	}
	rows, err := s.database.QueryContext(ctx, NVDBaselineUndrainedGenerationsQuery, strings.TrimSpace(baselineRunID))
	if err != nil {
		return nil, fmt.Errorf("read nvd baseline undrained generations: %w", err)
	}
	defer func() { _ = rows.Close() }()
	undrained := make(map[int][]NVDBaselineUndrainedGeneration)
	for rows.Next() {
		var year sql.NullInt64
		var scopeID, generationID sql.NullString
		if err := rows.Scan(&year, &scopeID, &generationID); err != nil {
			return nil, fmt.Errorf("scan nvd baseline undrained generation: %w", err)
		}
		if !year.Valid {
			continue
		}
		undrained[int(year.Int64)] = append(undrained[int(year.Int64)], NVDBaselineUndrainedGeneration{
			ScopeID:      scopeID.String,
			GenerationID: generationID.String,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate nvd baseline undrained generations: %w", err)
	}
	return undrained, nil
}
