// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	// ReadyMarker names the completion marker
	// stamped once the shadow LIST partition is copied, indexed,
	// delta-drained, and equivalence-verified (#11944 Stage 2B PR4a part 2).
	ReadyMarker = "fact_records_partition_shadow_ready_v1"

	// ContractVersion versions the marker row
	// written upon completion of the shadow partition backfill.
	ContractVersion = "1"

	// DefaultBatchSize bounds rows copied or
	// verified per short keyset transaction.
	DefaultBatchSize = 1000

	// DefaultMaxBatches bounds work units
	// (copy transactions, index builds, delta transactions, verify chunks)
	// one pass commits before yielding.
	DefaultMaxBatches = 25

	// DefaultDeltaBatchSize bounds delta rows
	// replayed per short transaction.
	DefaultDeltaBatchSize = 1000
)

// Leadership serializes shadow-backfill leaders on advisory lock
// (5318, 11945). The pass itself never takes it (the progress-row FOR
// UPDATE serializes concurrent batches, and the pass stays
// MaxOpenConns=1-safe); the scheduled leader takes it before calling
// RunPass. The live test pins the key.
const (
	factRecordsPartitionPhaseCopy        = "copy"
	factRecordsPartitionPhaseIndexes     = "indexes"
	factRecordsPartitionPhaseDeltaDrain  = "delta_drain"
	factRecordsPartitionPhaseValidateFKs = "validate_fks"
	factRecordsPartitionPhaseVerify      = "verify"
	factRecordsPartitionPhaseReady       = "ready"
)

const (
	factRecordsPartitionShadowReadySQL = `
SELECT EXISTS (
    SELECT 1
    FROM fact_records_partition_backfill_markers
    WHERE marker_name = $1
)
`
	seedFactRecordsPartitionProgressSQL = `
INSERT INTO fact_records_partition_backfill_progress (marker_name)
VALUES ($1)
ON CONFLICT (marker_name) DO NOTHING
`
	lockFactRecordsPartitionProgressSQL = `
SELECT phase, cursor_fact_id, rows_copied, deltas_replayed, indexes_built
FROM fact_records_partition_backfill_progress
WHERE marker_name = $1
FOR UPDATE
`
	markShadowReadySQL = `
INSERT INTO fact_records_partition_backfill_markers (marker_name, contract_version, completed_at)
VALUES ($1, $2, NOW())
ON CONFLICT (marker_name) DO NOTHING
`
	currentSchemaSQL       = `SELECT current_schema()`
	shadowParentRelkindSQL = `
SELECT relkind
FROM pg_class
WHERE oid = to_regclass($1)
`
	liveFactRecordsRelkindSQL = `
SELECT relkind
FROM pg_class
WHERE oid = to_regclass(format('%I.%I', current_schema(), 'fact_records'))
`
)

// Config configures one bounded pass of
// RunPass.
type Config struct {
	// BatchSize bounds rows copied or verified per short keyset
	// transaction. Zero selects DefaultBatchSize.
	BatchSize int
	// MaxBatches bounds work units (copy transactions, index builds,
	// delta transactions, verify chunks) one pass commits before
	// yielding. Zero selects DefaultMaxBatches.
	MaxBatches int
	// DeltaBatchSize bounds delta rows replayed per short transaction.
	// Zero selects DefaultDeltaBatchSize.
	DeltaBatchSize int
	// Logger receives phase-flip and completion records. Nil selects
	// slog.Default().
	Logger *slog.Logger
}

// Report summarizes one bounded pass of the
// resumable online shadow-partition backfill.
type Report struct {
	// Phase is the backfill phase reached at the end of the pass:
	// copy, indexes, delta_drain, verify, or ready.
	Phase string
	// RowsCopied counts live rows copied into the shadow parent by
	// this pass.
	RowsCopied int64
	// IndexesBuilt counts secondary indexes (and outbound FKs) built
	// on the shadow by this pass.
	IndexesBuilt int
	// DeltasReplayed counts delta rows consumed by this pass.
	DeltasReplayed int64
	// VerifyChunks counts equivalence chunks compared by this pass.
	VerifyChunks int
	// VerifyMismatches counts chunks that mismatched before repair
	// by this pass.
	VerifyMismatches int
	// Ready reports whether the shadow-ready marker exists.
	Ready bool
	// AlreadyReady reports the marker predated this pass (fast path:
	// one marker query, zero shadow scans).
	AlreadyReady bool
	// MarkedReady reports this pass stamped the marker.
	MarkedReady bool
	// CursorFactID is the active phase cursor at the end of the pass.
	CursorFactID string
}

