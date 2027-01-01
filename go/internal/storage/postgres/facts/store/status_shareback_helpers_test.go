// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// root_status_active_root_shareback_helpers_test.go holds copies of the
// status_active harness helpers that root-retained proofs still share
// after the cluster moved to status/store; the originals live there.

func openStatusSemanticsSchema(ctx context.Context, t *testing.T, dsn string) *sql.Conn {
	t.Helper()
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open postgres connection: %v", err)
	}
	schema := fmt.Sprintf("status_semantics_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		_ = conn.Close()
	})
	for _, stmt := range []string{"CREATE SCHEMA " + schema, "SET search_path TO " + schema + ", public"} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	for _, def := range BootstrapDefinitions() {
		// Public-only definitions (241's database-global authority, #7033)
		// refuse isolated schemas by design; these status-semantics
		// fixtures prove non-authority behavior and never read authority
		// tables, so they skip them the same way ApplyBootstrap does for
		// test binaries (see skipPublicOnlyDefinitionsForIsolatedTestBootstrap).
		if def.PublicOnly {
			continue
		}
		if _, err := conn.ExecContext(ctx, def.SQL); err != nil {
			t.Fatalf("apply migration %s: %v", def.Name, err)
		}
	}
	return conn
}

func diffAgainstOracle(ctx context.Context, t *testing.T, conn *sql.Conn, candidate string, asOf time.Time) historyDiff {
	t.Helper()
	query := `WITH oracle AS MATERIALIZED (` + activeWorkSummaryPreHistoryGroupsOracle + `),
candidate AS MATERIALIZED (SELECT * FROM (` + candidate + `) AS candidate_rows WHERE section <> '` + activeWorkSectionMode + `')
SELECT (SELECT COUNT(*) FROM oracle),
       (SELECT COUNT(*) FROM candidate),
       (SELECT COUNT(*) FROM (SELECT * FROM oracle EXCEPT ALL SELECT * FROM candidate) AS oracle_only),
       (SELECT COUNT(*) FROM (SELECT * FROM candidate EXCEPT ALL SELECT * FROM oracle) AS candidate_only)`
	var d historyDiff
	if err := conn.QueryRowContext(ctx, query, asOf).Scan(
		&d.oracleRows, &d.candidateRows, &d.oracleOnly, &d.candidateOnly,
	); err != nil {
		t.Fatalf("diff against oracle: %v", err)
	}
	return d
}

const (
	stageCountsQuery = `
WITH ` + activeFactWorkItemsCTE + `
` + stageCountsSelect + `
ORDER BY ` + stageCountsOrder + `
`
	domainBacklogQuery = `
WITH ` + activeFactWorkItemsCTE + `,
` + domainBacklogCTEs + `
` + domainBacklogSelect + `
ORDER BY ` + domainBacklogOrder + `
`
	queueSnapshotQuery = `
WITH ` + activeFactWorkItemsCTE + `
` + queueSnapshotSelect + `
`
)

