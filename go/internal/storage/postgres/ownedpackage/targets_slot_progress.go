// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownedpackage

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factoverlay "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

// ownedPackageSlotProgressQueryTail is the progress-ordered rest of the
// owned-package statement (#9776). It follows the shared head and replaces the
// clock slot with the V/P least recently planned virtual slots, read in the same
// statement because P is only known from T here:
//
//   - reused_slots: the slots already recorded for this window. A repeat
//     reconcile inside one window must reproduce the same plan, because the plan
//     key and run id derive from the truncated clock. Windows compare by start
//     time ($8), never by interval index, so an operator changing scan_interval
//     cannot reorder the stored progress (#9776).
//   - oldest_slots: otherwise the V/P slots with the smallest last_planned_window_start,
//     a missing row ordering first (-1) and virtual_slot breaking ties, so two
//     coordinators that both read "nothing recorded" pick the same set.
//   - slot_pick: the mode and the picked slots. When P exceeds V a window cannot
//     hold whole virtual slots, so the statement keeps the clock predicate and
//     reports clock_fallback.
//
// Binds beyond the clock statement: $5 V, $6 collector instance id, $7
// derivation kind, $8 window start in unix seconds. The final ORDER BY leads with virtual_slot so a read cut by
// LIMIT $2 cuts whole trailing slots. The six head verbs are the same.
const ownedPackageSlotProgressQueryTail = `slotted_targets AS (
  SELECT
    sized_targets.*,
    MOD(key_hash_low24::bigint, slot_count) AS slot_of_key,
    MOD(key_hash_low24::bigint, $5::bigint) AS virtual_slot_of_key
  FROM sized_targets
),
window_stats AS (
  SELECT
    total_targets,
    slot_count,
    MOD($3::bigint, slot_count) AS window_slot
  FROM (
    SELECT
      total_targets,
      %[5]s
    FROM (SELECT COUNT(*) AS total_targets FROM distinct_targets) AS counted_targets
  ) AS sized_stats
),
reused_slots AS (
  SELECT array_agg(reused.virtual_slot::bigint ORDER BY reused.virtual_slot) AS slots
  FROM owned_target_slot_progress AS reused
  WHERE reused.collector_instance_id = $6::text
    AND reused.derivation_kind = $7::text
    AND reused.last_planned_window_start = $8::bigint
),
oldest_slots AS (
  SELECT array_agg(oldest.virtual_slot ORDER BY oldest.virtual_slot) AS slots
  FROM (
    SELECT slots.virtual_slot
    FROM generate_series(0::bigint, $5::bigint - 1) AS slots(virtual_slot)
    LEFT JOIN owned_target_slot_progress AS progress
      ON progress.collector_instance_id = $6::text
     AND progress.derivation_kind = $7::text
     AND progress.virtual_slot = slots.virtual_slot
    ORDER BY COALESCE(progress.last_planned_window_start, -1) ASC, slots.virtual_slot ASC
    LIMIT (SELECT $5::bigint / window_stats.slot_count FROM window_stats)
  ) AS oldest
),
progress_stats AS (
  SELECT MIN(last_planned_window_start) AS oldest_window_start, COUNT(*) AS progress_rows
  FROM owned_target_slot_progress
  WHERE collector_instance_id = $6::text
    AND derivation_kind = $7::text
),
slot_pick AS (
  SELECT
    window_stats.total_targets,
    window_stats.slot_count,
    window_stats.window_slot,
    CASE WHEN window_stats.slot_count > $5::bigint THEN 'clock_fallback'
         WHEN reused_slots.slots IS NOT NULL THEN 'same_bucket_reuse'
         ELSE 'oldest' END AS selection_mode,
    CASE WHEN window_stats.slot_count > $5::bigint THEN ARRAY[]::bigint[]
         ELSE COALESCE(reused_slots.slots, oldest_slots.slots, ARRAY[]::bigint[]) END AS picked_slots,
    progress_stats.oldest_window_start,
    progress_stats.progress_rows
  FROM window_stats
  CROSS JOIN reused_slots
  CROSS JOIN oldest_slots
  CROSS JOIN progress_stats
),
window_targets AS (
  SELECT
    slotted_targets.*,
    COUNT(*) OVER () AS slot_size
  FROM slotted_targets
  CROSS JOIN slot_pick
  WHERE CASE WHEN slot_pick.selection_mode = 'clock_fallback'
        THEN slotted_targets.slot_of_key = slot_pick.window_slot
        ELSE slotted_targets.virtual_slot_of_key = ANY (slot_pick.picked_slots) END
)
SELECT
    window_targets.ecosystem,
    window_targets.package_name,
    window_targets.version,
    window_targets.lockfile,
    window_targets.repository_id,
    window_targets.fact_id,
    window_targets.source_location,
    window_targets.sbt_cross_version,
    window_targets.sbt_binary_artifact,
    window_targets.key_hash_low24,
    slot_pick.total_targets,
    slot_pick.slot_count,
    slot_pick.window_slot,
    COALESCE(window_targets.slot_size, 0) AS slot_size,
    slot_pick.selection_mode,
    array_to_string(slot_pick.picked_slots, ',') AS picked_slots,
    slot_pick.oldest_window_start,
    slot_pick.progress_rows
FROM slot_pick
LEFT JOIN window_targets ON TRUE
ORDER BY window_targets.virtual_slot_of_key ASC, window_targets.target_rank ASC
LIMIT $2
`

