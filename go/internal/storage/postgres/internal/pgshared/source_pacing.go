// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// ClaimableReadySQL is the per-row takeability test the signal aggregates
// filter on: a row the claim's own readiness gate refuses is not takeable,
// so it is neither backlog nor lag the paced intake can clear. A row parked
// in reducer_waiting_items is not takeable either: it waits on a dependency
// the paced intake cannot deliver. The test is the wait row itself (the
// lateral probe in the queries' FROM), not a failure_class or timestamp
// shortcut.
var ClaimableReadySQL = fmt.Sprintf("((work.domain NOT IN (SELECT domain FROM reducer_claim_readiness_domains)\n            OR %s)\n           AND parked_wait.parked IS NULL)",
	ReducerClaimReadinessGateSQL("work", "readiness_req", "readiness_phase"))

// ParkedWaitProbeSQL is the one wait-row probe the signal queries join: at
// most one lookup per scanned retrying row, none for any other status.
const ParkedWaitProbeSQL = `LEFT JOIN LATERAL (
  SELECT TRUE AS parked
  FROM reducer_waiting_items AS wait
  WHERE work.status = 'retrying'
    AND wait.work_item_id = work.work_item_id
  LIMIT 1
) AS parked_wait ON TRUE
`

// SourceClaimableSignalQuery reads the per-source claimable reducer signal
// in one grouped statement: for every source system, the age of its oldest
// claimable outstanding reducer row and its claimable depth.
var SourceClaimableSignalQuery = BuildSourceClaimableSignalQuery(false)

// SourceBackpressureLatchQuery reads every reducer-source latch row. The
// row set is bounded by the source-system count, so one read serves every
// consult; a missing row reads as disengaged.
const SourceBackpressureLatchQuery = `
SELECT domain, engaged, engaged_at
FROM workflow_claim_pacing
WHERE signal = 'reducer_source'
`

// SourceLatchState is one source's shared hysteresis row: whether slowing
// is engaged and since when. A missing row reads as disengaged.
type SourceLatchState struct {
	Engaged   bool
	EngagedAt time.Time
}

// EngagedFor is how long a latch engagement has run at now. A disengaged or
// unstamped latch reports zero, so Stuck only trips on a real overdue
// engagement.
func EngagedFor(latch SourceLatchState, now time.Time) time.Duration {
	if latch.Engaged && !latch.EngagedAt.IsZero() && now.After(latch.EngagedAt) {
		return now.Sub(latch.EngagedAt)
	}
	return 0
}

