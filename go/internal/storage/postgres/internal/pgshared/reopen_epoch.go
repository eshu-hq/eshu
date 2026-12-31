// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"fmt"
	"log/slog"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	rules "github.com/eshu-hq/eshu/go/internal/contract/drift/tf"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	linksfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// ProbeKubernetesTopologyReopenEpochQuery is the bridge-target epoch the
// kubernetes_topology_materialization reopen gate compares (#12231, #13458).
// Its tokens are the producers whose committed output the live-topology bridges
// join against: succeeded reducer work items for the AWS resource, EC2
// instance node, DNS record, and workload materialization domains on the
// scope's ACTIVE generation (token domain:scope_id:generation_id), committed
// kubernetes_topology_materialization work items on active generations (so a
// hub cluster committing a new generation of KubernetesGitOpsApplication nodes
// reopens spoke scopes), plus every active git scope generation (token
// repository:scope_id:generation_id), because the projector commits Repository
// nodes before that generation activates. A bridge target landing or changing
// generation adds or swaps a token.
//
// The kubernetes_topology_materialization arm admits a row when either
// w.status = 'succeeded' OR a row already exists in
// container_identity_reopen_epochs for w.work_item_id. Filtering solely on
// w.status = 'succeeded' would drop a reopened spoke's own token while its
// same-generation reopen is pending/running, causing it to record an epoch
// missing itself and loop forever; keying on the recorded epoch row keeps the
// token stable across same-generation reopens once a generation has committed
// its first topology run.
//
// One bounded exception: a generation's first topology run has no recorded
// epoch row while in flight, so it records an epoch missing itself (E0);
// succeeding adds its token (E1 != E0) and re-opens it exactly once. That
// run holds an epoch row, so its token stays (E2 == E1, E3 == E2) and it
// quiesces. TestKubernetesTopologyReopenEpochSemanticsAndPlanLive proves it.
//
// workload_materialization also carries its run marker: the claim stamp
// last_attempt_at, rendered as integer microseconds since the epoch so the
// fingerprint does not depend on the session TimeZone, and empty while the
// item was never claimed. Its WorkloadInstance output reads resolved
// relationships from other scopes, so a same-generation replay can change
// what the bridges bind to. Every claim strictly advances last_attempt_at;
// attempt_count cannot mark a run because every reopen resets it to 0 and
// the next claim sets it back to 1. The other producers' output is a function
// of their generation, so their same-generation replays move nothing. The
// replay cannot loop: a topology run writes only graph edges and its own epoch
// row, and none of that feeds the workload_materialization fingerprint.
//
// max_observed is a constant NULL. It returns exactly one (cnt bigint,
// max_observed timestamptz, fingerprint text) row, the shape
// queryEpochWithQuery and reopen.EpochReopenCandidatesQuery expect.
const ProbeKubernetesTopologyReopenEpochQuery = `
SELECT
    COUNT(*)::bigint AS cnt,
    NULL::timestamptz AS max_observed,
    encode(sha256(convert_to(COALESCE(string_agg(token, '|' ORDER BY token), ''), 'UTF8')), 'hex') AS fingerprint
FROM (
    SELECT DISTINCT w.domain || ':' || w.scope_id || ':' || w.generation_id
        || CASE
               WHEN w.domain = 'workload_materialization'
                   THEN ':' || COALESCE((extract(epoch FROM w.last_attempt_at) * 1000000)::bigint::text, '')
               ELSE ''
           END AS token
    FROM ingestion_scopes AS s
    JOIN scope_generations AS g
      ON g.scope_id = s.scope_id
     AND g.generation_id = s.active_generation_id
     AND g.status = 'active'
    JOIN fact_work_items AS w
      ON w.scope_id = s.scope_id
     AND w.generation_id = s.active_generation_id
    WHERE s.status = 'active'
      AND w.stage = 'reducer'
      AND w.status = 'succeeded'
      AND w.domain IN ('aws_resource_materialization', 'ec2_instance_node_materialization', 'dns_record_materialization', 'workload_materialization')
    UNION ALL
    SELECT DISTINCT 'kubernetes_topology_materialization:' || w.scope_id || ':' || w.generation_id AS token
    FROM ingestion_scopes AS s
    JOIN scope_generations AS g
      ON g.scope_id = s.scope_id
     AND g.generation_id = s.active_generation_id
     AND g.status = 'active'
    JOIN fact_work_items AS w
      ON w.scope_id = s.scope_id
     AND w.generation_id = s.active_generation_id
    WHERE s.status = 'active'
      AND w.stage = 'reducer'
      AND w.domain = 'kubernetes_topology_materialization'
      AND (
          w.status = 'succeeded'
          OR EXISTS (
              SELECT 1
              FROM container_identity_reopen_epochs AS e
              WHERE e.work_item_id = w.work_item_id
          )
      )
    UNION ALL
    SELECT 'repository:' || s.scope_id || ':' || s.active_generation_id AS token
    FROM ingestion_scopes AS s
    JOIN scope_generations AS g
      ON g.scope_id = s.scope_id
     AND g.generation_id = s.active_generation_id
     AND g.status = 'active'
    WHERE s.source_system = 'git'
      AND s.status = 'active'
      AND s.active_generation_id IS NOT NULL
) AS bridge_targets
`

