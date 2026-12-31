// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

const (
	scopeCountsQuery = `
SELECT status, COUNT(*) AS count
FROM ingestion_scopes
GROUP BY status
ORDER BY status
`
	// generationCountsQuery counts scope_generations by status while excluding
	// superseded failed generations and >7d abandoned never-activated failed
	// generations on vulnerability_intelligence or non-selected repository
	// scopes with no live work (#13681). $1 is asOf.
	generationCountsQuery = `
WITH failed_generations AS MATERIALIZED (
  SELECT scope_id, generation_id, ingested_at, activated_at
  FROM scope_generations
  WHERE status = 'failed'
)
SELECT status, count
FROM (
  SELECT status, COUNT(*) AS count
  FROM scope_generations
  WHERE status <> 'failed'
  GROUP BY status
  UNION ALL
  SELECT 'failed'::text AS status, COUNT(*) AS count
  FROM failed_generations AS sg
  JOIN LATERAL (
    SELECT scope_id, scope_kind, active_generation_id
    FROM ingestion_scopes
    WHERE scope_id = sg.scope_id
    LIMIT 1
  ) AS s ON TRUE
  LEFT JOIN scope_generations AS active_gen
    ON active_gen.scope_id = s.scope_id
   AND active_gen.generation_id = s.active_generation_id
  WHERE NOT (
      (
        active_gen.generation_id IS NOT NULL
        AND sg.generation_id <> s.active_generation_id
        AND (
          sg.ingested_at < active_gen.ingested_at
          OR (sg.ingested_at = active_gen.ingested_at AND sg.generation_id < active_gen.generation_id)
        )
      )
      OR (
        s.active_generation_id IS NULL
        AND sg.activated_at IS NULL
        AND sg.ingested_at < $1::timestamptz - INTERVAL '7 days'
        AND (
          s.scope_kind = 'vulnerability_intelligence'
          OR (
            s.scope_kind = 'repository'
            AND EXISTS (SELECT 1 FROM repository_selection_observations AS sel WHERE sel.scope_id = s.scope_id AND sel.state <> 'selected')
            AND NOT EXISTS (SELECT 1 FROM repository_selection_observations AS sel WHERE sel.scope_id = s.scope_id AND sel.state = 'selected')
          )
        )
        AND NOT EXISTS (
          SELECT 1 FROM fact_work_items AS live
          WHERE live.generation_id = sg.generation_id
            AND live.status IN ('pending', 'claimed', 'running', 'retrying')
        )
      )
    )
  HAVING COUNT(*) > 0
) AS generation_counts
ORDER BY status
`
	// repositorySelectionCountsQuery aggregates the live repository
	// selection observations by state and upstream probe verdict (#8454):
	// one row per (state, classification), unclassified while no probe has
	// reported. A single sequential pass over a table sized by scope count
	// times selector, the same shape as the scope and generation counts
	// above; EXPLAIN at the 802-scope QA shape is a 0.2 ms sequential scan
	// because the table fits in tens of buffers.
	repositorySelectionCountsQuery = `
SELECT state, COALESCE(upstream_classification, 'unclassified') AS classification, COUNT(*) AS count
FROM repository_selection_observations
WHERE evaluated_at + make_interval(secs => liveness_window_seconds) >= $1
GROUP BY 1, 2
ORDER BY 1, 2
`
	// ProducerActivityQuery reads producer activity for the status snapshot.
	ProducerActivityQuery = `
SELECT TRUE AS has_active_or_pending_generation,
       GREATEST(
         EXTRACT(
           EPOCH FROM (
             $1 - GREATEST(
               observed_at,
               ingested_at,
               COALESCE(activated_at, observed_at)
             )
           )
         ),
         0
       ) AS latest_generation_age_seconds
FROM scope_generations
WHERE status IN ('pending', 'active')
ORDER BY GREATEST(observed_at, ingested_at, COALESCE(activated_at, observed_at)) DESC
LIMIT 1
`
	// GenerationTransitionsQuery selects the five most recent generation
	// transitions inside a MATERIALIZED CTE over scope_generations before
	// joining ingestion_scopes (#11992). Because scope_generations.scope_id
	// carries a NOT NULL foreign key to ingestion_scopes(scope_id) (PK), every
	// row in top_generations matches exactly one scope row, so bounding to 5
	// rows before the join preserves output semantics while keeping the sort a
	// bounded top-N heapsort over scope_generations and probing
	// ingestion_scopes only for the five winners.
	GenerationTransitionsQuery = `
WITH top_generations AS MATERIALIZED (
  SELECT generation.scope_id,
         generation.generation_id,
         generation.status,
         generation.trigger_kind,
         generation.freshness_hint,
         generation.observed_at,
         generation.activated_at,
         generation.superseded_at,
         COALESCE(generation.superseded_at, generation.activated_at, generation.ingested_at, generation.observed_at) AS transition_at
  FROM scope_generations AS generation
  WHERE generation.status IN ('active', 'superseded')
     OR generation.activated_at IS NOT NULL
     OR generation.superseded_at IS NOT NULL
  ORDER BY COALESCE(generation.superseded_at, generation.activated_at, generation.ingested_at, generation.observed_at) DESC,
           generation.scope_id ASC,
           generation.generation_id ASC
  LIMIT 5
)
SELECT generation.scope_id,
       generation.generation_id,
       generation.status,
       generation.trigger_kind,
       COALESCE(generation.freshness_hint, '') AS freshness_hint,
       generation.observed_at,
       generation.activated_at,
       generation.superseded_at,
       COALESCE(scope.active_generation_id, '') AS current_active_generation_id
FROM top_generations AS generation
JOIN ingestion_scopes AS scope
  ON scope.scope_id = generation.scope_id
ORDER BY generation.transition_at DESC,
         generation.scope_id ASC,
         generation.generation_id ASC
`
	// StageCountsSelect counts active work items by stage and status.
	StageCountsSelect = `SELECT stage, status, COUNT(*) AS count
FROM active_fact_work_items
GROUP BY stage, status`
	// StageCountsOrder is StageCountsSelect's result order.
	StageCountsOrder = `stage, status`
	// DomainBacklogCTEs builds the per-domain fact backlog and the
	// shared-projection backlog; it needs active_fact_work_items earlier in the
	// same WITH list.
	DomainBacklogCTEs = `fact_domain_backlogs AS (
  SELECT domain,
         COUNT(*) FILTER (WHERE status IN ('pending', 'claimed', 'running', 'retrying')) AS outstanding_count,
         COUNT(*) FILTER (WHERE status IN ('claimed', 'running')) AS in_flight_count,
         COUNT(*) FILTER (WHERE status = 'retrying') AS retrying_count,
         COUNT(*) FILTER (WHERE status = 'dead_letter') AS dead_letter_count,
         COUNT(*) FILTER (WHERE status = 'failed') AS failed_count,
         GREATEST(
           COALESCE(
             EXTRACT(
               EPOCH FROM (
                 $1 - (
                   MIN(COALESCE(reopened_at, created_at))
                     FILTER (WHERE status IN ('pending', 'claimed', 'running', 'retrying'))
                 )
               )
             ),
             0
           ),
           0
         ) AS oldest_outstanding_age_seconds
  FROM active_fact_work_items
  WHERE status IN ('pending', 'claimed', 'running', 'retrying', 'dead_letter', 'failed')
  GROUP BY domain
  HAVING COUNT(*) FILTER (WHERE status IN ('pending', 'claimed', 'running', 'retrying', 'dead_letter', 'failed')) > 0
),
shared_projection_active_leases AS (
  SELECT projection_domain AS domain,
         COUNT(*) AS in_flight_count
  FROM shared_projection_partition_leases
  WHERE lease_owner IS NOT NULL
    AND lease_expires_at IS NOT NULL
    AND lease_expires_at > $1
  GROUP BY projection_domain
),
-- Only pending intents or a live lease can produce a shared projection
-- backlog row, so read pending intents once instead of joining every intent
-- row (completed rows accumulate into the hundreds of thousands; #6794).
-- A reopened intent ages from its reopen (#9320, migration 245), the same
-- COALESCE(reopened_at, created_at) definition as the fact work item backlog
-- (#9292); created_at stays the intent's acceptance epoch (#7323).
shared_projection_pending AS (
  SELECT projection_domain AS domain,
         COUNT(*) AS outstanding_count,
         MIN(COALESCE(reopened_at, created_at)) AS oldest_created_at
  FROM shared_projection_intents
  WHERE completed_at IS NULL
  GROUP BY projection_domain
),
shared_projection_domain_backlogs AS (
  SELECT COALESCE(pending.domain, active.domain) AS domain,
         -- A live-lease domain with no pending intent has zero outstanding
         -- intents. The pre-#6794 LEFT JOIN counted the null-extended row of
         -- a lease-only domain as one phantom pending intent.
         COALESCE(pending.outstanding_count, 0) AS outstanding_count,
         COALESCE(active.in_flight_count, 0) AS in_flight_count,
         0::BIGINT AS retrying_count,
         0::BIGINT AS dead_letter_count,
         0::BIGINT AS failed_count,
         GREATEST(
           COALESCE(EXTRACT(EPOCH FROM ($1 - pending.oldest_created_at)), 0),
           0
         ) AS oldest_outstanding_age_seconds
  FROM shared_projection_pending AS pending
  FULL OUTER JOIN shared_projection_active_leases AS active
    ON active.domain = pending.domain
)`
	// DomainBacklogSelect merges the fact and shared-projection backlogs.
	DomainBacklogSelect = `SELECT domain,
       SUM(outstanding_count) AS outstanding_count,
       SUM(in_flight_count) AS in_flight_count,
       SUM(retrying_count) AS retrying_count,
       SUM(dead_letter_count) AS dead_letter_count,
       SUM(failed_count) AS failed_count,
       MAX(oldest_outstanding_age_seconds) AS oldest_outstanding_age_seconds
FROM (
  SELECT * FROM fact_domain_backlogs
  UNION ALL
  SELECT * FROM shared_projection_domain_backlogs
) AS domain_backlogs
GROUP BY domain
HAVING SUM(outstanding_count) + SUM(in_flight_count) + SUM(retrying_count) + SUM(dead_letter_count) + SUM(failed_count) > 0`
	// DomainBacklogOrder is DomainBacklogSelect's result order.
	DomainBacklogOrder = `outstanding_count DESC, oldest_outstanding_age_seconds DESC, domain ASC`
	// queueSnapshotLiveCounts are the queue snapshot's live-status counts;
	// QueueSnapshotSelect and ActiveWorkSummaryQueueSelect share them.
	queueSnapshotLiveCounts = `       COUNT(*) FILTER (WHERE status IN ('pending', 'claimed', 'running', 'retrying')) AS outstanding_count,
       COUNT(*) FILTER (WHERE status = 'pending') AS pending_count,
       COUNT(*) FILTER (WHERE status IN ('claimed', 'running')) AS in_flight_count,
       COUNT(*) FILTER (WHERE status = 'retrying') AS retrying_count,
`
	// queueSnapshotTail is the rest of the queue snapshot after succeeded_count.
	queueSnapshotTail = `       COUNT(*) FILTER (WHERE status = 'dead_letter') AS dead_letter_count,
       COUNT(*) FILTER (WHERE status = 'failed') AS failed_count,
	   EXISTS (
	     SELECT 1
	     FROM cross_scope_completion_upgrade_markers
	     WHERE marker_name = 'provenance_edge_identity_upgrade_096'
	   ) AS provenance_edge_identity_upgrade_applied,
	   COUNT(*) FILTER (
	     WHERE provenance_edge_identity_upgrade_required
	       AND stage = 'reducer'
	       AND domain IN ('package_source_correlation', 'container_image_identity')
	       AND status IN ('pending', 'claimed', 'running', 'retrying')
	   ) AS provenance_edge_identity_upgrade_required,
       GREATEST(
         COALESCE(
           EXTRACT(
             EPOCH FROM (
               $1 - (
                 MIN(COALESCE(reopened_at, created_at))
                   FILTER (WHERE status IN ('pending', 'claimed', 'running', 'retrying'))
               )
             )
           ),
           0
         ),
         0
       ) AS oldest_outstanding_age_seconds,
       COUNT(*) FILTER (
         WHERE status IN ('claimed', 'running')
           AND claim_until IS NOT NULL
           AND claim_until < $1
       ) AS overdue_claim_count
FROM active_fact_work_items`
	// QueueSnapshotSelect aggregates the active work-item queue into one row.
	QueueSnapshotSelect = `SELECT (SELECT COUNT(*) FROM fact_work_items) AS total_count,
` + queueSnapshotLiveCounts + `       COUNT(*) FILTER (WHERE status = 'succeeded') AS succeeded_count,
` + queueSnapshotTail
)

