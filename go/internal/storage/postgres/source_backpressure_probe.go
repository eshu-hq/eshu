// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// Bounded per-source claimable signal (#10882 S0 verdict, #11512).
// Both the grouped publication query (sourceClaimableSignalQuery) and the
// claim-hot single-source probe (boundedSourceSignalQuery) share one builder
// and one set of SQL fragments so candidate selection, active-generation
// filtering, parked-wait probing, readiness gating, and aggregate columns
// cannot drift.
//
// Each query materializes candidate_work first against the partial
// claimable-source index (fact_work_items_reducer_claimable_source_idx,
// migration 378), which excludes terminal rows ('succeeded', 'dead_letter',
// 'failed'), and projects payload_source_system once per row so downstream
// CTEs and the outer attribution expression do not re-detoast work.payload.
// The bounded probe splits candidate_work into two UNION ALL arms: an
// explicit-source arm (gated by $4 <> 'unknown') that projects $4::text
// directly, and an 'unknown' arm that projects the trimmed payload
// source_system (empty mapped to NULL) so literal 'unknown' payloads stay
// attributed to 'unknown' instead of falling back to scope.source_system. The
// grouped query uses the sargable non-empty-or-empty lower bound on the leading
// expression key so PostgreSQL picks a single Bitmap Index Scan on the partial
// index.
//
// Both queries then deduplicate (scope_id, generation_id) into
// distinct_work_scopes, probe ingestion_scopes once via the materialized
// candidate_scopes = ANY(ARRAY(...)) lookup, and guard the scope_generations
// LATERAL check with ws.generation_id IS DISTINCT FROM scope.active_generation_id
// so active-generation scopes skip scope_generations lookups altogether.
const (
	sourceClaimablePayloadSourceExpr    = "COALESCE(NULLIF(BTRIM(work.payload->>'source_system'), ''), 'unknown')"
	sourceClaimableAttributedSourceExpr = "COALESCE(NULLIF(BTRIM(work.payload->>'source_system'), ''), NULLIF(BTRIM(scope.source_system), ''), 'unknown')"
	sourceClaimableProjectedSourceExpr  = "COALESCE(work.payload_source_system, NULLIF(BTRIM(scope.source_system), ''), 'unknown')"

	boundedSourceSignalSelectHead      = "SELECT " + sourceClaimableAttributedSourceExpr + " AS source_system,"
	sourceClaimableProjectedSelectHead = "SELECT " + sourceClaimableProjectedSourceExpr + " AS source_system,"
	boundedSourceSignalGroupTail       = "GROUP BY 1\nORDER BY source_system"

	sourceClaimableCandidateColumnsSQL = `  SELECT work.work_item_id,
         work.scope_id,
         work.generation_id,
         work.domain,
         work.status,
         work.payload,
         work.created_at,
         work.reopened_at,`

	sourceClaimableCandidateFromWhereSQL = `  FROM fact_work_items AS work
  WHERE work.stage = 'reducer'
    AND work.status IN ('pending', 'retrying')
    AND (work.visible_at IS NULL OR work.visible_at <= $1)`

	sourceClaimableCandidateScopesCTE = `candidate_scopes AS MATERIALIZED (
  SELECT scope.scope_id,
         scope.active_generation_id,
         scope.source_system
  FROM ingestion_scopes AS scope
  WHERE scope.scope_id = ANY (ARRAY(SELECT DISTINCT scope_id FROM distinct_work_scopes))
)`

	// sourceClaimableActiveScopesBodySQL mirrors activeFactWorkItemsPerRowCTE's
	// active-generation filter once per distinct (scope_id, generation_id).
	// Every row in candidate_work already has stage = 'reducer' and status IN
	// ('pending', 'retrying'), so the stale-generation exclusion depends only
	// on (scope_id, generation_id) and the scope's active generation. Guarding
	// the single LATERAL lookup with ws.generation_id IS DISTINCT FROM
	// scope.active_generation_id skips scope_generations altogether for
	// active-generation rows (relying on fact_work_items.generation_id's FK to
	// scope_generations(generation_id) ON DELETE CASCADE and global uniqueness
	// of generation_id; active-generation rows intentionally omit a redundant
	// scope_generations existence check) while preserving identical row
	// semantics for superseded, newer-pending, and null-active generations.
	sourceClaimableActiveScopesBodySQL = `  LEFT JOIN LATERAL (
    SELECT stale_generation.generation_id,
           stale_generation.status,
           stale_generation.ingested_at,
           active_generation.generation_id AS active_gen_id,
           active_generation.ingested_at AS active_ingested_at
    FROM scope_generations AS stale_generation
    LEFT JOIN scope_generations AS active_generation
      ON active_generation.generation_id = scope.active_generation_id
     AND active_generation.scope_id = scope.scope_id
    WHERE ws.generation_id IS DISTINCT FROM scope.active_generation_id
      AND stale_generation.generation_id = ws.generation_id
      AND stale_generation.scope_id = ws.scope_id
    LIMIT 1
  ) AS gen_check ON TRUE
  WHERE ws.generation_id = scope.active_generation_id
     OR (
       gen_check.generation_id IS NOT NULL
       AND NOT (
         (
           gen_check.active_gen_id IS NOT NULL
           AND ws.generation_id <> scope.active_generation_id
           AND (
             gen_check.ingested_at < gen_check.active_ingested_at
             OR (
               gen_check.ingested_at = gen_check.active_ingested_at
               AND gen_check.generation_id < gen_check.active_gen_id
             )
           )
         )
         OR (
           scope.active_generation_id IS NULL
           AND gen_check.status = 'superseded'
         )
       )
     )`

	sourceClaimableFromSQL = `FROM candidate_work AS work
JOIN active_work_scopes AS scope
  ON scope.scope_id = work.scope_id
 AND scope.generation_id = work.generation_id
` + parkedWaitProbeSQL
)

