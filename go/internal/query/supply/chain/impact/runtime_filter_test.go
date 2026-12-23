// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"strings"
	"testing"
)

func TestSupplyChainImpactRuntimeFiltersResolveCurrentRepositoryContext(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name           string
		query          string
		repositoryExpr string
		// environmentKinds holds the fact kinds the query's environment
		// dimension scans. The explain reads bind no environment, so the
		// literal-empty environment dimension is an empty stub
		// (eshu-hq/eshu#11493) instead of a fact_records scan.
		environmentKinds []string
	}{
		{
			name:             "legacy_list",
			query:            ListFindingsQuery,
			repositoryExpr:   "fact.payload->>'repository_id'",
			environmentKinds: []string{"reducer_ci_cd_run_correlation"},
		},
		{
			name:             "winners_list",
			query:            ListFindingsFromWinnersQuery,
			repositoryExpr:   "w.repository_id",
			environmentKinds: []string{"reducer_ci_cd_run_correlation"},
		},
		{
			name:             "aggregate",
			query:            AggregateCanonicalFactsCTE,
			repositoryExpr:   "fact.payload->>'repository_id'",
			environmentKinds: []string{"reducer_ci_cd_run_correlation"},
		},
		{
			name:             "explain",
			query:            ExplainFindingQuery,
			repositoryExpr:   "fact.payload->>'repository_id'",
			environmentKinds: []string{"WHERE '' <> ''"},
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			want := []string{
				"runtime_filter_repositories AS MATERIALIZED",
				"reducer_workload_identity",
				"reducer_service_catalog_correlation",
				"runtime_filter.repository_id = " + tc.repositoryExpr,
			}
			for _, want := range append(want, tc.environmentKinds...) {
				if !strings.Contains(tc.query, want) {
					t.Fatalf("query missing current runtime-filter marker %q:\n%s", want, tc.query)
				}
			}
			if tc.name == "explain" && strings.Contains(tc.query, "reducer_ci_cd_run_correlation") {
				t.Fatalf("explain query scans the pruned empty environment dimension:\n%s", tc.query)
			}
		})
	}
}

func TestSupplyChainImpactRuntimeFiltersNeverUseStaleBakedMembership(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		query     string
		forbidden []string
	}{
		{
			name:  "legacy_list",
			query: ListFindingsQuery,
			forbidden: []string{
				"OR fact.payload->'service_ids' ?",
				"OR fact.payload->'workload_ids' ?",
				"OR fact.payload->'environments' ?",
			},
		},
		{
			name:  "winners_list",
			query: ListFindingsFromWinnersQuery,
			forbidden: []string{
				"OR w.service_ids ?",
				"OR w.workload_ids ?",
				"OR w.environments ?",
			},
		},
		{
			name:  "aggregate",
			query: AggregateCanonicalFactsCTE,
			forbidden: []string{
				"OR fact.payload->'service_ids' ?",
				"OR fact.payload->'workload_ids' ?",
				"OR fact.payload->'environments' ?",
			},
		},
		{
			name:  "explain",
			query: ExplainFindingQuery,
			forbidden: []string{
				"OR fact.payload->'service_ids' ?",
				"OR fact.payload->'workload_ids' ?",
				"OR fact.payload->'environments' ?",
			},
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, forbidden := range tc.forbidden {
				if strings.Contains(tc.query, forbidden) {
					t.Fatalf("query retains stale baked runtime membership %q:\n%s", forbidden, tc.query)
				}
			}
		})
	}
}