// statusReadinessSchemaQuery verifies the v1 baseline receipts plus the
// required status schema in one bounded query (Wave 2A squash, C8):
// 001 full OR deferred satisfies 001; 002 is required only in the public
// schema; 003 (LatestStatusReadinessMigration) is always required; and
// the required-schema catalog probe still holds. The retired 514
// fallback and 515-517b deferral probe are gone: the baseline ships
// fact_records partitioned with domain_family NOT NULL.
var statusReadinessSchemaQuery = `
WITH required_status_schema AS (
  SELECT scopes.scope_id, work_items.status,
         work_items.provenance_edge_identity_upgrade_required
  FROM ingestion_scopes AS scopes
  CROSS JOIN fact_work_items AS work_items
  LIMIT 0
)
SELECT (
  EXISTS (
    SELECT 1 FROM eshu_schema_migrations
    WHERE path = $1 AND variant = 'full' AND checksum_sha256 = $2
  ) OR EXISTS (
    SELECT 1 FROM eshu_schema_migrations
    WHERE path = $1 AND variant = 'deferred' AND checksum_sha256 = $3
  )
) AND (
  current_schema() <> 'public' OR EXISTS (
    SELECT 1 FROM eshu_schema_migrations
    WHERE path = $4 AND variant = 'full' AND checksum_sha256 = $5
  )
) AND EXISTS (
  SELECT 1 FROM eshu_schema_migrations
  WHERE path = $6 AND variant = 'full' AND checksum_sha256 = $7
) AND NOT EXISTS (SELECT 1 FROM required_status_schema)
`