func checkSummaryPlanInGateStates(ctx context.Context, t *testing.T, conn db.Executor, asOf time.Time) {
	t.Helper()
	queryer, ok := conn.(db.Queryer)
	if !ok {
		t.Fatal("proof connection does not support QueryContext")
	}
	literal := "'" + asOf.UTC().Format(time.RFC3339) + "'::timestamptz"
	for _, state := range summaryPlanGateStates {
		if state.seed != "" {
			if _, err := conn.ExecContext(ctx, state.seed); err != nil {
				t.Fatalf("seed %s state: %v", state.mode, err)
			}
		}
		if got := summaryModeOf(ctx, t, queryer, activeWorkSummaryQuery, asOf); got != state.mode {
			t.Fatalf("summary gate took %s, want %s in this state", got, state.mode)
		}
		plan, err := statusActiveGenerationExplainAnalyze(ctx, conn, activeWorkSummaryQuery, asOf)
		if err != nil {
			t.Fatalf("explain analyze summary (%s): %v", state.mode, err)
		}
		checkSummaryPlan(t, state.mode, plan)
	}

	if _, err := conn.ExecContext(ctx, "PREPARE "+summaryGenericStatement+"(timestamptz) AS "+activeWorkSummaryQuery); err != nil {
		t.Fatalf("prepare summary: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "DEALLOCATE "+summaryGenericStatement) }()
	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = force_generic_plan"); err != nil {
		t.Fatalf("force generic plan: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "RESET plan_cache_mode") }()
	execute := "EXECUTE " + summaryGenericStatement + "(" + literal + ")"
	for i := 0; i < 6; i++ {
		if got := summaryModeOf(ctx, t, queryer, execute); got != activeWorkModeGrouped {
			t.Fatalf("generic execution %d took %s, want grouped", i+1, got)
		}
	}
	plan, err := statusActiveGenerationExplainAnalyze(ctx, conn, execute)
	if err != nil {
		t.Fatalf("explain analyze generic summary: %v", err)
	}
	if !strings.Contains(plan, "$1") {
		t.Fatalf("plan_cache_mode=force_generic_plan produced a custom plan (no $1):\n%s", plan)
	}
	checkSummaryPlan(t, "generic", plan)
}

func checkSummaryGenerationScans(plan string) error {
	const (
		fullScan = "Seq Scan on scope_generations"
		detail   = "active_fact_work_items"
		history  = "fact_work_history_counts"
		outside  = "outside active_fact_work_items and fact_work_history_counts"
	)
	lines := strings.Split(plan, "\n")
	detailLo, detailHi, ok := explainCTERange(lines, detail)
	if !ok {
		return fmt.Errorf("plan has no %s CTE", detail)
	}
	historyLo, historyHi, _ := explainCTERange(lines, history)
	var errs []error
	counts := map[string]int{}
	for i, line := range lines {
		if !strings.Contains(line, fullScan) {
			continue
		}
		where := outside
		switch {
		case i > detailLo && i < detailHi:
			where = detail
		case i > historyLo && i < historyHi:
			where = history
		}
		counts[where]++
		parent, parentName := explainParent(lines, i), "plan root"
		if parent >= 0 {
			parentName = explainNodeName(lines[parent])
		}
		if !explainSinglePassParent(parentName) {
			errs = append(errs, fmt.Errorf("%s: full scope_generations scan under %q, want Hash, Parallel Hash, a hash join, Sort, Gather, or Gather Merge: %s",
				where, parentName, strings.TrimSpace(line)))
		}
		limit := explainLoopLimit(lines, i)
		if loops, ok := explainLoops(line); ok && loops > limit {
			errs = append(errs, fmt.Errorf("%s: full scope_generations scan loops=%d, want at most %d (Workers Launched + 1)", where, loops, limit))
		}
		if parent >= 0 {
			if loops, ok := explainLoops(lines[parent]); ok && loops > limit {
				errs = append(errs, fmt.Errorf("%s: full scope_generations scan parent %q loops=%d, want at most %d (Workers Launched + 1)", where, parentName, loops, limit))
			}
		}
	}
	for _, where := range []string{detail, history} {
		if counts[where] > 1 {
			errs = append(errs, fmt.Errorf("%s: %d full scope_generations scans, want at most 1", where, counts[where]))
		}
	}
	if counts[outside] > 0 {
		errs = append(errs, fmt.Errorf("%d full scope_generations scans %s", counts[outside], outside))
	}
	return errors.Join(errs...)
}

// Active pointer names another scope's generation: it must not count
// as this scope's active generation.

// Ages repeat every four keys, so several keys tie on age.

const activeWorkSummaryPreHistoryGroupsOracle = `
WITH active_fact_work_items_scope_state AS MATERIALIZED (
  SELECT scope.scope_id,
         scope.active_generation_id,
         active_generation.generation_id AS present_active_generation_id,
         active_generation.ingested_at AS active_ingested_at
  FROM ingestion_scopes AS scope
  LEFT JOIN LATERAL (
    SELECT generation.generation_id, generation.ingested_at
    FROM scope_generations AS generation
    WHERE generation.generation_id = scope.active_generation_id
      AND generation.scope_id = scope.scope_id
    -- generation_id is the primary key; LIMIT 1 keeps this a per-scope
    -- index probe instead of letting the planner flatten it into a scan.
    LIMIT 1
  ) AS active_generation ON TRUE
),
active_fact_work_items AS MATERIALIZED (
  SELECT CASE WHEN work.status IN ('pending', 'claimed', 'running', 'retrying', 'failed', 'dead_letter') THEN work.work_item_id END AS work_item_id,
         CASE WHEN work.status IN ('pending', 'claimed', 'running', 'retrying', 'failed', 'dead_letter') THEN work.scope_id END AS scope_id,
         CASE WHEN work.status IN ('pending', 'claimed', 'running', 'retrying', 'failed', 'dead_letter') THEN work.generation_id END AS generation_id,
         work.stage,
         CASE WHEN work.status IN ('pending', 'claimed', 'running', 'retrying', 'failed', 'dead_letter') THEN work.domain END AS domain,
         work.status,
         CASE WHEN work.stage = 'reducer' AND work.status IN ('pending', 'claimed', 'running', 'retrying') THEN work.conflict_domain END AS conflict_domain,
         CASE WHEN work.stage = 'reducer' AND work.status IN ('pending', 'claimed', 'running', 'retrying') THEN work.conflict_key END AS conflict_key,
         work.visible_at,
         work.claim_until,
         work.created_at,
         work.reopened_at,
         work.updated_at,
         CASE WHEN work.stage = 'reducer'
                   AND work.status IN ('pending', 'retrying', 'claimed', 'running')
              THEN work.payload END AS payload,
         CASE WHEN work.status IN ('retrying', 'failed', 'dead_letter')
              THEN work.failure_class END AS failure_class,
         CASE WHEN work.status IN ('retrying', 'failed', 'dead_letter')
              THEN work.failure_message END AS failure_message,
         CASE WHEN work.status IN ('retrying', 'failed', 'dead_letter')
              THEN work.failure_details END AS failure_details,
         work.provenance_edge_identity_upgrade_required
  FROM (SELECT * FROM fact_work_items OFFSET 0) AS work
  JOIN active_fact_work_items_scope_state AS scope_state
    ON scope_state.scope_id = work.scope_id
  JOIN scope_generations AS stale_generation
    ON stale_generation.scope_id = work.scope_id
   AND stale_generation.generation_id = work.generation_id
  WHERE NOT (
    work.stage IN ('reducer', 'projector')
    AND work.status IN ('pending', 'retrying', 'failed', 'dead_letter')
    AND (
      (
        scope_state.present_active_generation_id IS NOT NULL
        AND work.generation_id <> scope_state.active_generation_id
        AND (
          stale_generation.ingested_at < scope_state.active_ingested_at
          OR (
            stale_generation.ingested_at = scope_state.active_ingested_at
            AND stale_generation.generation_id < scope_state.present_active_generation_id
          )
        )
      )
      OR (
        scope_state.active_generation_id IS NULL
        AND stale_generation.status = 'superseded'
      )
    )
  )
),
fact_domain_backlogs AS (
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
),
reducer_claim_readiness_requirements(domain, keyspace, phase, acceptance_unit_source, acceptance_unit_prefix) AS (
    VALUES
        ('aws_relationship_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('aws_cloud_image_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('cloud_resource_ownership_correlation', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('terraform_state_cloud_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('azure_relationship_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('gcp_relationship_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('workload_cloud_relationship_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('observability_coverage_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('iam_can_assume_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('iam_escalation_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('iam_can_perform_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('s3_logs_to_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('s3_external_principal_grant_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('rds_posture_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('iam_instance_profile_role_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('ec2_internet_exposure_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('ec2_instance_identity_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('s3_internet_exposure_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('kubernetes_correlation_materialization', 'kubernetes_workload_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('kubernetes_topology_materialization', 'kubernetes_workload_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('security_group_reachability_materialization', 'security_group_rule_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('security_group_reachability_materialization', 'security_group_endpoint_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('security_group_reachability_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('ec2_uses_profile_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'scope_prefix', 'ec2_instance_node_materialization:'),
        ('ec2_uses_profile_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'scope_prefix', 'aws_resource_materialization:'),
        ('ec2_block_device_kms_posture_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'scope_prefix', 'ec2_instance_node_materialization:'),
        ('ec2_block_device_kms_posture_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'scope_prefix', 'aws_resource_materialization:')
),
eligible AS (
    SELECT work_item_id,
           scope_id,
           generation_id,
           domain,
           conflict_domain,
           COALESCE(conflict_key, scope_id) AS conflict_key,
           COALESCE(visible_at, created_at) AS available_at,
           payload
    FROM active_fact_work_items
    WHERE stage = 'reducer'
      AND status IN ('pending', 'retrying', 'claimed', 'running')
      AND (visible_at IS NULL OR visible_at <= $1)
      AND (claim_until IS NULL OR claim_until <= $1)
),
inflight_leases AS MATERIALIZED (
    SELECT work_item_id,
           domain,
           conflict_domain,
           COALESCE(conflict_key, scope_id) AS conflict_key
    FROM fact_work_items
    WHERE stage = 'reducer'
      AND status IN ('claimed', 'running')
      AND claim_until > $1
),
blocked AS (
    SELECT work_item_id,
           domain,
           conflict_domain,
           conflict_key,
           available_at
    FROM eligible
    WHERE COALESCE(
        (conflict_domain, conflict_key) IN (SELECT conflict_domain, conflict_key FROM inflight_leases),
        FALSE)
),
readiness_blocked AS (
    -- Surface each missing readiness requirement as its own bounded blockage row.
    -- Multi-key domains such as security-group reachability and EC2 profile
    -- edges appear once per missing keyspace/entity-key requirement.
    SELECT eligible.work_item_id,
           eligible.domain,
           'readiness' AS conflict_domain,
           readiness_req.keyspace || ':' || readiness_req.phase || ':' ||
               CASE readiness_req.acceptance_unit_source
                      WHEN 'payload_entity_key' THEN COALESCE(NULLIF(eligible.payload->>'entity_key', ''), eligible.scope_id)
                      WHEN 'scope_prefix' THEN readiness_req.acceptance_unit_prefix || eligible.scope_id
                      ELSE eligible.scope_id
                      END AS conflict_key,
           eligible.available_at
    FROM eligible
    JOIN reducer_claim_readiness_requirements AS readiness_req
      ON readiness_req.domain = eligible.domain
      -- #12876/#12919: the same observability-only exemption the claim gate
      -- applies, shared so an observability-only intent the claim takes is
      -- never reported readiness-blocked here.
      AND (
                eligible.domain <> 'observability_coverage_materialization'
                OR (
                    COALESCE(eligible.payload->>'reason', '') <> 'observability source facts observed'
                    AND COALESCE(NULLIF(eligible.payload->>'entity_key', ''), eligible.scope_id) NOT LIKE 'observability_topology:%'
                )
            )
      AND NOT EXISTS (
          SELECT 1
          FROM graph_projection_phase_state AS readiness_phase
          WHERE readiness_phase.scope_id = eligible.scope_id
            AND readiness_phase.acceptance_unit_id = CASE readiness_req.acceptance_unit_source
                      WHEN 'payload_entity_key' THEN COALESCE(NULLIF(eligible.payload->>'entity_key', ''), eligible.scope_id)
                      WHEN 'scope_prefix' THEN readiness_req.acceptance_unit_prefix || eligible.scope_id
                      ELSE eligible.scope_id
                      END
            AND readiness_phase.source_run_id = eligible.generation_id
            AND readiness_phase.generation_id = eligible.generation_id
            AND readiness_phase.keyspace = readiness_req.keyspace
            AND readiness_phase.phase = readiness_req.phase
      )
),
all_blocked AS (
    SELECT work_item_id, domain, conflict_domain, conflict_key, available_at FROM blocked
    UNION ALL
    SELECT work_item_id, domain, conflict_domain, conflict_key, available_at FROM readiness_blocked
),
blockage_groups AS (
    SELECT domain,
           conflict_domain,
           conflict_key,
           COUNT(DISTINCT work_item_id) AS blocked_count,
           COALESCE(EXTRACT(EPOCH FROM ($1 - MIN(available_at))), 0) AS oldest_blocked_age_seconds
    FROM all_blocked
    GROUP BY domain, conflict_domain, conflict_key
),
holder_map AS MATERIALIZED (
    -- One row mapping each live lease's (conflict_domain, conflict_key), as a
    -- JSON array rendered to text so no key can collide, to the domain holding
    -- it. fact_work_items_reducer_live_lease_uniq allows one live lease per key.
    SELECT COALESCE(
        jsonb_object_agg(jsonb_build_array(conflict_domain, conflict_key)::text, domain),
        '{}'::jsonb) AS by_key
    FROM inflight_leases
),
blockage_rows AS (
    -- Name the domain that holds each fence (#8954). holder_map is one row, so
    -- no join method is left to choose and the lease set is read once whatever
    -- the statistics say. A readiness row has no lease and reports an empty
    -- holder.
    SELECT blockage_groups.domain,
           blockage_groups.conflict_domain,
           blockage_groups.conflict_key,
           COALESCE(holder_map.by_key ->> jsonb_build_array(blockage_groups.conflict_domain, blockage_groups.conflict_key)::text, '') AS holder_domain,
           blockage_groups.blocked_count,
           blockage_groups.oldest_blocked_age_seconds
    FROM blockage_groups
    CROSS JOIN holder_map
),
domain_blocked AS (
    SELECT domain,
           COUNT(DISTINCT work_item_id) AS domain_blocked_count
    FROM all_blocked
    GROUP BY domain
),
active_work_stage AS (
  SELECT ROW_NUMBER() OVER (ORDER BY stage, status) AS ordinal, to_jsonb(section_row) AS section_json
  FROM (
SELECT stage, status, COUNT(*) AS count
FROM active_fact_work_items
GROUP BY stage, status
  ) AS section_row
),
active_work_backlog AS (
  SELECT ROW_NUMBER() OVER (ORDER BY outstanding_count DESC, oldest_outstanding_age_seconds DESC, domain ASC) AS ordinal, to_jsonb(section_row) AS section_json
  FROM (
SELECT domain,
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
HAVING SUM(outstanding_count) + SUM(in_flight_count) + SUM(retrying_count) + SUM(dead_letter_count) + SUM(failed_count) > 0
  ) AS section_row
),
active_work_queue AS (
  SELECT 1::BIGINT AS ordinal, to_jsonb(section_row) AS section_json
  FROM (
SELECT (SELECT COUNT(*) FROM fact_work_items) AS total_count,
       COUNT(*) FILTER (WHERE status IN ('pending', 'claimed', 'running', 'retrying')) AS outstanding_count,
       COUNT(*) FILTER (WHERE status = 'pending') AS pending_count,
       COUNT(*) FILTER (WHERE status IN ('claimed', 'running')) AS in_flight_count,
       COUNT(*) FILTER (WHERE status = 'retrying') AS retrying_count,
       COUNT(*) FILTER (WHERE status = 'succeeded') AS succeeded_count,
       COUNT(*) FILTER (WHERE status = 'dead_letter') AS dead_letter_count,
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
FROM active_fact_work_items
  ) AS section_row
),
active_work_blockage AS (
  SELECT ordinal, section_json
  FROM (
    SELECT ROW_NUMBER() OVER (ORDER BY blocked_count DESC, oldest_blocked_age_seconds DESC, domain ASC, conflict_key ASC) AS ordinal, to_jsonb(section_row) AS section_json
    FROM (
SELECT 'reducer' AS stage,
       domain,
       conflict_domain,
       conflict_key,
       holder_domain,
       domain_blocked_count AS blocked_count,
       oldest_blocked_age_seconds
FROM blockage_rows
JOIN domain_blocked USING (domain)
    ) AS section_row
  ) AS ranked
  WHERE ordinal <= 10
),
active_work_failure AS (
  SELECT ordinal, section_json
  FROM (
    SELECT ROW_NUMBER() OVER (ORDER BY updated_at DESC, work_item_id ASC) AS ordinal, to_jsonb(section_row) AS section_json
    FROM (
SELECT stage,
       domain,
       status,
       work_item_id,
       scope_id,
       generation_id,
       COALESCE(failure_class, '') AS failure_class,
       COALESCE(failure_message, '') AS failure_message,
       COALESCE(failure_details, '') AS failure_details,
       updated_at
FROM active_fact_work_items
WHERE status IN ('retrying', 'failed', 'dead_letter')
  AND (
    NULLIF(BTRIM(COALESCE(failure_class, '')), '') IS NOT NULL
    OR NULLIF(BTRIM(COALESCE(failure_message, '')), '') IS NOT NULL
    OR NULLIF(BTRIM(COALESCE(failure_details, '')), '') IS NOT NULL
  )
    ) AS section_row
  ) AS ranked
  WHERE ordinal = 1
)
SELECT 'stage' AS section, ordinal, section_json::text FROM active_work_stage
UNION ALL
SELECT 'backlog', ordinal, section_json::text FROM active_work_backlog
UNION ALL
SELECT 'queue', ordinal, section_json::text FROM active_work_queue
UNION ALL
SELECT 'blockage', ordinal, section_json::text FROM active_work_blockage
UNION ALL
SELECT 'failure', ordinal, section_json::text FROM active_work_failure
ORDER BY section, ordinal
`

func checkSummaryPlan(t *testing.T, name, plan string) {
	t.Helper()
	if !strings.Contains(plan, "actual time") {
		t.Fatalf("%s summary plan has no actuals, so the loops rules cannot run:\n%s", name, plan)
	}
	if err := checkSummaryGateRunsOnce(plan); err != nil {
		t.Fatalf("%s summary plan: %v\n%s", name, err, plan)
	}
	if err := checkSummaryGenerationScans(plan); err != nil {
		t.Fatalf("%s summary plan: %v\nplan:\n%s", name, err, plan)
	}
	t.Logf("%s summary plan:\n%s", name, plan)
}

func explainCTERange(lines []string, name string) (int, int, bool) {
	for i, line := range lines {
		if strings.TrimSpace(line) != "CTE "+name {
			continue
		}
		end := i + 1
		for end < len(lines) && explainIndent(lines[end]) > explainIndent(line) {
			end++
		}
		return i, end, true
	}
	return 0, 0, false
}

func explainLoopLimit(lines []string, i int) int {
	for j := explainParent(lines, i); j >= 0; j = explainParent(lines, j) {
		if name := explainNodeName(lines[j]); name != "Gather" && name != "Gather Merge" {
			continue
		}
		for k := j + 1; k < len(lines) && explainIndent(lines[k]) > explainIndent(lines[j]); k++ {
			detail := strings.TrimSpace(lines[k])
			if strings.HasPrefix(detail, "->") {
				break
			}
			if m := explainWorkersPattern.FindStringSubmatch(detail); m != nil {
				if n, err := strconv.Atoi(m[1]); err == nil {
					return n + 1
				}
			}
		}
		return 1
	}
	return 1
}

func explainLoops(line string) (int, bool) {
	m := explainLoopsPattern.FindStringSubmatch(line)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

func explainNodeName(line string) string {
	body := strings.TrimPrefix(strings.TrimSpace(line), "->  ")
	name, _, _ := strings.Cut(body, "  (")
	return strings.TrimSpace(name)
}

func explainParent(lines []string, i int) int {
	for j := i - 1; j >= 0; j-- {
		if strings.TrimSpace(lines[j]) != "" && explainIndent(lines[j]) < explainIndent(lines[i]) {
			return j
		}
	}
	return -1
}

func explainSinglePassParent(name string) bool {
	base := strings.TrimPrefix(name, "Parallel ")
	switch {
	case base == "Hash", name == "Sort", name == "Gather", name == "Gather Merge":
		return true
	default:
		return strings.HasPrefix(base, "Hash ") && strings.HasSuffix(base, " Join")
	}
}

type historyDiff struct {
	oracleRows, candidateRows int64
	oracleOnly, candidateOnly int64
}

const summaryGenericStatement = "eshu_7009_active_work_summary"

func summaryModeOf(ctx context.Context, t *testing.T, queryer db.Queryer, query string, args ...any) string {
	t.Helper()
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("run summary: %v", err)
	}
	defer func() { _ = rows.Close() }()
	mode := ""
	for rows.Next() {
		var section, raw string
		var ordinal int64
		if err := rows.Scan(&section, &ordinal, &raw); err != nil {
			t.Fatalf("scan summary row: %v", err)
		}
		if section != activeWorkSectionMode {
			continue
		}
		var row struct {
			Mode string `json:"mode"`
		}
		if err := json.Unmarshal([]byte(raw), &row); err != nil {
			t.Fatalf("decode mode row %s: %v", raw, err)
		}
		mode = row.Mode
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("summary rows: %v", err)
	}
	return mode
}

var summaryPlanGateStates = []struct {
	mode string
	seed string
}{
	{mode: activeWorkModeDetail},
	{
		mode: activeWorkModeGrouped,
		seed: "UPDATE fact_work_items SET status = 'succeeded' WHERE status IN ('pending', 'retrying', 'failed'); ANALYZE fact_work_items",
	},
}

func (d historyDiff) equal() bool {
	return d.oracleRows == d.candidateRows && d.oracleOnly == 0 && d.candidateOnly == 0
}

func checkSummaryGateRunsOnce(plan string) error {
	lines := strings.Split(plan, "\n")
	lo, hi, ok := explainCTERange(lines, "fact_work_summary_mode")
	if !ok || hi <= lo+1 {
		return fmt.Errorf("plan has no fact_work_summary_mode CTE")
	}
	if loops, ok := explainLoops(lines[lo+1]); !ok || loops != 1 {
		return fmt.Errorf("gate CTE node %q: want actual loops=1", strings.TrimSpace(lines[lo+1]))
	}
	return nil
}

func explainIndent(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

var (
	explainLoopsPattern   = regexp.MustCompile(`\(actual [^)]*\bloops=(\d+)\)`)
	explainWorkersPattern = regexp.MustCompile(`^Workers Launched: (\d+)$`)
)

// historyEdgeAsOf is the status clock of the edge cases ported from the #7009
// C3 shim fixture; their timestamps and expected values are relative to it.