// sourceClaimableAggregateColumnsSQL holds the four shared signal aggregate
// columns so the grouped publication read and the bounded consult probe
// evaluate the exact same readiness and parked-wait FILTER expressions.
var sourceClaimableAggregateColumnsSQL = "       COALESCE(EXTRACT(EPOCH FROM ($1 - MIN(COALESCE(work.reopened_at, work.created_at)) FILTER (WHERE " + claimableReadySQL + "))), 0) AS oldest_age_seconds,\n" +
	"       COUNT(*) FILTER (WHERE " + claimableReadySQL + ") AS claimable_depth,\n" +
	"       COUNT(*) FILTER (WHERE COALESCE(work.reopened_at, work.created_at) < $2 AND " + claimableReadySQL + ") AS rows_past_engage_age,\n" +
	"       COUNT(*) FILTER (WHERE COALESCE(work.reopened_at, work.created_at) < $3 AND " + claimableReadySQL + ") AS rows_past_release_age"

// buildSourceClaimableSignalQuery assembles either the grouped publication
// query (bounded=false) or the single-source consult probe (bounded=true) from
// the shared CTE, join, readiness-gate, and aggregate fragments.
func buildSourceClaimableSignalQuery(bounded bool) string {
	var candidateWork, distinctScopes, scopeJoin, selectHead, tail string
	if bounded {
		candidateWork = sourceClaimableCandidateColumnsSQL + "\n" +
			"         $4::text AS payload_source_system\n" +
			sourceClaimableCandidateFromWhereSQL + "\n" +
			"    AND $4 <> 'unknown'\n" +
			"    AND " + sourceClaimablePayloadSourceExpr + " = $4\n" +
			"  UNION ALL\n" +
			sourceClaimableCandidateColumnsSQL + "\n" +
			"         NULLIF(BTRIM(work.payload->>'source_system'), '') AS payload_source_system\n" +
			sourceClaimableCandidateFromWhereSQL + "\n" +
			"    AND " + sourceClaimablePayloadSourceExpr + " = 'unknown'"
		distinctScopes = `distinct_work_scopes AS MATERIALIZED (
  SELECT scope_id,
         generation_id,
         BOOL_OR(payload_source_system = $4) AS has_explicit_source
  FROM candidate_work
  GROUP BY scope_id, generation_id
)`
		scopeJoin = `  JOIN candidate_scopes AS scope
    ON scope.scope_id = ws.scope_id
   AND (ws.has_explicit_source OR COALESCE(NULLIF(BTRIM(scope.source_system), ''), 'unknown') = $4)`
		selectHead = "SELECT\n"
		tail = "WHERE " + sourceClaimableProjectedSourceExpr + " = $4\n"
	} else {
		candidateWork = sourceClaimableCandidateColumnsSQL + "\n" +
			"         NULLIF(BTRIM(work.payload->>'source_system'), '') AS payload_source_system\n" +
			sourceClaimableCandidateFromWhereSQL + "\n" +
			"    AND " + sourceClaimablePayloadSourceExpr + " >= ''"
		distinctScopes = `distinct_work_scopes AS MATERIALIZED (
  SELECT DISTINCT scope_id, generation_id
  FROM candidate_work
)`
		scopeJoin = `  JOIN candidate_scopes AS scope
    ON scope.scope_id = ws.scope_id`
		selectHead = sourceClaimableProjectedSelectHead + "\n"
		tail = boundedSourceSignalGroupTail + "\n"
	}
	return "\nWITH candidate_work AS MATERIALIZED (\n" +
		candidateWork + "\n),\n" +
		distinctScopes + ",\n" +
		sourceClaimableCandidateScopesCTE + ",\n" +
		"active_work_scopes AS MATERIALIZED (\n" +
		"  SELECT ws.scope_id,\n" +
		"         ws.generation_id,\n" +
		"         scope.source_system\n" +
		"  FROM distinct_work_scopes AS ws\n" +
		scopeJoin + "\n" +
		sourceClaimableActiveScopesBodySQL + "\n),\n" +
		// claimableReadySQL enumerates gated domains from
		// reducer_claim_readiness_requirements, which the claim path no
		// longer composes (#12918); this probe still needs both lists.
		reducerClaimReadinessRequirementsCTE() + ",\n" +
		reducerClaimReadinessCTEs() + "\n" +
		selectHead +
		sourceClaimableAggregateColumnsSQL + "\n" +
		sourceClaimableFromSQL +
		tail
}