// ReadSourceBackpressureLatches reads every reducer-source latch row on a
// read-only queryer for status publication.
func ReadSourceBackpressureLatches(
	ctx context.Context,
	queryer db.Queryer,
) (map[string]SourceLatchState, error) {
	rows, err := queryer.QueryContext(ctx, SourceBackpressureLatchQuery)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	latches := make(map[string]SourceLatchState)
	for rows.Next() {
		var domain string
		var engaged bool
		var at sql.NullTime
		if err := rows.Scan(&domain, &engaged, &at); err != nil {
			return nil, err
		}
		row := SourceLatchState{Engaged: engaged}
		if at.Valid {
			row.EngagedAt = at.Time
		}
		latches[domain] = row
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return latches, nil
}

// Bounded per-source claimable signal (#10882 S0 verdict, #11512).
// Both the grouped publication query (SourceClaimableSignalQuery) and the
// claim-hot single-source probe (BoundedSourceSignalQuery) share one builder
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
	SourceClaimablePayloadSourceExpr    = "COALESCE(NULLIF(BTRIM(work.payload->>'source_system'), ''), 'unknown')"
	SourceClaimableAttributedSourceExpr = "COALESCE(NULLIF(BTRIM(work.payload->>'source_system'), ''), NULLIF(BTRIM(scope.source_system), ''), 'unknown')"
	SourceClaimableProjectedSourceExpr  = "COALESCE(work.payload_source_system, NULLIF(BTRIM(scope.source_system), ''), 'unknown')"

	BoundedSourceSignalSelectHead      = "SELECT " + SourceClaimableAttributedSourceExpr + " AS source_system,"
	SourceClaimableProjectedSelectHead = "SELECT " + SourceClaimableProjectedSourceExpr + " AS source_system,"
	BoundedSourceSignalGroupTail       = "GROUP BY 1\nORDER BY source_system"

	SourceClaimableCandidateColumnsSQL = `  SELECT work.work_item_id,
         work.scope_id,
         work.generation_id,
         work.domain,
         work.status,
         work.payload,
         work.created_at,
         work.reopened_at,`

	SourceClaimableCandidateFromWhereSQL = `  FROM fact_work_items AS work
  WHERE work.stage = 'reducer'
    AND work.status IN ('pending', 'retrying')
    AND (work.visible_at IS NULL OR work.visible_at <= $1)`

	SourceClaimableCandidateScopesCTE = `candidate_scopes AS MATERIALIZED (
  SELECT scope.scope_id,
         scope.active_generation_id,
         scope.source_system
  FROM ingestion_scopes AS scope
  WHERE scope.scope_id = ANY (ARRAY(SELECT DISTINCT scope_id FROM distinct_work_scopes))
)`

	// SourceClaimableActiveScopesBodySQL mirrors activeFactWorkItemsPerRowCTE's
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
	SourceClaimableActiveScopesBodySQL = `  LEFT JOIN LATERAL (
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

	SourceClaimableFromSQL = `FROM candidate_work AS work
JOIN active_work_scopes AS scope
  ON scope.scope_id = work.scope_id
 AND scope.generation_id = work.generation_id
` + ParkedWaitProbeSQL
)

// SourceClaimableAggregateColumnsSQL holds the four shared signal aggregate
// columns so the grouped publication read and the bounded consult probe
// evaluate the exact same readiness and parked-wait FILTER expressions.
var SourceClaimableAggregateColumnsSQL = "       COALESCE(EXTRACT(EPOCH FROM ($1 - MIN(COALESCE(work.reopened_at, work.created_at)) FILTER (WHERE " + ClaimableReadySQL + "))), 0) AS oldest_age_seconds,\n" +
	"       COUNT(*) FILTER (WHERE " + ClaimableReadySQL + ") AS claimable_depth,\n" +
	"       COUNT(*) FILTER (WHERE COALESCE(work.reopened_at, work.created_at) < $2 AND " + ClaimableReadySQL + ") AS rows_past_engage_age,\n" +
	"       COUNT(*) FILTER (WHERE COALESCE(work.reopened_at, work.created_at) < $3 AND " + ClaimableReadySQL + ") AS rows_past_release_age"

// BuildSourceClaimableSignalQuery assembles either the grouped publication
// query (bounded=false) or the single-source consult probe (bounded=true) from
// the shared CTE, join, readiness-gate, and aggregate fragments.
func BuildSourceClaimableSignalQuery(bounded bool) string {
	var candidateWork, distinctScopes, scopeJoin, selectHead, tail string
	if bounded {
		candidateWork = SourceClaimableCandidateColumnsSQL + "\n" +
			"         $4::text AS payload_source_system\n" +
			SourceClaimableCandidateFromWhereSQL + "\n" +
			"    AND $4 <> 'unknown'\n" +
			"    AND " + SourceClaimablePayloadSourceExpr + " = $4\n" +
			"  UNION ALL\n" +
			SourceClaimableCandidateColumnsSQL + "\n" +
			"         NULLIF(BTRIM(work.payload->>'source_system'), '') AS payload_source_system\n" +
			SourceClaimableCandidateFromWhereSQL + "\n" +
			"    AND " + SourceClaimablePayloadSourceExpr + " = 'unknown'"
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
		tail = "WHERE " + SourceClaimableProjectedSourceExpr + " = $4\n"
	} else {
		candidateWork = SourceClaimableCandidateColumnsSQL + "\n" +
			"         NULLIF(BTRIM(work.payload->>'source_system'), '') AS payload_source_system\n" +
			SourceClaimableCandidateFromWhereSQL + "\n" +
			"    AND " + SourceClaimablePayloadSourceExpr + " >= ''"
		distinctScopes = `distinct_work_scopes AS MATERIALIZED (
  SELECT DISTINCT scope_id, generation_id
  FROM candidate_work
)`
		scopeJoin = `  JOIN candidate_scopes AS scope
    ON scope.scope_id = ws.scope_id`
		selectHead = SourceClaimableProjectedSelectHead + "\n"
		tail = BoundedSourceSignalGroupTail + "\n"
	}
	return "\nWITH candidate_work AS MATERIALIZED (\n" +
		candidateWork + "\n),\n" +
		distinctScopes + ",\n" +
		SourceClaimableCandidateScopesCTE + ",\n" +
		"active_work_scopes AS MATERIALIZED (\n" +
		"  SELECT ws.scope_id,\n" +
		"         ws.generation_id,\n" +
		"         scope.source_system\n" +
		"  FROM distinct_work_scopes AS ws\n" +
		scopeJoin + "\n" +
		SourceClaimableActiveScopesBodySQL + "\n),\n" +
		// ClaimableReadySQL enumerates gated domains from
		// reducer_claim_readiness_domains, the same list the claim gate
		// composes (#12918, #12919); the per-keyspace requirements list is
		// not needed here.
		ReducerClaimReadinessCTEs() + "\n" +
		selectHead +
		SourceClaimableAggregateColumnsSQL + "\n" +
		SourceClaimableFromSQL +
		tail
}

// BoundedSourceSignalQuery returns the single-source claimable signal query
// built from the same shared fragments as SourceClaimableSignalQuery.
func BoundedSourceSignalQuery() string {
	return BuildSourceClaimableSignalQuery(true)
}

// UnpreparedSignalArgs prefixes a signal query's arguments with
// pgx.QueryExecModeExec (#11187 R4-3). pgx's default mode caches prepared
// statements, and under plan_cache_mode=auto a generic plan made while
// reducer_waiting_items is analyzed empty keeps its sequential scan of the wait
// table after the table fills, until a statistics update forces a re-plan:
// measured on the 10x seed, the bounded probe went from about 95 ms to 160 ms at
// 1,000 wait rows and 3.9 s at 50,000, the grouped query from about 300 ms to
// 19 s. Planning each run costs 1-2 ms. pgx consumes the mode before binding,
// so the placeholders stay $1... Precedent: internal/query entity search page.
func UnpreparedSignalArgs(args ...any) []any {
	return append([]any{pgx.QueryExecModeExec}, args...)
}