// partitionShadowTarget names the resolved shadow parent, its leaves, and
// the live schema, after current_schema() auto-detection.
type partitionShadowTarget struct {
	liveSchema   string
	shadowSchema string
	parent       string
	leafPrefix   string
	isolated     bool
}

// qualifiedParent returns the schema-qualified shadow parent relation.
func (t partitionShadowTarget) qualifiedParent() string {
	return fmt.Sprintf("%s.%s", array.QuoteIdentifier(t.shadowSchema), array.QuoteIdentifier(t.parent))
}

// qualifiedLeaf returns the schema-qualified leaf for family.
func (t partitionShadowTarget) qualifiedLeaf(family string) string {
	return fmt.Sprintf("%s.%s", array.QuoteIdentifier(t.shadowSchema), array.QuoteIdentifier(fmt.Sprintf("%s%s", t.leafPrefix, family)))
}

// partitionProgress mirrors one locked progress row.
type partitionProgress struct {
	phase          string
	cursorFactID   string
	rowsCopied     int64
	deltasReplayed int64
	indexesBuilt   int
}

func (c Config) withDefaults() Config {
	if c.BatchSize <= 0 {
		c.BatchSize = DefaultBatchSize
	}
	if c.MaxBatches <= 0 {
		c.MaxBatches = DefaultMaxBatches
	}
	if c.DeltaBatchSize <= 0 {
		c.DeltaBatchSize = DefaultDeltaBatchSize
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	return c
}

// ShadowReady reports whether the
// fact_records_partition_shadow_ready_v1 completion marker has been stamped.
func ShadowReady(ctx context.Context, queryer db.Queryer) (bool, error) {
	if queryer == nil {
		return false, fmt.Errorf("fact_records partition shadow readiness probe requires a queryer")
	}
	rows, err := queryer.QueryContext(ctx, factRecordsPartitionShadowReadySQL, ReadyMarker)
	if err != nil {
		return false, fmt.Errorf("probe fact_records_partition_backfill_markers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, fmt.Errorf("probe fact_records_partition_backfill_markers: %w", err)
		}
		return false, nil
	}
	var ready bool
	if err := rows.Scan(&ready); err != nil {
		return false, fmt.Errorf("scan fact_records_partition_backfill_markers: %w", err)
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("iterate fact_records_partition_backfill_markers: %w", err)
	}
	return ready, nil
}

// RunPass executes one bounded pass of the resumable online
// shadow-partition backfill (#11944 Stage 2B PR4a part 2).
//
// Invariants:
//   - Fast path: when marker fact_records_partition_shadow_ready_v1 already
//     exists, returns AlreadyReady=true, Ready=true in one marker query
//     with zero shadow scans.
//   - Shadow auto-detection: the target resolves from current_schema().
//     On public it is eshu_partition_stage.fact_records (leaves
//     fact_records_<family>); in any other schema it is
//     <schema>.fact_records_partition_shadow (leaves
//     fact_records_partition_shadow_<family>). A missing shadow parent
//     fails closed (migration 517 not applied).
//   - Phase order: copy -> indexes -> delta_drain -> validate_fks ->
//     verify -> ready marker. Each phase advances only forward, except
//     verify returning to delta_drain when deltas arrive mid-sweep
//     (restarting verify from the empty cursor), delta_drain returning to
//     validate_fks once empty, and validate_fks returning to delta_drain
//     when a validation hits 23503 from a concurrent in-flight delete.
//   - Every work unit is one short transaction; concurrent passes converge
//     through the progress-row FOR UPDATE and idempotent DDL/DML.
//   - Fail closed: an unmapped fact_kind literal in a live index predicate,
//     an unexpected kind-less index, a non-PK unique index, a truncated
//     index-name collision, or a verify mismatch that a chunk re-copy
//     cannot repair aborts the pass with an error instead of stamping
//     ready.
func RunPass(
	ctx context.Context,
	database db.ExecQueryer,
	cfg Config,
) (Report, error) {
	if database == nil {
		return Report{}, fmt.Errorf("fact_records partition shadow backfill requires a database")
	}
	cfg = cfg.withDefaults()

	ready, err := ShadowReady(ctx, database)
	if err != nil {
		return Report{}, err
	}
	if ready {
		return Report{
			Phase:        factRecordsPartitionPhaseReady,
			Ready:        true,
			AlreadyReady: true,
		}, nil
	}

	beginner, ok := database.(db.Beginner)
	if !ok {
		return Report{}, fmt.Errorf("fact_records partition shadow backfill requires a transaction beginner")
	}

	target, err := resolvePartitionShadowTarget(ctx, database)
	if err != nil {
		return Report{}, err
	}

	runner := &partitionBackfillRunner{
		beginner: beginner,
		database: database,
		target:   target,
		config:   cfg,
	}
	var report Report
	units := 0
	for units < cfg.MaxBatches {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		done, phase, err := runner.runUnit(ctx, &report)
		if err != nil {
			return report, err
		}
		report.Phase = phase
		units++
		if done {
			break
		}
	}
	return report, nil
}

// partitionBackfillRunner carries the resolved per-pass backfill state.
type partitionBackfillRunner struct {
	beginner db.Beginner
	database db.ExecQueryer
	target   partitionShadowTarget
	config   Config
	indexes  []partitionShadowLiveIndex
	loaded   bool
}

// runUnit executes one bounded work unit of the active phase and reports
// whether the pass is complete (marker stamped) plus the end-of-unit phase.
func (r *partitionBackfillRunner) runUnit(ctx context.Context, report *Report) (bool, string, error) {
	progress, err := r.loadProgress(ctx)
	if err != nil {
		return false, "", err
	}
	switch progress.phase {
	case factRecordsPartitionPhaseCopy:
		return r.runCopyUnit(ctx, report)
	case factRecordsPartitionPhaseIndexes:
		return r.runIndexUnit(ctx, report)
	case factRecordsPartitionPhaseDeltaDrain:
		return r.runDeltaUnit(ctx, report)
	case factRecordsPartitionPhaseValidateFKs:
		return r.runValidateFKsUnit(ctx, report)
	case factRecordsPartitionPhaseVerify:
		return r.runVerifyUnit(ctx, report)
	default:
		return false, "", fmt.Errorf("fact_records partition shadow backfill: unexpected phase %q", progress.phase)
	}
}

// loadProgress seeds and reads (without locking) the progress row to route
// one work unit; each unit re-locks it inside its own transaction.
func (r *partitionBackfillRunner) loadProgress(ctx context.Context) (partitionProgress, error) {
	tx, err := r.beginner.Begin(ctx)
	if err != nil {
		return partitionProgress{}, fmt.Errorf("begin fact_records partition progress probe: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	progress, err := loadAndLockPartitionProgress(ctx, tx)
	if err != nil {
		return partitionProgress{}, err
	}
	if err := tx.Commit(); err != nil {
		return partitionProgress{}, fmt.Errorf("commit fact_records partition progress probe: %w", err)
	}
	return progress, nil
}

func loadAndLockPartitionProgress(ctx context.Context, tx db.Transaction) (partitionProgress, error) {
	if _, err := tx.ExecContext(ctx, seedFactRecordsPartitionProgressSQL, ReadyMarker); err != nil {
		return partitionProgress{}, fmt.Errorf("seed fact_records_partition_backfill_progress: %w", err)
	}
	rows, err := tx.QueryContext(ctx, lockFactRecordsPartitionProgressSQL, ReadyMarker)
	if err != nil {
		return partitionProgress{}, fmt.Errorf("lock fact_records_partition_backfill_progress: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return partitionProgress{}, fmt.Errorf("lock fact_records_partition_backfill_progress: %w", err)
		}
		return partitionProgress{}, fmt.Errorf("lock fact_records_partition_backfill_progress: missing progress row")
	}
	var progress partitionProgress
	if err := rows.Scan(&progress.phase, &progress.cursorFactID, &progress.rowsCopied, &progress.deltasReplayed, &progress.indexesBuilt); err != nil {
		return partitionProgress{}, fmt.Errorf("scan fact_records_partition_backfill_progress: %w", err)
	}
	if err := rows.Err(); err != nil {
		return partitionProgress{}, fmt.Errorf("iterate fact_records_partition_backfill_progress: %w", err)
	}
	return progress, nil
}

// resolvePartitionShadowTarget auto-detects the shadow parent from
// current_schema() and fails closed when migration 517 has not applied or
// live fact_records is already partitioned (post-cutover without a marker
// is not a state the backfill can converge from).
func resolvePartitionShadowTarget(ctx context.Context, queryer db.Queryer) (partitionShadowTarget, error) {
	var schema string
	rows, err := queryer.QueryContext(ctx, currentSchemaSQL)
	if err != nil {
		return partitionShadowTarget{}, fmt.Errorf("read current_schema for partition shadow target: %w", err)
	}
	func() {
		defer func() { _ = rows.Close() }()
		if !rows.Next() {
			err = fmt.Errorf("read current_schema for partition shadow target: no row")
			return
		}
		err = rows.Scan(&schema)
	}()
	if err != nil {
		return partitionShadowTarget{}, err
	}
	if rows.Err() != nil {
		return partitionShadowTarget{}, fmt.Errorf("iterate current_schema for partition shadow target: %w", rows.Err())
	}
	if schema == "" {
		return partitionShadowTarget{}, fmt.Errorf("read current_schema for partition shadow target: blank schema")
	}

	var liveRelkind string
	liveRows, err := queryer.QueryContext(ctx, liveFactRecordsRelkindSQL)
	if err != nil {
		return partitionShadowTarget{}, fmt.Errorf("probe live fact_records relkind: %w", err)
	}
	func() {
		defer func() { _ = liveRows.Close() }()
		if !liveRows.Next() {
			err = fmt.Errorf("probe live fact_records relkind: no row (migration 517 requires fact_records)")
			return
		}
		err = liveRows.Scan(&liveRelkind)
	}()
	if err != nil {
		return partitionShadowTarget{}, err
	}
	if err := liveRows.Err(); err != nil {
		return partitionShadowTarget{}, fmt.Errorf("iterate live fact_records relkind: %w", liveRows.Err())
	}
	if liveRelkind == "p" {
		return partitionShadowTarget{}, fmt.Errorf("fact_records is already partitioned: shadow backfill cannot converge post-cutover without a ready marker")
	}

	target := partitionShadowTarget{liveSchema: schema}
	if schema == "public" {
		target.shadowSchema = "eshu_partition_stage"
		target.parent = "fact_records"
		target.leafPrefix = "fact_records_"
	} else {
		target.shadowSchema = schema
		target.parent = "fact_records_partition_shadow"
		target.leafPrefix = "fact_records_partition_shadow_"
		target.isolated = true
	}
	qualified := array.QuoteIdentifier(target.shadowSchema) + "." + array.QuoteIdentifier(target.parent)
	relRows, err := queryer.QueryContext(ctx, shadowParentRelkindSQL, target.shadowSchema+"."+target.parent)
	if err != nil {
		return partitionShadowTarget{}, fmt.Errorf("probe shadow parent %s: %w", qualified, err)
	}
	defer func() { _ = relRows.Close() }()
	if !relRows.Next() {
		if err := relRows.Err(); err != nil {
			return partitionShadowTarget{}, fmt.Errorf("probe shadow parent %s: %w", qualified, err)
		}
		return partitionShadowTarget{}, fmt.Errorf("shadow parent %s is missing: apply migration 517 before the backfill", qualified)
	}
	var relkind string
	if err := relRows.Scan(&relkind); err != nil {
		return partitionShadowTarget{}, fmt.Errorf("scan shadow parent %s relkind: %w", qualified, err)
	}
	if err := relRows.Err(); err != nil {
		return partitionShadowTarget{}, fmt.Errorf("iterate shadow parent %s relkind: %w", qualified, err)
	}
	if relkind != "p" {
		return partitionShadowTarget{}, fmt.Errorf("shadow parent %s has relkind %q, want 'p' (migration 517 not applied)", qualified, relkind)
	}
	return target, nil
}
