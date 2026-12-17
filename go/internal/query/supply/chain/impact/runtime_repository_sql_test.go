// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"strings"
	"testing"
)

func TestSupplyChainRuntimeRepositoryDecoderIsSharedByFilterAndHydration(t *testing.T) {
	t.Parallel()

	filterJoin := supplyChainRuntimeRepositoryDecoderJoin(
		"runtime_fact.payload",
		"runtime_fact.scope_id",
		"runtime_repository",
	)
	filterQuery := supplyChainImpactRuntimeFilterCTE("$9", "$10", "$11", "$22", "$23")
	if !strings.Contains(filterQuery, filterJoin) {
		t.Fatal("runtime filter query does not contain the shared repository decoder")
	}

	hydrationJoin := supplyChainRuntimeRepositoryDecoderJoin(
		"fact.payload",
		"fact.scope_id",
		"runtime_repository",
	)
	if !strings.Contains(SelectRuntimeContextQuery, hydrationJoin) {
		t.Fatal("runtime-context hydration query does not contain the shared repository decoder")
	}
	// $1 is the candidate set: kinds are inline literals since #11447/#12445
	// (the closure arm covers all four, plus the CI seek arm and the exception arm),
	// so the planner can prove kind-partial index predicates at plan time.
	if !strings.Contains(SelectRuntimeContextQuery,
		"runtime_repository.repository_id = ANY($1::text[])") {
		t.Fatal("runtime-context hydration does not authorize the canonical decoded repository")
	}
	for _, want := range []string{
		"jsonb_typeof(runtime_fact.payload->'repository_id') = 'string'",
		"jsonb_typeof(runtime_fact.payload->'repo_id') = 'string'",
		"jsonb_typeof(runtime_fact.payload->'scope_id') = 'string'",
	} {
		if !strings.Contains(filterJoin, want) {
			t.Fatalf("runtime repository decoder missing string-only marker %q:\n%s", want, filterJoin)
		}
	}
}

// TestSupplyChainKubernetesNamespaceLatestActiveReadsReadModel pins the
// #12920 PR1 migration: the latest-active namespace leg reads
// kubernetes_live_objects_current Namespace rows (name is the namespace,
// because Namespace rows are cluster-scoped), keeps the #5434 label
// decoder on the labels column, ranks duplicate (cluster_id, name) rows
// by (observed_at DESC, object_id DESC), admits only core v1
// cluster-scoped rows on an active cluster scope, and never touches
// fact_records or columns outside the standard read-model grant set.
func TestSupplyChainKubernetesNamespaceLatestActiveReadsReadModel(t *testing.T) {
	t.Parallel()

	sql := supplyChainKubernetesNamespaceLatestActiveSQL("")
	for _, want := range []string{
		"FROM kubernetes_live_objects_current AS ns_obj",
		"ns_obj.kind = 'Namespace'",
		"ns_obj.api_version = 'v1'",
		"ns_obj.namespace = ''",
		"JOIN ingestion_scopes AS ns_scope",
		"ns_scope.scope_kind = 'cluster'",
		"ns_scope.active_generation_id IS NOT NULL",
		"JOIN scope_generations AS ns_generation",
		"ns_generation.generation_id = ns_scope.active_generation_id",
		"ns_generation.status = 'active'",
		"ns_obj.name AS namespace",
		"ns_obj.scope_id AS ns_scope_id",
		"jsonb_typeof(ns_obj.labels->'environment') = 'string'",
		"jsonb_typeof(ns_obj.labels->'app.kubernetes.io/environment') = 'string'",
		"PARTITION BY ns_obj.cluster_id,\n                            ns_obj.name",
		"ORDER BY ns_obj.observed_at DESC,\n                        ns_obj.object_id DESC",
		"ns_ranked.ns_rank = 1",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("latest-active namespace SQL missing %q:\n%s", want, sql)
		}
	}
	for _, forbidden := range []string{
		"fact_records",
		"kubernetes_live.namespace",
		"ns_obj.uid",
		"fencing_token",
		"row_updated_at",
		"ns_obj.environment",
		"ns_obj.generation_id",
	} {
		if strings.Contains(sql, forbidden) {
			t.Fatalf("latest-active namespace SQL still references %q:\n%s", forbidden, sql)
		}
	}

	// The runtime-filter CTE grant clause must authorize on the read
	// model's scope_id column, not the removed ns_scope join alias.
	if !strings.Contains(supplyChainKubernetesFilterEnvironmentMatchesCTESQL, "ns_obj.scope_id = ANY(%[5]s::text[])") {
		t.Fatalf("runtime-filter CTE does not grant on ns_obj.scope_id:\n%s", supplyChainKubernetesFilterEnvironmentMatchesCTESQL)
	}
	if strings.Contains(supplyChainKubernetesFilterEnvironmentMatchesCTESQL, "ns_scope.scope_id = ANY") {
		t.Fatalf("runtime-filter CTE still grants on ns_scope alias instead of ns_obj.scope_id:\n%s", supplyChainKubernetesFilterEnvironmentMatchesCTESQL)
	}
	if !strings.Contains(supplyChainKubernetesCorrelationExactDigestPredicatesSQL("corr_fact"), "corr_fact.domain_family = 'reducer_derived'") {
		t.Fatalf("correlation predicates do not prune fact_records partitions:\n%s", supplyChainKubernetesCorrelationExactDigestPredicatesSQL("corr_fact"))
	}
	// The digest-page hydration leg now reads the read model too: its
	// namespace probe must not scan fact_records for kubernetes_live.namespace,
	// while the correlation leg keeps its reducer_derived partition prune.
	for _, want := range []string{
		"FROM kubernetes_live_objects_current AS ns_obj",
		"ns_obj.cluster_id = pair.cluster_id",
		"ns_obj.name = pair.namespace",
		"corr_fact.domain_family = 'reducer_derived'",
	} {
		if !strings.Contains(SelectKubernetesNamespaceEnvironmentsByDigestQuery, want) {
			t.Fatalf("digest namespace lookup missing %q:\n%s", want, SelectKubernetesNamespaceEnvironmentsByDigestQuery)
		}
	}
	for _, forbidden := range []string{
		"kubernetes_live.namespace",
		"fact.domain_family = 'kubernetes_runtime'",
		"ns_fact",
		"ns_obj.generation_id",
		"ns_obj.uid",
		"ns_obj.environment",
		"fencing_token",
	} {
		if strings.Contains(SelectKubernetesNamespaceEnvironmentsByDigestQuery, forbidden) {
			t.Fatalf("digest namespace lookup still references %q:\n%s", forbidden, SelectKubernetesNamespaceEnvironmentsByDigestQuery)
		}
	}
	// The sibling correlation leg keeps its fact_records source.
	if !strings.Contains(supplyChainKubernetesFilterEnvironmentMatchesCTESQL, "'reducer_kubernetes_correlation'") {
		t.Fatalf("runtime-filter CTE lost correlation leg:\n%s", supplyChainKubernetesFilterEnvironmentMatchesCTESQL)
	}
}