// listOwnedPackageDependencySlotProgressQuery renders the progress-ordered
// owned-package statement (#9776) for the same identity and alias modes as
// [listOwnedPackageDependencyTargetsQuery]. Binds: $1 raw package_manager
// values, $2 read limit, $3 rotation bucket, $4 target limit, $5 V, $6
// collector instance id, $7 derivation kind, $8 window start in unix seconds.
func listOwnedPackageDependencySlotProgressQuery(versionSpecific bool, expandAliases bool) string {
	return fmt.Sprintf(ownedPackageSlotQueryHead+ownedPackageSlotProgressQueryTail,
		ownedPackageStatementArgs(versionSpecific, expandAliases)...)
}

// slotProgressColumns holds the four extra columns the progress-ordered
// statement returns beside the clock statement's fourteen.
type slotProgressColumns struct {
	mode              string
	picked            string
	oldestWindowStart sql.NullInt64
	progressRows      int64
}

// ownedPackageSlotProgressSelection turns the scanned progress columns and the
// virtual slot of every returned row into the read's selection: the picked
// slots, the slots admission may advance, and the oldest planned slot age.
func ownedPackageSlotProgressSelection(
	columns slotProgressColumns,
	rowSlots []int,
	window workflow.OwnedPackageDependencyTargetWindow,
	windowStartUnix int64,
	targetLimit int,
) (vulnconfig.OwnedTargetSlotSelection, error) {
	picked, err := parsePickedVirtualSlots(columns.picked)
	if err != nil {
		return vulnconfig.OwnedTargetSlotSelection{}, err
	}
	switch columns.mode {
	case vulnconfig.SlotSelectionOldest, vulnconfig.SlotSelectionSameBucketReuse, vulnconfig.SlotSelectionClockFallback:
	default:
		return vulnconfig.OwnedTargetSlotSelection{}, fmt.Errorf(
			"list owned package dependency targets: statement returned unknown slot selection mode %q", columns.mode)
	}
	selection := vulnconfig.OwnedTargetSlotSelection{
		Mode:         columns.mode,
		PickedSlots:  picked,
		ProgressRows: columns.progressRows,
	}
	if columns.mode != vulnconfig.SlotSelectionClockFallback {
		// The read limit is the target limit plus one lookahead row. A window of
		// exactly L+1 rows is not reader-truncated, yet the derivation drops the
		// lookahead row as budget exhausted, so treat it as truncated: the slot
		// holding that row stays oldest instead of being recorded as planned.
		selection.Truncated = window.Truncated() || (targetLimit > 0 && window.RowsRead > int64(targetLimit))
		selection.AdvanceSlots, selection.HeadTruncated = vulnconfig.ResolveSlotAdvance(picked, rowSlots, selection.Truncated)
	}
	if columns.oldestWindowStart.Valid && columns.progressRows > 0 {
		selection.OldestPlannedWindowStartUnix = columns.oldestWindowStart.Int64
		// Both ends are times, so the age is right whichever scan_interval wrote
		// the oldest row. A row from a window that opened after this one (the
		// last old-width window after a raise) clamps to zero.
		if age := windowStartUnix - columns.oldestWindowStart.Int64; age > 0 {
			selection.OldestSlotAge = time.Duration(age) * time.Second
		}
	}
	return selection, nil
}

// parsePickedVirtualSlots decodes the comma-separated slot list the statement
// returns. The list is the picked slots in ascending order; blank is none.
func parsePickedVirtualSlots(raw string) ([]int, error) {
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	slots := make([]int, 0, len(parts))
	for _, part := range parts {
		slot, err := strconv.Atoi(part)
		if err != nil || slot < 0 || slot >= vulnconfig.OwnedPackageVirtualSlotCount {
			return nil, fmt.Errorf("list owned package dependency targets: statement returned invalid virtual slot %q", part)
		}
		slots = append(slots, slot)
	}
	return slots, nil
}

