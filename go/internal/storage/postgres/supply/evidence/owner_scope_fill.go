// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"errors"
	"fmt"
	"time"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// SupplyChainImpactOwnerScopeReady reports whether the owner_scope_id backfill
// marker ('supply_chain_impact_owner_scope_fill_v1') completed at contract
// version 1 (#11943 Stage 2A).
func SupplyChainImpactOwnerScopeReady(ctx context.Context, queryer db.Queryer) (bool, error) {
	return supplyChainImpactOwnerScopeMarkerReady(ctx, queryer, SupplyChainImpactOwnerScopeFillMarker)
}

// SupplyChainImpactOwnerScopeV2Ready reports whether the Stage 2B-1 targeted
// repair marker ('supply_chain_impact_owner_scope_fill_v2') completed at
// contract version 1 (#11943 Stage 2B-1).
func SupplyChainImpactOwnerScopeV2Ready(ctx context.Context, queryer db.Queryer) (bool, error) {
	return supplyChainImpactOwnerScopeMarkerReady(ctx, queryer, SupplyChainImpactOwnerScopeFillV2Marker)
}

func supplyChainImpactOwnerScopeMarkerReady(ctx context.Context, queryer db.Queryer, marker string) (bool, error) {
	if queryer == nil {
		return false, errors.New("supply chain impact owner scope readiness requires a database")
	}
	rows, err := queryer.QueryContext(ctx, supplyChainImpactOwnerScopeReadySQL,
		marker, SupplyChainImpactOwnerScopeFillContractVersion)
	if err != nil {
		return false, fmt.Errorf("read supply chain impact owner scope readiness: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ready bool
	if rows.Next() {
		if err := rows.Scan(&ready); err != nil {
			return false, fmt.Errorf("scan supply chain impact owner scope readiness: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("read supply chain impact owner scope readiness: %w", err)
	}
	return ready, nil
}

// SupplyChainImpactOwnerScopeFill populates
// supply_chain_impact_finding_supports.owner_scope_id on pre-Stage-1 rows in
// resumable, WAL-paced steps (#11943 Stage 2A). Each step updates at most
// ChunkSize (ceiling 500) supports of one (scope, generation) inside a single
// transaction under that pair's conflict-domain advisory lock, advances the
// marker cursor in the same transaction, and sets the completion marker only
// after a 20k-sliced disagreement-0 verification passes cleanly.
type SupplyChainImpactOwnerScopeFill struct {
	// DB must support transactions (db.Beginner).
	DB db.ExecQueryer
	// MarkerName overrides the backfill marker row name; empty defaults to
	// SupplyChainImpactOwnerScopeFillMarker ('supply_chain_impact_owner_scope_fill_v1').
	MarkerName string
	// ChunkSize bounds the supports one step updates; zero or above 500 means 500.
	ChunkSize int
	// VerifySliceSize bounds the supports one verification slice reads; zero means
	// the supports backfill's default (20,000).
	VerifySliceSize int
}

// SupplyChainImpactOwnerScopeFillReport describes one RunStep.
type SupplyChainImpactOwnerScopeFillReport struct {
	// Filled counts supports whose owner_scope_id the step updated. Skipped
	// counts supports left alone because a concurrent writer already updated them.
	Filled, Skipped int64
	// Verified is true when the step ran a verification slice; Missing is that
	// slice's count of supports whose stored owner_scope_id disagrees with the
	// attribution expression (nonzero restarts the sweep).
	Verified bool
	Missing  int64
	// VerifySliceDuration is the wall time of that verification slice statement.
	VerifySliceDuration time.Duration
	// Complete is true when the marker is set.
	Complete bool
}

type ownerScopeFillMarker struct {
	scope, generation, fact string
	complete                bool
	sweeps                  int64
	verifying               bool
	verify                  [3]string
}

func (f SupplyChainImpactOwnerScopeFill) markerName() string {
	if f.MarkerName != "" {
		return f.MarkerName
	}
	return SupplyChainImpactOwnerScopeFillMarker
}

func (f SupplyChainImpactOwnerScopeFill) chunk() int {
	if f.ChunkSize <= 0 || f.ChunkSize > supplyChainImpactOwnerScopeFillMaxChunk {
		return supplyChainImpactOwnerScopeFillMaxChunk
	}
	return f.ChunkSize
}

// RunStep performs one bounded unit of work: a chunk, a pair walk, or one
// verification slice. Call it until Complete is true.
func (f SupplyChainImpactOwnerScopeFill) RunStep(ctx context.Context) (SupplyChainImpactOwnerScopeFillReport, error) {
	var report SupplyChainImpactOwnerScopeFillReport
	beginner, ok := f.DB.(db.Beginner)
	if !ok {
		return report, errors.New("supply chain impact owner scope fill requires a transaction beginner")
	}
	if _, err := f.DB.ExecContext(ctx, pgshared.SupplyChainImpactSupportsBackfillEnsureMarkerSQL,
		f.markerName(), SupplyChainImpactOwnerScopeFillContractVersion); err != nil {
		return report, fmt.Errorf("ensure supply chain impact owner scope fill marker: %w", err)
	}
	marker, err := f.readMarker(ctx)
	if err != nil {
		return report, err
	}
	if marker.complete {
		report.Complete = true
		return report, nil
	}
	if marker.verifying {
		return f.verify(ctx, beginner, marker, report)
	}
	scope, generation, after := marker.scope, marker.generation, marker.fact
	if scope == "" {
		var found bool
		if scope, generation, found, err = f.nextPair(ctx, "", ""); err != nil {
			return report, err
		}
		if !found {
			return f.enterVerify(ctx, beginner, marker, report)
		}
		after = ""
	}
	for pairs := 0; ; pairs++ {
		filled, skipped, last, err := f.fillChunk(ctx, beginner, scope, generation, after)
		report.Filled += filled
		report.Skipped += skipped
		if err != nil || last != "" {
			return report, err
		}
		next, nextGeneration, found, err := f.nextPair(ctx, scope, generation)
		if err != nil {
			return report, err
		}
		if !found {
			return f.enterVerify(ctx, beginner, marker, report)
		}
		scope, generation, after = next, nextGeneration, ""
		if pairs+1 >= supplyChainImpactOwnerScopeFillMaxPairsPerStep {
			if _, err := f.DB.ExecContext(ctx, pgshared.SupplyChainImpactSupportsBackfillAdvanceSQL,
				f.markerName(), scope, generation, ""); err != nil {
				return report, fmt.Errorf("advance supply chain impact owner scope fill cursor: %w", err)
			}
			return report, nil
		}
	}
}

func (f SupplyChainImpactOwnerScopeFill) readMarker(ctx context.Context) (ownerScopeFillMarker, error) {
	var m ownerScopeFillMarker
	rows, err := f.DB.QueryContext(ctx, pgshared.SupplyChainImpactSupportsBackfillReadMarkerSQL, f.markerName())
	if err != nil {
		return m, fmt.Errorf("read supply chain impact owner scope fill marker: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return m, fmt.Errorf("read supply chain impact owner scope fill marker: %w", err)
		}
		return m, errors.New("supply chain impact owner scope fill marker row is missing")
	}
	var verifyCurrent bool
	if err := rows.Scan(&m.scope, &m.generation, &m.fact, &m.complete, &m.sweeps,
		&m.verify[0], &m.verify[1], &m.verify[2], &verifyCurrent); err != nil {
		return m, fmt.Errorf("scan supply chain impact owner scope fill marker: %w", err)
	}
	m.verifying = verifyCurrent
	if !verifyCurrent {
		m.verify = [3]string{}
	}
	return m, nil
}

func (f SupplyChainImpactOwnerScopeFill) nextPair(ctx context.Context, scope, generation string) (nextScope, nextGeneration string, found bool, err error) {
	rows, err := f.DB.QueryContext(ctx, supplyChainImpactOwnerScopeFillNextPairSQL, scope, generation)
	if err != nil {
		return "", "", false, fmt.Errorf("find the next scope and generation for owner scope fill: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", "", false, fmt.Errorf("find the next scope and generation for owner scope fill: %w", err)
		}
		return "", "", false, nil
	}
	if err := rows.Scan(&nextScope, &nextGeneration); err != nil {
		return "", "", false, fmt.Errorf("scan the next scope and generation for owner scope fill: %w", err)
	}
	return nextScope, nextGeneration, true, nil
}

// fillChunk updates one bounded chunk of the pair under its conflict-domain
// lock and advances the cursor in the same transaction. An empty last means the
// pair has no disagreeing support after the cursor.
func (f SupplyChainImpactOwnerScopeFill) fillChunk(ctx context.Context, beginner db.Beginner, scope, generation, after string) (filled, skipped int64, last string, err error) {
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return 0, 0, "", fmt.Errorf("begin supply chain impact owner scope fill transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, contractsupply.SupplyChainImpactConflictDomainLockQuery,
		contractsupply.SupplyChainImpactConflictDomainKey(facts.ReducerSupplyChainImpactFindingFactKind, scope, generation)); err != nil {
		return 0, 0, "", fmt.Errorf("lock supply chain impact conflict domain: %w", err)
	}
	ids, err := pgshared.QueryBackfillFactIDs(ctx, tx, supplyChainImpactOwnerScopeFillChunkSQL, scope, generation, after, f.chunk())
	if err != nil {
		return 0, 0, "", err
	}
	if len(ids) > 0 {
		last = ids[len(ids)-1]
		result, err := tx.ExecContext(ctx, supplyChainImpactOwnerScopeFillUpdateSQL, array.Of(ids))
		if err != nil {
			return 0, 0, "", fmt.Errorf("fill supply chain impact owner_scope_id: %w", err)
		}
		if filled, err = result.RowsAffected(); err != nil {
			return 0, 0, "", fmt.Errorf("count filled supply chain impact owner_scope_id rows: %w", err)
		}
		skipped = int64(len(ids)) - filled
		if _, err := tx.ExecContext(ctx, pgshared.SupplyChainImpactSupportsBackfillAdvanceSQL,
			f.markerName(), scope, generation, last); err != nil {
			return 0, 0, "", fmt.Errorf("advance supply chain impact owner scope fill cursor: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, "", fmt.Errorf("commit supply chain impact owner scope fill chunk: %w", err)
	}
	return filled, skipped, last, nil
}

// enterVerify persists verify_sweep = sweeps with an empty verification cursor
// when the sweep finishes (nextPair returns found=false) so verify slices 2..N
// jump directly to f.verify without re-walking or re-locking trailing
// unanchored vuln-intel:// pairs that keep owner_scope_id = ”.
func (f SupplyChainImpactOwnerScopeFill) enterVerify(
	ctx context.Context, beginner db.Beginner, marker ownerScopeFillMarker, report SupplyChainImpactOwnerScopeFillReport,
) (SupplyChainImpactOwnerScopeFillReport, error) {
	if _, err := f.DB.ExecContext(ctx, pgshared.SupplyChainImpactSupportsBackfillVerifyAdvanceSQL,
		f.markerName(), "", "", "", marker.sweeps); err != nil {
		return report, fmt.Errorf("enter supply chain impact owner scope fill verification: %w", err)
	}
	marker.verifying = true
	marker.verify = [3]string{}
	return f.verify(ctx, beginner, marker, report)
}

func (f SupplyChainImpactOwnerScopeFill) verify(
	ctx context.Context, beginner db.Beginner, marker ownerScopeFillMarker, report SupplyChainImpactOwnerScopeFillReport,
) (SupplyChainImpactOwnerScopeFillReport, error) {
	size := f.VerifySliceSize
	if size <= 0 {
		size = pgshared.SupplyChainImpactSupportsBackfillDefaultVerifySlice
	}
	started := time.Now()
	rows, err := f.DB.QueryContext(ctx, supplyChainImpactOwnerScopeFillVerifySliceSQL,
		marker.verify[0], marker.verify[1], marker.verify[2], size)
	report.VerifySliceDuration = time.Since(started)
	if err != nil {
		return report, fmt.Errorf("verify supply chain impact owner scope fill slice: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return report, fmt.Errorf("verify supply chain impact owner scope fill slice: %w", err)
		}
		return report, errors.New("verify supply chain impact owner scope fill slice: no row")
	}
	var supports, missing int64
	var last bool
	var bound [3]string
	if err := rows.Scan(&supports, &missing, &last, &bound[0], &bound[1], &bound[2]); err != nil {
		return report, fmt.Errorf("scan supply chain impact owner scope fill slice: %w", err)
	}
	report.Verified, report.Missing = true, missing
	switch {
	case missing > 0:
		if _, err := f.DB.ExecContext(ctx, pgshared.SupplyChainImpactSupportsBackfillRestartSQL, f.markerName()); err != nil {
			return report, fmt.Errorf("restart supply chain impact owner scope fill: %w", err)
		}
	case last:
		complete, err := f.complete(ctx, beginner, marker.sweeps)
		report.Complete = complete
		return report, err
	default:
		if _, err := f.DB.ExecContext(ctx, pgshared.SupplyChainImpactSupportsBackfillVerifyAdvanceSQL,
			f.markerName(), bound[0], bound[1], bound[2], marker.sweeps); err != nil {
			return report, fmt.Errorf("advance supply chain impact owner scope fill verification cursor: %w", err)
		}
	}
	return report, nil
}

func (f SupplyChainImpactOwnerScopeFill) complete(ctx context.Context, beginner db.Beginner, sweeps int64) (bool, error) {
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin supply chain impact owner scope fill completion: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{pgshared.SupplyChainImpactSupportsBackfillVerifyClearSQL, []any{f.markerName(), sweeps}},
		{supplyChainImpactOwnerScopeFillCompleteSQL, []any{f.markerName()}},
	} {
		result, err := tx.ExecContext(ctx, stmt.query, stmt.args...)
		if err != nil {
			return false, fmt.Errorf("complete supply chain impact owner scope fill: %w", err)
		}
		n, err := result.RowsAffected()
		if err != nil {
			return false, fmt.Errorf("count rows of the owner scope fill completion: %w", err)
		}
		if n == 0 {
			return false, nil
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit supply chain impact owner scope fill completion: %w", err)
	}
	return true, nil
}
