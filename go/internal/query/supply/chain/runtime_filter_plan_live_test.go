// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #8835 PostgreSQL runtime and suppression proof; four executable roots passed the fresh PostgreSQL 18.6 replay with their original assertions and no skips.
//eshu:readiness:env ESHU_POSTGRES_TEST_DSN
//eshu:readiness:helper go/internal/query/supply/chain/runtime_context_scope_live_test.go

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	// Registers the "pgx" driver this test opens by name. Other files in this
	// package also blank-import it, so the driver would resolve without this
	// line today -- but only by accident of what else compiles into the test
	// binary. Without it, removing a sibling import or moving this file to an
	// external package_test turns the failure into sql: unknown driver "pgx",
	// visible only when ESHU_POSTGRES_TEST_DSN is set, so CI would skip green.
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const runtimeFilterHighCardinalityEnvironment = "shared-production-5747"

func TestSupplyChainImpactRuntimeFilterPlansLive(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the live #5747 query-plan proof")
	}

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open Postgres: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	bootstrapRuntimeFilterSchema(t, ctx, db)
	// The seeds plant frozen pre-C2 finding facts inside this test's
	// rolled-back transaction on the shared proof DSN (#10880 PR-C2 k). A
	// scoped SeedFindingFacts would re-arm from a second connection while
	// this transaction still holds its uncommitted fact writes, so the
	// sanctioned whole-test form is used; the re-arm runs at cleanup after
	// the rollback below.
	postgresproof.DisarmFindingWriteStopForTest(t, db)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin transaction: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	seedSupplyChainRuntimeFilterLiveFacts(t, ctx, tx)
	writeStarted := time.Now()
	for _, tc := range []struct {
		kind       string
		factPrefix string
		payloadSQL string
	}{
		{
			kind:       impact.WorkloadIdentityFactKindQuery,
			factPrefix: "workload",
			payloadSQL: `jsonb_build_object(
			  'repository_id', 'repository:5747:perf:' || sample,
			  'workload_id', 'workload:5747:perf:' || sample,
			  'entity_keys', jsonb_build_array('workload:5747:perf-entity:' || sample)
			)`,
		},
		{
			kind:       runtimeFilterLiveServiceCatalogFactKind,
			factPrefix: "service",
			payloadSQL: `jsonb_build_object(
			  'repository_id', 'repository:5747:perf:' || sample,
			  'service_id', 'service:5747:perf:' || sample,
			  'outcome', 'exact'
			)`,
		},
		{
			kind:       cloudRuntimeProbeTestCICDFactKind,
			factPrefix: "environment",
			payloadSQL: `jsonb_build_object(
			  'repository_id', CASE
			    WHEN sample = 1 THEN '` + runtimeFilterLiveRepository + `'
			    ELSE 'repository:5747:perf:' || sample
			  END,
			  'environment', '` + runtimeFilterHighCardinalityEnvironment + `',
			  'outcome', 'exact'
			)`,
		},
	} {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  source_system, source_fact_key, observed_at, ingested_at, payload, domain_family
)
SELECT
  'fact:5747:perf:`+tc.factPrefix+`:' || sample,
  $1,
  $2,
  $3,
  'stable:5747:perf:`+tc.factPrefix+`:' || sample,
  'synthetic',
  'source:5747:perf:`+tc.factPrefix+`:' || sample,
  NOW(),
  NOW(),
  `+tc.payloadSQL+`