const (
	// ownedPackageBaseCandidatesScopeParam binds the candidate base generation
	// ids in the derived delta-base query ($1 is the raw package_manager array).
	ownedPackageBaseCandidatesScopeParam = 2
	// ownedPackageActiveDependenciesCloseMarker marks the close of the
	// active_dependencies CTE in both the clock and slot-progress renderings.
	ownedPackageActiveDependenciesCloseMarker = "),\ndistinct_targets AS MATERIALIZED ("
)

// ownedPackageBaseCandidatesActiveQuery is the active-shaped dependency
// candidate query passed through deriveDeltaOverlayBaseQuery (#10007). It
// selects only the envelope fields overlayDeltaBase and facts.OverlayDeltaBase
// need, avoiding full payload decode while pruning to fact_records_code.
const ownedPackageBaseCandidatesActiveQuery = `
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.fact_kind,
    fact.stable_fact_key,
    fact.observed_at,
    COALESCE(fact.payload->>'relative_path', '')
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE (fact.domain_family = 'code' OR fact.domain_family IS NULL)
  AND fact.fact_kind = 'content_entity'
  AND fact.source_system = 'git'
  AND fact.is_tombstone = FALSE
  AND fact.payload->>'entity_type' = 'Variable'
  AND fact.payload->'entity_metadata'->>'config_kind' = 'dependency'
  AND fact.payload->'entity_metadata'->>'package_manager' = ANY($1::text[])
  AND generation.status = 'active'
`

func ownedPackageDeltaOverlayTelemetry() factoverlay.Telemetry {
	return factoverlay.Telemetry{
		Read:      "owned_package_targets",
		Subject:   "owned package target read",
		SpanEvent: "owned_package_targets.delta_union",
	}
}

// buildOwnedPackageWindowQuery builds the clock or slot-progress window
// statement and its bind arguments. When baseFactIDs is empty it returns the
// unchanged fast-path statement; otherwise it appends the surviving base rows
// through deriveOwnedPackageOverlaidQuery under factoverlay.QueryExecMode.
func buildOwnedPackageWindowQuery(
	filter workflow.OwnedPackageDependencyTargetFilter,
	packageManagers []string,
	limit int,
	bucket int64,
	targetLimit int,
	baseFactIDs []string,
) (string, []any, bool, error) {
	query := ListDependencyTargetsQuery(filter.VersionSpecific, filter.ExpandPackageManagerAliases)
	args := []any{
		packageManagers,
		limit,
		bucket,
		targetLimit,
	}
	progressOrdered := filter.SlotProgress.Enabled()
	if progressOrdered {
		query = listOwnedPackageDependencySlotProgressQuery(filter.VersionSpecific, filter.ExpandPackageManagerAliases)
		args = append(args, int64(vulnconfig.OwnedPackageVirtualSlotCount),
			filter.SlotProgress.CollectorInstanceID, filter.SlotProgress.DerivationKind,
			max(filter.SlotProgress.WindowStartUnix, 0))
	}
	if len(baseFactIDs) > 0 {
		overlaid, err := deriveOwnedPackageOverlaidQuery(query, filter.ExpandPackageManagerAliases, len(args)+1)
		if err != nil {
			return "", nil, progressOrdered, err
		}
		query = overlaid
		args = append([]any{factoverlay.QueryExecMode}, append(args, baseFactIDs)...)
	}
	return query, args, progressOrdered, nil
}

// deriveOwnedPackageOverlaidQuery injects a UNION ALL arm into
// active_dependencies for surviving base dependency rows resolved by the
// shared delta overlay (#10007). The arm reads fact_records_code by composite
// primary key (domain_family, fact_id) and keeps the exact downstream ranking,
// hashing, slot sizing, and slot-progress CTE chain intact.
func deriveOwnedPackageOverlaidQuery(activeQuery string, expandAliases bool, baseFactIDParam int) (string, error) {
	switch {
	case baseFactIDParam < 1:
		return "", fmt.Errorf("owned package overlay base fact id placeholder $%d is invalid", baseFactIDParam)
	case factoverlay.PlaceholderUsed(activeQuery, baseFactIDParam):
		return "", fmt.Errorf("owned package overlay base fact id placeholder $%d is already bound", baseFactIDParam)
	case strings.Count(activeQuery, ownedPackageActiveDependenciesCloseMarker) != 1:
		return "", fmt.Errorf("owned package overlay query shape is unsupported")
	}
	replacement := fmt.Sprintf(`UNION ALL
  SELECT
    %[1]s AS ecosystem,
    fact.payload->>'entity_name' AS package_name,
    fact.payload->'entity_metadata'->>'value' AS version,
    COALESCE((fact.payload->'entity_metadata'->>'lockfile') = 'true', FALSE) AS lockfile,
    COALESCE(fact.payload->>'repo_id', '') AS repository_id,
    fact.fact_id,
    COALESCE(fact.payload->'entity_metadata'->>'source_location', '') AS source_location,
    fact.payload->'entity_metadata'->>'sbt_cross_version' AS sbt_cross_version,
    fact.payload->'entity_metadata'->>'sbt_binary_artifact' AS sbt_binary_artifact
  FROM fact_records AS fact
  WHERE (fact.domain_family = 'code' OR fact.domain_family IS NULL)
    AND fact.fact_id = ANY($%[2]d::text[])
%[3]s`, EcosystemExpression(expandAliases), baseFactIDParam, ownedPackageActiveDependenciesCloseMarker)
	return strings.Replace(activeQuery, ownedPackageActiveDependenciesCloseMarker, replacement, 1), nil
}