// StatusReadinessMigration is one migration receipt the status readiness
// check requires: its ledger path and expected checksum.
type StatusReadinessMigration struct {
	Path     string
	Checksum string
}

func baselineDefinitionSQL(defPath string) string {
	for _, def := range migrations.BootstrapDefinitions() {
		if def.Path == defPath {
			return def.SQL
		}
	}
	return ""
}

// ReadinessBaseline001FullChecksum is the expected checksum of the full 001 baseline migration.
var ReadinessBaseline001FullChecksum = migrations.Checksum(baselineDefinitionSQL(migrations.BaselinePath))

// ReadinessBaseline001DeferredChecksum is the expected checksum of the deferred 001 baseline migration.
var ReadinessBaseline001DeferredChecksum = migrations.Checksum(migrations.DeferredBaselineSQL())

// ReadinessBaseline002Checksum is the expected checksum of the public-only 002 baseline migration.
var ReadinessBaseline002Checksum = migrations.Checksum(baselineDefinitionSQL(migrations.BaselinePublicOnlyPath))

// LatestStatusReadinessMigration is the current post-baseline migration
// receipt: its presence proves the baselines and subsequent post-baseline
// migrations were applied or adopted before it.
var LatestStatusReadinessMigration = StatusReadinessMigration{
	Path:     migrations.CurrentPath,
	Checksum: migrations.Checksum(baselineDefinitionSQL(migrations.CurrentPath)),
}