, fact_domain_family($3)
FROM generate_series(1, 100000) AS sample`,
			runtimeFilterLiveScopeA,
			runtimeFilterLiveGenA,
			tc.kind,
		); err != nil {
			t.Fatalf("insert 100k %s facts: %v", tc.factPrefix, err)
		}
	}
	writeElapsed := time.Since(writeStarted)
	t.Logf("inserted 300000 indexed runtime facts in %s", writeElapsed)
	if writeElapsed > 2*time.Minute {
		t.Fatalf("indexed runtime-fact write took %s, want <= 2m", writeElapsed)
	}
	if _, err := tx.ExecContext(ctx, "ANALYZE fact_records"); err != nil {
		t.Fatalf("analyze fact_records: %v", err)
	}

	contextCandidates := make([]string, 0, 200)
	for sample := 1; sample <= 200; sample++ {
		contextCandidates = append(contextCandidates, fmt.Sprintf("repository:5747:perf:%d", sample))
	}
	contextStore := impact.NewPostgresFindingStore(tx)
	contexts, err := contextStore.ListSupplyChainImpactRuntimeContext(
		ctx,
		contextCandidates,
		contextCandidates,
		nil,
	)
	if err != nil {
		t.Fatalf("list 200-candidate runtime context: %v", err)
	}
	if len(contexts) != len(contextCandidates) {
		t.Fatalf("runtime context repository count = %d, want %d", len(contexts), len(contextCandidates))
	}
	// The $4 closure mirrors the store's derivation in
	// impact supplyChainRuntimeContextClosureScopes: each candidate plus
	// its git-repository-scope envelope form.
	contextClosure := make([]string, 0, 2*len(contextCandidates))
	for _, candidate := range contextCandidates {
		contextClosure = append(
			contextClosure,
			candidate,
			scope.GitRepositoryScopePrefix+candidate,
		)
	}
	explainSupplyChainRuntimeFilterPlan(
		t,
		ctx,
		tx,
		"runtime_context_200_candidates",
		impact.SelectRuntimeContextQuery,
		array.Of(contextCandidates),
		array.Of(contextCandidates),
		array.Of([]string{}),
		array.Of(contextClosure),
	)

	baseFilter := impact.FindingFilter{
		CVEID:                runtimeFilterLiveCVE,
		WorkloadID:           "workload:5747:scalar",
		ServiceID:            "service:5747:allowed",
		Environment:          "production-5747",
		DetectionProfile:     "comprehensive",
		Limit:                10,
		AllowedRepositoryIDs: []string{runtimeFilterLiveRepository},
	}
	winnersCombinedFilter := baseFilter
	winnersCombinedQuery, winnersCombinedArgs := impact.BuildListFindingsFromWinnersQuery(winnersCombinedFilter, impact.SuppressionReadAt(nil))
	winnersEnvHighCardFilter := withSupplyChainRuntimeFilterDimensions(
		baseFilter,
		"",
		"",
		runtimeFilterHighCardinalityEnvironment,
	)
	winnersEnvHighCardQuery, winnersEnvHighCardArgs := impact.BuildListFindingsFromWinnersQuery(winnersEnvHighCardFilter, impact.SuppressionReadAt(nil))

	for _, tc := range []struct {
		name        string
		query       string
		args        []any
		filter      impact.FindingFilter
		wantIndexes []string
	}{
		{
			name:  "legacy_workload_scalar",
			query: impact.ListFindingsQuery,
			filter: withSupplyChainRuntimeFilterDimensions(
				baseFilter,
				"workload:5747:scalar",
				"",
				"",
			),
			wantIndexes: []string{"fact_records_workload_identity_workload_idx"},
		},
		{
			name:  "legacy_workload_entity_key",
			query: impact.ListFindingsQuery,
			filter: withSupplyChainRuntimeFilterDimensions(
				baseFilter,
				"workload:5747:entity-key",
				"",
				"",
			),
			wantIndexes: []string{"fact_records_workload_identity_entity_keys_idx"},
		},
		{
			name:  "legacy_service",
			query: impact.ListFindingsQuery,
			filter: withSupplyChainRuntimeFilterDimensions(
				baseFilter,
				"",
				"service:5747:allowed",
				"",
			),
			wantIndexes: []string{"fact_records_service_catalog_correlations_service_idx"},
		},
		{
			name:  "legacy_environment",
			query: impact.ListFindingsQuery,
			filter: withSupplyChainRuntimeFilterDimensions(
				baseFilter,
				"",
				"",
				"production-5747",
			),
			wantIndexes: []string{"fact_records_ci_cd_run_correlations_environment_lookup_idx"},
		},
		{
			name:  "legacy_environment_high_cardinality",
			query: impact.ListFindingsQuery,
			filter: withSupplyChainRuntimeFilterDimensions(
				baseFilter,
				"",
				"",
				runtimeFilterHighCardinalityEnvironment,
			),
			wantIndexes: []string{"fact_records_ci_cd_run_correlations_environment_lookup_idx"},
		},
		{
			name:   "legacy_combined",
			query:  impact.ListFindingsQuery,
			filter: baseFilter,
			wantIndexes: []string{
				"fact_records_workload_identity_workload_idx",
				"fact_records_service_catalog_correlations_service_idx",
				"fact_records_ci_cd_run_correlations_environment_lookup_idx",
			},
		},
		{
			name:   "winners_combined",
			query:  winnersCombinedQuery,
			args:   winnersCombinedArgs,
			filter: winnersCombinedFilter,
			wantIndexes: []string{
				"fact_records_workload_identity_workload_idx",
				"fact_records_service_catalog_correlations_service_idx",
				"fact_records_ci_cd_run_correlations_environment_lookup_idx",
			},
		},
		{
			name:        "winners_environment_high_cardinality",
			query:       winnersEnvHighCardQuery,
			args:        winnersEnvHighCardArgs,
			filter:      winnersEnvHighCardFilter,
			wantIndexes: []string{"fact_records_ci_cd_run_correlations_environment_lookup_idx"},
		},
	} {
		args := tc.args
		if args == nil {
			args = supplyChainRuntimeFilterListArgs(tc.filter)
		}
		plan := explainSupplyChainRuntimeFilterPlan(
			t,
			ctx,
			tx,
			tc.name,
			tc.query,
			args...,
		)
		for _, wantIndex := range tc.wantIndexes {
			if !strings.Contains(plan, wantIndex) {
				t.Fatalf("%s plan missing index %q:\n%s", tc.name, wantIndex, plan)
			}
		}
		if strings.Contains(tc.name, "environment_high_cardinality") {
			assertSupplyChainRuntimePlanIndexRows(
				t,
				plan,
				"fact_records_ci_cd_run_correlations_environment_lookup_idx",
				100000,
			)
			assertSupplyChainRuntimePlanOutputRows(t, plan, 1)
		}
	}

	combinedAggregate := impact.AggregateFilter{
		CVEID:                runtimeFilterLiveCVE,
		WorkloadID:           "workload:5747:scalar",
		ServiceID:            "service:5747:allowed",
		Environment:          "production-5747",
		DetectionProfile:     "comprehensive",
		AllowedRepositoryIDs: []string{runtimeFilterLiveRepository},
	}
	aggregatePlan := explainSupplyChainRuntimeFilterPlan(
		t,
		ctx,
		tx,
		"aggregate_combined",
		impact.AggregateCountQuery,
		supplyChainRuntimeFilterAggregateArgs(combinedAggregate)...,
	)
	for _, wantIndex := range []string{
		"fact_records_workload_identity_workload_idx",
		"fact_records_service_catalog_correlations_service_idx",
		"fact_records_ci_cd_run_correlations_environment_lookup_idx",
	} {
		if !strings.Contains(aggregatePlan, wantIndex) {
			t.Fatalf("aggregate plan missing index %q:\n%s", wantIndex, aggregatePlan)
		}
	}

	highCardinalityAggregate := impact.AggregateFilter{
		CVEID:                runtimeFilterLiveCVE,
		Environment:          runtimeFilterHighCardinalityEnvironment,
		DetectionProfile:     "comprehensive",
		AllowedRepositoryIDs: []string{runtimeFilterLiveRepository},
	}
	highCardinalityCount, err := impact.NewPostgresAggregateStore(tx).
		CountSupplyChainImpactFindings(ctx, highCardinalityAggregate)
	if err != nil {
		t.Fatalf("count high-cardinality environment findings: %v", err)
	}
	if highCardinalityCount.TotalFindings != 1 {
		t.Fatalf("high-cardinality environment findings = %d, want 1", highCardinalityCount.TotalFindings)
	}
	highCardinalityAggregatePlan := explainSupplyChainRuntimeFilterPlan(
		t,
		ctx,
		tx,
		"aggregate_environment_high_cardinality",
		impact.AggregateCountQuery,
		supplyChainRuntimeFilterAggregateArgs(highCardinalityAggregate)...,
	)
	if !strings.Contains(
		highCardinalityAggregatePlan,
		"fact_records_ci_cd_run_correlations_environment_lookup_idx",
	) {
		t.Fatalf("high-cardinality aggregate plan missing environment index:\n%s", highCardinalityAggregatePlan)
	}
	assertSupplyChainRuntimePlanIndexRows(
		t,
		highCardinalityAggregatePlan,
		"fact_records_ci_cd_run_correlations_environment_lookup_idx",
		100000,
	)

	highCardinalityInventoryArgs := append(
		supplyChainRuntimeFilterAggregateArgs(highCardinalityAggregate),
		10,
		0,
	)
	highCardinalityInventoryPlan := explainSupplyChainRuntimeFilterPlan(
		t,
		ctx,
		tx,
		"inventory_environment_high_cardinality",
		impact.InventoryQuery("COALESCE(NULLIF(fact.impact_status, ''), 'unknown')"),
		highCardinalityInventoryArgs...,
	)
	if !strings.Contains(
		highCardinalityInventoryPlan,
		"fact_records_ci_cd_run_correlations_environment_lookup_idx",
	) {
		t.Fatalf("high-cardinality inventory plan missing environment index:\n%s", highCardinalityInventoryPlan)
	}
	assertSupplyChainRuntimePlanIndexRows(
		t,
		highCardinalityInventoryPlan,
		"fact_records_ci_cd_run_correlations_environment_lookup_idx",
		100000,
	)
	assertSupplyChainRuntimePlanOutputRows(t, highCardinalityInventoryPlan, 1)

	noFilterPlan := explainSupplyChainRuntimeFilterPlan(
		t,
		ctx,
		tx,
		"aggregate_no_runtime_filter",
		impact.AggregateCountQuery,
		supplyChainRuntimeFilterAggregateArgs(impact.AggregateFilter{})...,
	)
	for _, unexpectedIndex := range []string{
		"fact_records_workload_identity_workload_idx",
		"fact_records_workload_identity_entity_keys_idx",
		"fact_records_service_catalog_correlations_service_idx",
		"fact_records_ci_cd_run_correlations_environment_lookup_idx",
	} {
		if strings.Contains(noFilterPlan, unexpectedIndex) {
			t.Fatalf("no-filter aggregate plan unexpectedly probes %q:\n%s", unexpectedIndex, noFilterPlan)
		}
	}

	explainPlan := explainSupplyChainRuntimeFilterPlan(
		t,
		ctx,
		tx,
		"explain_workload_service",
		impact.ExplainFindingQuery,
		supplyChainRuntimeFilterExplainArgs(packet.ExplanationFilter{
			CVEID:                runtimeFilterLiveCVE,
			PackageID:            runtimeFilterLivePackage,
			WorkloadID:           "workload:5747:scalar",
			ServiceID:            "service:5747:allowed",
			AllowedRepositoryIDs: []string{runtimeFilterLiveRepository},
		})...,
	)
	for _, wantIndex := range []string{
		"fact_records_workload_identity_workload_idx",
		"fact_records_service_catalog_correlations_service_idx",
	} {
		if !strings.Contains(explainPlan, wantIndex) {
			t.Fatalf("explain plan missing index %q:\n%s", wantIndex, explainPlan)
		}
	}
	assertSupplyChainPaddedRuntimePlans(t, ctx, tx, baseFilter)
}

func withSupplyChainRuntimeFilterDimensions(
	filter impact.FindingFilter,
	workloadID string,
	serviceID string,
	environment string,
) impact.FindingFilter {
	filter.WorkloadID = workloadID
	filter.ServiceID = serviceID
	filter.Environment = environment
	return filter
}

func supplyChainRuntimeFilterListArgs(filter impact.FindingFilter) []any {
	args := []any{
		impact.FindingFactKind,
		filter.CVEID,
		filter.PackageID,
		filter.RepositoryID,
		filter.SubjectDigest,
		filter.Status,
		filter.AdvisoryID,
		filter.Ecosystem,
		filter.ServiceID,
		filter.WorkloadID,
		filter.Environment,
		filter.Severity,
		filter.DetectionProfile,
		filter.PriorityBucket,
		filter.MinPriorityScore,
		filter.ImageRef,
		filter.AfterFindingID,
		impact.NormalizeSort(filter.Sort),
		filter.Limit,
		filter.SuppressionState,
		filter.IncludeSuppressed,
		array.Of(filter.AllowedRepositoryIDs),
		array.Of(filter.AllowedScopeIDs),
		// $24::timestamptz -- the suppression-expiry evaluation time. Production
		// passes supplyChainImpactSuppressionReadAt(s.Now) as the 24th argument in
		// ListSupplyChainImpactFindings, and this list is bound against that same
		// query, so a placeholder added there must be added here too. Omitting it
		// fails at bind time with "expected 24 arguments, got 23", before any plan
		// is produced, so every plan assertion below is skipped rather than run.
		impact.SuppressionReadAt(nil),
	}
	args = append(args, supplyChainRuntimeFilterCallerArgs()...)
	// Lane 2A sibling (#12259): KEV ($31) and reachability ($32) ride after the
	// caller-authorization binds, mirroring PostgresFindingStore.
	return append(args, filter.KEV, filter.Reachability)
}

func supplyChainRuntimeFilterAggregateArgs(filter impact.AggregateFilter) []any {
	args := []any{
		filter.CVEID,
		filter.PackageID,
		filter.RepositoryID,
		filter.SubjectDigest,
		filter.Status,
		filter.AdvisoryID,
		filter.Ecosystem,
		filter.ServiceID,
		filter.WorkloadID,
		filter.Environment,
		filter.Severity,
		filter.DetectionProfile,
		filter.PriorityBucket,
		filter.MinPriorityScore,
		filter.SuppressionState,
		filter.IncludeSuppressed,
		filter.ImageRef,
		array.Of(filter.AllowedRepositoryIDs),
		array.Of(filter.AllowedScopeIDs),
		impact.SuppressionReadAt(nil),
	}
	args = append(args, supplyChainRuntimeFilterCallerArgs()...)
	// Lane 2A (#12259): KEV ($27) and reachability ($28) ride after the
	// caller-authorization binds, mirroring PostgresAggregateStore.
	return append(args, filter.KEV, filter.Reachability)
}

func supplyChainRuntimeFilterCallerArgs() []any {
	return []any{false, "", "", "", "", array.Of([]string{})}
}