// boundedSourceSignalQuery returns the single-source claimable signal query
// built from the same shared fragments as sourceClaimableSignalQuery.
func boundedSourceSignalQuery() string {
	return buildSourceClaimableSignalQuery(true)
}

// unpreparedSignalArgs prefixes a signal query's arguments with
// pgx.QueryExecModeExec (#11187 R4-3). pgx's default mode caches prepared
// statements, and under plan_cache_mode=auto a generic plan made while
// reducer_waiting_items is analyzed empty keeps its sequential scan of the wait
// table after the table fills, until a statistics update forces a re-plan:
// measured on the 10x seed, the bounded probe went from about 95 ms to 160 ms at
// 1,000 wait rows and 3.9 s at 50,000, the grouped query from about 300 ms to
// 19 s. Planning each run costs 1-2 ms. pgx consumes the mode before binding,
// so the placeholders stay $1... Precedent: internal/query entity search page.
func unpreparedSignalArgs(args ...any) []any {
	return append([]any{pgx.QueryExecModeExec}, args...)
}

// sourceClaimableSignalForSource reads one source's claimable reducer
// signal through the bounded probe, reusing a cached observation younger
// than the configured TTL. A zero TTL reads every time, which is what
// the proofs use for determinism.
func (s *WorkflowControlStore) sourceClaimableSignalForSource(
	ctx context.Context,
	cfg workflow.SourceBackpressureConfig,
	sourceSystem string,
	now time.Time,
) (workflow.SourceQueueSignal, error) {
	if cached, ok := s.cachedBoundedSignal(cfg, sourceSystem, now); ok {
		return cached, nil
	}
	rows, err := s.database.QueryContext(ctx, boundedSourceSignalQuery(), unpreparedSignalArgs(
		now.UTC(), now.UTC().Add(-cfg.EngageAge), now.UTC().Add(-cfg.ReleaseAge), sourceSystem)...)
	if err != nil {
		return workflow.SourceQueueSignal{SourceSystem: sourceSystem}, err
	}
	signal := workflow.SourceQueueSignal{SourceSystem: sourceSystem}
	if rows.Next() {
		var ageSeconds float64
		var depth, pastEngage, pastRelease int64
		if err := rows.Scan(&ageSeconds, &depth, &pastEngage, &pastRelease); err != nil {
			_ = rows.Close()
			return signal, err
		}
		age := time.Duration(ageSeconds * float64(time.Second))
		if age < 0 {
			age = 0
		}
		signal.OldestClaimableAge = age
		signal.ClaimableDepth = depth
		signal.RowsPastEngageAge = pastEngage
		signal.RowsPastReleaseAge = pastRelease
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return signal, err
	}
	_ = rows.Close()
	s.cacheBoundedSignal(cfg, signal, now)
	return signal, nil
}