// CheckStatusReadiness verifies the latest Postgres migration receipt and the
// core status schema with one bounded read. It does not aggregate queue or fact
// tables; those remain on the full /admin/status and /metrics surfaces.
func (s StatusStore) CheckStatusReadiness(ctx context.Context) error {
	if s.queryer == nil {
		return errors.New("status queryer is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	rows, err := s.queryer.QueryContext(ctx, statusReadinessSchemaQuery,
		migrations.BaselinePath, ReadinessBaseline001FullChecksum, ReadinessBaseline001DeferredChecksum,
		migrations.BaselinePublicOnlyPath, ReadinessBaseline002Checksum,
		LatestStatusReadinessMigration.Path, LatestStatusReadinessMigration.Checksum)
	if err != nil {
		return fmt.Errorf("check core status schema: %w", err)
	}
	if rows == nil {
		return errors.New("check core status schema: no result")
	}
	hasRow := rows.Next()
	var applied bool
	var scanErr error
	if hasRow {
		scanErr = rows.Scan(&applied)
	}
	rowErr := rows.Err()
	closeErr := rows.Close()
	if scanErr != nil {
		return fmt.Errorf("scan core status schema check: %w", scanErr)
	}
	if rowErr != nil {
		return fmt.Errorf("read core status schema check: %w", rowErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close core status schema check: %w", closeErr)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !hasRow {
		return errors.New("check core status schema: no migration receipt result")
	}
	if !applied {
		return fmt.Errorf("current Postgres v1 baseline migrations (001/002/003) are not recorded")
	}
	return nil
}

// activeWorkSummaryGrouped reads the gate's branch flag. As an uncorrelated
// scalar subquery it is a one-time filter evaluated per execution, so the
// arm of the branch not taken reads no rows.
const activeWorkSummaryGrouped = "(SELECT grouped FROM fact_work_summary_mode)"

// ActiveWorkGroupedThreshold is the gate threshold T: the summary groups
// history when the estimated share of ActiveWorkDetailStatuses rows is below
// it. T = 0.45 is the #7881 calibration for the measured upper band. The
// #7009 S5 measurement originally set T = 0.4. Recalibrate before a further
// change to the statement or workload shape.
const ActiveWorkGroupedThreshold = "0.45"

// ActiveWorkLiveFractionEstimate is the planner's estimate of the share of
// fact_work_items rows in ActiveWorkDetailStatuses: the summed most-common-
// value frequencies of those statuses in pg_stats. The schema is the one
// 'fact_work_items'::regclass resolves to, the table the statement scans,
// never current_schema(). A table without statistics, or statuses outside
// the MCV list, estimate 0; the COALESCE keeps the gate non-nullable, since a
// NULL gate would drop both detail arms.
const ActiveWorkLiveFractionEstimate = `COALESCE((SELECT SUM(m.f) FROM pg_stats AS s CROSS JOIN LATERAL unnest(s.most_common_vals::text::text[], s.most_common_freqs) AS m(v, f)
           WHERE s.schemaname = (SELECT n.nspname FROM pg_class AS c JOIN pg_namespace AS n ON n.oid = c.relnamespace
                           WHERE c.oid = 'fact_work_items'::regclass)
             AND s.tablename = 'fact_work_items' AND s.attname = 'status'
             AND m.v IN ` + ActiveWorkDetailStatuses + `), 0)`

// ActiveWorkSummaryModeCTE is the gate (#7009 S5 ruling D5.1): grouped is
// true when the estimate is below ActiveWorkGroupedThreshold. Absent
// statistics select the grouped branch. Statistics lag the table by up to
// two autovacuum naptimes plus the autovacuum VACUUM and ANALYZE; inside
// that window the gate can take the wrong branch, which stays correct and
// costs at most the measured wrong-branch bound.
const ActiveWorkSummaryModeCTE = `fact_work_summary_mode AS MATERIALIZED (
  SELECT ` + ActiveWorkLiveFractionEstimate + ` < ` + ActiveWorkGroupedThreshold + ` AS grouped
)`

// ActiveWorkSummaryScopeStateCTEs narrows activeFactWorkItemsScopeStateCTE's
// LATERAL active-generation probe in the grouped branch to scopes that actually
// carry reducer or projector rows in ('pending', 'retrying', 'failed',
// 'dead_letter') — the only rows whose stale-generation predicate in
// activeFactWorkItemsScopeJoinWhere reads present_active_generation_id or
// active_ingested_at (#11233, #13681). Every ingestion_scopes row still enters
// active_fact_work_items_scope_state so fact_work_history_counts retains all
// history scopes, and the detail branch skips the candidate prefilter via its
// one-time grouped filter.
const ActiveWorkSummaryScopeStateCTEs = `active_work_stale_candidate_scopes AS MATERIALIZED (
  SELECT DISTINCT scope_id
  FROM fact_work_items
  WHERE stage IN ('reducer', 'projector')
    AND status IN ('pending', 'retrying', 'failed', 'dead_letter')
    AND ` + activeWorkSummaryGrouped + `
),
active_fact_work_items_scope_state AS MATERIALIZED (
  SELECT scope.scope_id,
         scope.scope_kind,
         scope.active_generation_id,
         active_generation.generation_id AS present_active_generation_id,
         active_generation.ingested_at AS active_ingested_at
  FROM ingestion_scopes AS scope
  LEFT JOIN active_work_stale_candidate_scopes AS stale_candidate
    ON stale_candidate.scope_id = scope.scope_id
  LEFT JOIN LATERAL (
    SELECT generation_id, ingested_at
    FROM scope_generations
    WHERE (NOT ` + activeWorkSummaryGrouped + ` OR stale_candidate.scope_id IS NOT NULL)
      AND scope_id = scope.scope_id
      AND generation_id = scope.active_generation_id
    LIMIT 1
  ) AS active_generation ON TRUE
)`