func TestSupplyChainImpactRuntimeFilterMirrorsRuntimeContextTruthRules(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"runtime_workload_identity_matches AS MATERIALIZED",
		"runtime_service_matches AS MATERIALIZED",
		"runtime_environment_matches AS MATERIALIZED",
		"payload->'entity_keys'",
		"jsonb_typeof(payload->'entity_keys') IN ('array', 'string')",
		"jsonb_typeof(payload->'workload_id') = 'string'",
		"jsonb_typeof(payload->'service_id') = 'string'",
		"jsonb_typeof(payload->'environment') = 'string'",
		"jsonb_typeof(payload->'entity_keys') = 'string'",
		"LIKE 'workload:%'",
		"BTRIM(payload->>'workload_id')",
		"BTRIM(payload->>'service_id')",
		"BTRIM(payload->>'environment')",
		"BTRIM(env_match.payload->>'environment')",
		"BTRIM(env_fact.payload->>'environment')",
		"payload->>'repository_id' = ANY($18::text[])",
		"BTRIM(COALESCE(payload->>'outcome', '')) IN ('', 'exact', 'derived')",
		"LOWER(BTRIM(COALESCE(payload->>'provenance_only', ''))) <> 'true'",
		"runtime_scope.active_generation_id = runtime_fact.generation_id",
		"runtime_generation.status = 'active'",
		"is_tombstone = FALSE",
	} {
		query := supplyChainImpactRuntimeFilterCTE("$8", "$9", "$10", "$18", "$19")
		if !strings.Contains(query, want) {
			t.Fatalf("runtime filter CTE missing truth-rule marker %q:\n%s", want, query)
		}
	}
}

func TestSupplyChainImpactRuntimeFiltersApplyCallerGrantBeforeMembership(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name              string
		query             string
		repositoriesParam string
		scopesParam       string
	}{
		{
			name:              "legacy_list",
			query:             ListFindingsQuery,
			repositoriesParam: "$22",
			scopesParam:       "$23",
		},
		{
			name:              "winners_list",
			query:             ListFindingsFromWinnersQuery,
			repositoriesParam: "$22",
			scopesParam:       "$23",
		},
		{
			name:              "aggregate",
			query:             AggregateCanonicalFactsCTE,
			repositoriesParam: "$18",
			scopesParam:       "$19",
		},
		{
			name:              "explain",
			query:             ExplainFindingQuery,
			repositoriesParam: "$11",
			scopesParam:       "$12",
		},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, want := range []string{
				"runtime_filter_repository_candidates.scope_id = ANY(" + tc.scopesParam + "::text[])",
				"runtime_filter_repository_candidates.repository_id = ANY(" + tc.repositoriesParam + "::text[])",
			} {
				if !strings.Contains(tc.query, want) {
					t.Fatalf("query missing runtime-filter authorization marker %q:\n%s", want, tc.query)
				}
			}
		})
	}
}

func TestSupplyChainImpactInventoryQueryPreservesRuntimeScopePatterns(t *testing.T) {
	t.Parallel()

	query := InventoryQuery("fact.payload->>'impact_status'")
	for _, want := range []string{
		"SELECT fact.payload->>'impact_status' AS bucket",
		"LIKE 'repository:%'",
		"LIKE 'git-repository-scope:%'",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("inventory query missing %q:\n%s", want, query)
		}
	}
	if strings.Contains(query, "%!") {
		t.Fatalf("inventory query contains fmt corruption:\n%s", query)
	}
}

func TestSupplyChainImpactInventoryGroupExpressionEnumIsClosed(t *testing.T) {
	t.Parallel()

	cases := []InventoryDimension{
		InventoryByStatus,
		InventoryByPriorityBucket,
		InventoryBySeverity,
		InventoryByRepository,
		InventoryByEcosystem,
	}
	for _, dim := range cases {
		if _, err := supplyChainImpactInventoryGroupExpression(dim); err != nil {
			t.Fatalf("dimension %q must be supported: %v", dim, err)
		}
	}
	if _, err := supplyChainImpactInventoryGroupExpression("language"); err == nil {
		t.Fatal("supplyChainImpactInventoryGroupExpression must reject unknown dimensions to keep SQL substitution safe")
	}
}