// sourceSignalsForSources resolves one signal per consult source through
// the bounded probe. A source with no claimable rows reads as zero age
// and zero depth, which never slows on its own (the depth floor).
func (s *WorkflowControlStore) sourceSignalsForSources(
	ctx context.Context,
	cfg workflow.SourceBackpressureConfig,
	sources []string,
	now time.Time,
) (map[string]workflow.SourceQueueSignal, error) {
	signals := make(map[string]workflow.SourceQueueSignal, len(sources))
	for _, source := range sources {
		signal, err := s.sourceClaimableSignalForSource(ctx, cfg, source, now)
		if err != nil {
			return nil, fmt.Errorf("source backpressure signal for %s: %w", source, err)
		}
		signals[source] = signal
	}
	return signals, nil
}

// cachedBoundedSignal serves a per-source observation younger than the
// configured TTL. A zero TTL never serves: the proofs need determinism.
func (s *WorkflowControlStore) cachedBoundedSignal(
	cfg workflow.SourceBackpressureConfig,
	sourceSystem string,
	now time.Time,
) (workflow.SourceQueueSignal, bool) {
	if cfg.SignalCacheTTL <= 0 {
		return workflow.SourceQueueSignal{SourceSystem: sourceSystem}, false
	}
	s.pacingMu.Lock()
	defer s.pacingMu.Unlock()
	entry, ok := s.sourceSingleSignals[sourceSystem]
	if !ok || now.Before(entry.at) || now.Sub(entry.at) >= cfg.SignalCacheTTL {
		return workflow.SourceQueueSignal{SourceSystem: sourceSystem}, false
	}
	return entry.signal, true
}

// cacheBoundedSignal records one per-source observation under the
// configured TTL. A zero TTL records nothing.
func (s *WorkflowControlStore) cacheBoundedSignal(
	cfg workflow.SourceBackpressureConfig,
	signal workflow.SourceQueueSignal,
	now time.Time,
) {
	if cfg.SignalCacheTTL <= 0 {
		return
	}
	s.pacingMu.Lock()
	defer s.pacingMu.Unlock()
	if s.sourceSingleSignals == nil {
		s.sourceSingleSignals = make(map[string]sourceSignalCacheEntry)
	}
	s.sourceSingleSignals[signal.SourceSystem] = sourceSignalCacheEntry{at: now, signal: signal}
}

// sourceSignalCacheEntry is one cached per-source claimable-signal
// observation for the bounded consult probe.
type sourceSignalCacheEntry struct {
	at     time.Time
	signal workflow.SourceQueueSignal
}