// SuccessorGuardCountQuery sizes one generation for the #7926
// successor-emptiness backstop in a single index-only pass over
// fact_records_scope_generation_idx (#8750).
const SuccessorGuardCountQuery = `
SELECT COUNT(*) FILTER (WHERE ` + linksfreshnessstore.ExcludeReducerDerivedKinds + `),
       COUNT(*),
       COUNT(*) FILTER (WHERE fact_kind = 'file')
FROM fact_records
WHERE scope_id = $1
  AND generation_id = $2
`

// GuardFactCounts is one generation's size as the destructive-successor
// backstop sees it.
type GuardFactCounts struct {
	// Collector counts the rows a collector stream emits: every row except
	// reducer-derived ones.
	Collector int
	// Total counts every row, reducer-derived ones included.
	Total int
	// Files counts the file rows.
	Files int
}

// Add returns the sum of two GuardFactCounts values.
func (c GuardFactCounts) Add(other GuardFactCounts) GuardFactCounts {
	return GuardFactCounts{
		Collector: c.Collector + other.Collector,
		Total:     c.Total + other.Total,
		Files:     c.Files + other.Files,
	}
}

// CountGuardFacts sizes one generation for the backstop. A delta generation
// with a projected chain reports the sum across [F, D1, ..., Dk] and unioned
// true; a delta whose base/chain is missing returns
// projector.DeltaBaseMissingError.
func CountGuardFacts(
	ctx context.Context,
	database db.ExecQueryer,
	logger *slog.Logger,
	scopeID, generationID string,
) (GuardFactCounts, bool, error) {
	if database == nil {
		return GuardFactCounts{}, false, fmt.Errorf("fact store database is required")
	}
	chain, _, wantUnion, err := ResolveDeltaUnionChain(ctx, database, logger, scopeID, generationID)
	if err != nil {
		return GuardFactCounts{}, false, err
	}
	own, err := CountGuardFactsGeneration(ctx, database, scopeID, generationID)
	if err != nil || !wantUnion {
		return own, false, err
	}
	total := own
	for _, link := range chain[:len(chain)-1] {
		priorCounts, err := CountGuardFactsGeneration(ctx, database, scopeID, link.GenerationID)
		if err != nil {
			return GuardFactCounts{}, false, err
		}
		total = total.Add(priorCounts)
	}
	return total, true, nil
}

// CountGuardFactsGeneration runs SuccessorGuardCountQuery for one
// (scope, generation), with no delta-union resolution.
func CountGuardFactsGeneration(ctx context.Context, database db.Queryer, scopeID, generationID string) (GuardFactCounts, error) {
	rows, err := database.QueryContext(ctx, SuccessorGuardCountQuery, scopeID, generationID)
	if err != nil {
		return GuardFactCounts{}, fmt.Errorf("count guard facts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var counts GuardFactCounts
	if rows.Next() {
		if err := rows.Scan(&counts.Collector, &counts.Total, &counts.Files); err != nil {
			return GuardFactCounts{}, fmt.Errorf("count guard facts scan: %w", err)
		}
	}
	return counts, rows.Err()
}

// Config-state drift enqueue producer source labels and audit reason.
const (
	DriftIntentReasonBootstrap       = "bootstrap_phase_3_5_drift_trigger"
	DriftIntentSourceSystemBootstrap = "bootstrap_index"
	DriftRuntimeTriggerSourceSystem  = "ingester_runtime_trigger"
)

// RecordDriftEnqueueCounter advances the CorrelationDriftIntentsEnqueued
// counter when instruments permits.
func RecordDriftEnqueueCounter(ctx context.Context, instruments *telemetry.Instruments, count int, source string) {
	if instruments == nil || instruments.CorrelationDriftIntentsEnqueued == nil {
		return
	}
	instruments.CorrelationDriftIntentsEnqueued.Add(
		ctx,
		int64(count),
		metric.WithAttributes(
			attribute.String(telemetry.MetricDimensionPack, rules.TerraformConfigStateDriftPackName),
			telemetry.AttrSource(source),
		),
	)
}