// readOwnedPackageWindowOverlaid runs the owned-package window read under one
// read-only repeatable-read delta-overlay snapshot (#10007). When no scope is
// delta-active (or no baseline-carrying delta has candidate base rows), zero
// overlay statements execute and the fast-path window query runs unchanged.
func (s Store) readOwnedPackageWindowOverlaid(
	ctx context.Context,
	filter workflow.OwnedPackageDependencyTargetFilter,
	ecosystems []string,
	limit int,
	bucket int64,
	targetLimit int,
) (workflow.OwnedPackageDependencyTargetPage, error) {
	packageManagers := ownedPackageManagerFilterValues(ecosystems, filter.ExpandPackageManagerAliases, filter.IncludeSBTOwnedTargets)
	sink := ownedPackageDeltaOverlayTelemetry()
	var page workflow.OwnedPackageDependencyTargetPage
	err := factoverlay.WithSnapshot(ctx, s.overlayEnv(), func(snapshot *factoverlay.Snapshot) error {
		reader := s
		reader.database = snapshot.Env().DB
		targets, err := snapshot.DeltaTargets(ctx)
		if err != nil {
			factoverlay.RecordFailure(ctx, sink)
			return err
		}
		var baseFactIDs []string
		if baseGenerations, scan := factoverlay.BaseGenerations(targets); scan && len(baseGenerations) > 0 {
			baseFactIDs, err = reader.resolveOwnedPackageBaseFactIDs(ctx, sink, targets, packageManagers, baseGenerations)
			if err != nil {
				return err
			}
		}
		page, err = reader.readOwnedPackageWindow(ctx, filter, packageManagers, limit, bucket, targetLimit, baseFactIDs)
		return err
	})
	return page, err
}

// resolveOwnedPackageBaseFactIDs reads candidate base dependency rows for
// delta-active scopes through factoverlay.DeriveBaseQuery and applies the
// shared factoverlay.Base rule, returning the fact_ids of surviving base rows.
func (s Store) resolveOwnedPackageBaseFactIDs(
	ctx context.Context,
	sink factoverlay.Telemetry,
	targets []factoverlay.Target,
	packageManagers []string,
	baseGenerations []string,
) ([]string, error) {
	baseQuery, err := factoverlay.DeriveBaseQuery(ownedPackageBaseCandidatesActiveQuery, ownedPackageBaseCandidatesScopeParam)
	if err != nil {
		return nil, err
	}
	candidates, err := s.readOwnedPackageBaseCandidates(ctx, baseQuery, packageManagers, baseGenerations)
	if err != nil {
		factoverlay.RecordFailure(ctx, sink)
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	surviving, err := factoverlay.Base(ctx, s.overlayEnv(), sink, targets, nil, candidates)
	if err != nil {
		return nil, err
	}
	factIDs := make([]string, 0, len(surviving))
	for _, env := range surviving {
		factIDs = append(factIDs, env.FactID)
	}
	return factIDs, nil
}

func (s Store) readOwnedPackageBaseCandidates(
	ctx context.Context,
	baseQuery string,
	packageManagers []string,
	baseGenerations []string,
) ([]facts.Envelope, error) {
	rows, err := s.database.QueryContext(ctx, baseQuery, factoverlay.QueryExecMode, packageManagers, baseGenerations)
	if err != nil {
		return nil, fmt.Errorf("read owned package delta base candidates: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var candidates []facts.Envelope
	for rows.Next() {
		var (
			factID, scopeID, generationID, factKind, stableFactKey, relativePath string
			observedAt                                                           time.Time
		)
		if err := rows.Scan(&factID, &scopeID, &generationID, &factKind, &stableFactKey, &observedAt, &relativePath); err != nil {
			return nil, fmt.Errorf("read owned package delta base candidates: %w", err)
		}
		candidates = append(candidates, facts.Envelope{
			FactID:        factID,
			ScopeID:       scopeID,
			GenerationID:  generationID,
			FactKind:      factKind,
			StableFactKey: stableFactKey,
			ObservedAt:    observedAt,
			Payload:       map[string]any{"relative_path": relativePath},
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read owned package delta base candidates: %w", err)
	}
	return candidates, nil
}