func TestSupplyChainImpactRuntimeFilterIncludesDigestScopedKubernetesNamespaceEnvironment(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name              string
		query             string
		subjectDigestExpr string
	}{
		{name: "legacy_list", query: ListFindingsQuery, subjectDigestExpr: "fact.payload->>'subject_digest'"},
		{name: "winners_list", query: ListFindingsFromWinnersQuery, subjectDigestExpr: "w.subject_digest"},
		{name: "supports_list", query: ListFindingsFromSupportsQuery, subjectDigestExpr: "fact.subject_digest"},
		{name: "aggregate_legacy", query: AggregateCanonicalFactsCTE, subjectDigestExpr: "fact.payload->>'subject_digest'"},
		{name: "aggregate_winners", query: AggregateWinnersCombinedCountQuery, subjectDigestExpr: "w.subject_digest"},
		{name: "aggregate_supports", query: AggregateSupportsCombinedCountQuery, subjectDigestExpr: "fact.subject_digest"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, want := range []string{
				"runtime_kubernetes_environment_matches AS MATERIALIZED",
				"runtime_filter_digests AS MATERIALIZED",
				"'reducer_kubernetes_correlation'",
				"FROM kubernetes_live_objects_current AS ns_obj",
				"ns_obj.kind = 'Namespace'",
				"app.kubernetes.io/environment",
				"runtime_digest_filter.subject_digest = " + tc.subjectDigestExpr,
			} {
				if !strings.Contains(tc.query, want) {
					t.Fatalf("%s query missing #12160 digest runtime-filter marker %q", tc.name, want)
				}
			}
		})
	}

	// Explain queries bind literal empty environment "''" and MUST prune the
	// K8s namespace environment CTE to a table-free empty stub (0-scan).
	for _, forbidden := range []string{
		"reducer_kubernetes_correlation",
		"kubernetes_live.namespace",
		"kubernetes_live_objects_current",
		"app.kubernetes.io/environment",
	} {
		if strings.Contains(ExplainFindingQuery, forbidden) {
			t.Fatalf("ExplainFindingQuery still scans pruned K8s environment dimension (%q)", forbidden)
		}
	}

	// Parameterized list/aggregate queries gate runtime_filter_digests on
	// environmentParam <> '' so force_generic_plan puts a One-Time Filter on
	// the digest CTE too when environment is unset.
	for _, tc := range []struct {
		name     string
		query    string
		envParam string
	}{
		{name: "winners_list", query: ListFindingsFromWinnersQuery, envParam: "$11"},
		{name: "aggregate_winners", query: AggregateWinnersCombinedCountQuery, envParam: "$10"},
	} {
		want := "FROM runtime_kubernetes_environment_matches\n  WHERE " + tc.envParam + " <> ''"
		if !strings.Contains(tc.query, want) {
			t.Fatalf("%s runtime_filter_digests missing empty-env gate %q", tc.name, want)
		}
	}

	// Runtime-context digest lookup bounds latest_namespace_envs to the page's
	// matched (cluster_id, namespace) pairs instead of scanning all fleet namespaces.
	for _, want := range []string{
		"digest_namespace_pairs AS MATERIALIZED",
		"FROM kubernetes_live_objects_current AS ns_obj",
		"ns_obj.kind = 'Namespace'",
		"ns_obj.api_version = 'v1'",
		"ns_obj.namespace = ''",
		"ns_obj.cluster_id = pair.cluster_id",
		"ns_obj.name = pair.namespace",
		"ORDER BY ns_obj.observed_at DESC, ns_obj.object_id DESC",
		"LIMIT 1",
	} {
		if !strings.Contains(SelectKubernetesNamespaceEnvironmentsByDigestQuery, want) {
			t.Fatalf("SelectKubernetesNamespaceEnvironmentsByDigestQuery missing bounded-lookup marker %q", want)
		}
	}
	if strings.Contains(SelectKubernetesNamespaceEnvironmentsByDigestQuery, "AND EXISTS (SELECT 1 FROM digest_correlations)") {
		t.Fatal("SelectKubernetesNamespaceEnvironmentsByDigestQuery still carries unbounded fleet-wide namespace scan EXISTS")
	}
}
