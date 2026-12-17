// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #9873 disposable PostgreSQL 18 proof of the winners-sourced grouped inventory (service_id, workload_id, environment): a two-service finding counts in both buckets, unmapped findings land in the unattributed bucket, each bucket equals the count route for filter=X (including the workload entity_keys leg, a BTRIM-ed environment, and the ECS deployment-account leg whose ECR registry-inventory facts attribute nothing), a repository grant and a scope-id-only grant each hide an ungranted-only service and mark a partly hidden service partial, a central catalog scope grant keeps count parity, operator suppression expiry is evaluated at read time, ordering and truncation keep the whole-set distinct count, and an absent watermark or an off gate answers the typed unavailable error; reads ESHU_GROUPED_INVENTORY_PROOF_DSN with its disposable opt-in
//eshu:readiness:env ESHU_GROUPED_INVENTORY_PROOF_DISPOSABLE ESHU_GROUPED_INVENTORY_PROOF_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// groupedLiveOperatorExpiry is the future expiry of the one operator
// suppression that still hides a finding at seed time.
var groupedLiveOperatorExpiry = time.Now().UTC().Add(time.Hour)

// TestGroupedInventoryStoreWinnersLive drives PostgresGroupedInventoryStore and
// the existing PostgresAggregateStore count route against one seeded
// production-schema database with real materialized winners. It covers the
// ungranted read; granted calls are answered from the supports table and proven
// in grouped_inventory_supports_live_test.go.
func TestGroupedInventoryStoreWinnersLive(t *testing.T) {
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t,
		os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DSN"),
		os.Getenv("ESHU_GROUPED_INVENTORY_PROOF_DISPOSABLE"),
		5*time.Minute,
		func(ctx context.Context, db *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db})
		},
	)
	seedGroupedInventoryLive(t, ctx, database)
	// The winners build reads the supports table, so fill it with the real
	// backfill before the rebuild.
	runSupportsBackfillToCompletion(t, ctx, database)
	if err := storagepostgres.NewSupplyChainImpactWinnersStore(storagepostgres.SQLDB{DB: database}).
		RebuildAllWinners(ctx); err != nil {
		t.Fatalf("RebuildAllWinners: %v", err)
	}

	store := PostgresGroupedInventoryStore{DB: database, ReadFromWinners: true}
	counts := PostgresAggregateStore{DB: database}
	// base carries no profile filter, which reads the winners table alone; the
	// precise profile reads the winners table plus the supplement (route V), and
	// every seeded finding is precise-eligible, so the set is the same.
	base := AggregateFilter{}
	read := func(t *testing.T, s PostgresGroupedInventoryStore, filter AggregateFilter, dimension GroupedInventoryDimension, limit int) GroupedInventoryPage {
		t.Helper()
		page, err := s.SupplyChainImpactGroupedInventory(ctx, filter, dimension, limit, 0)
		if err != nil {
			t.Fatalf("SupplyChainImpactGroupedInventory(%s): %v", dimension, err)
		}
		return page
	}
	total := func(t *testing.T, filter AggregateFilter) int {
		t.Helper()
		count, err := counts.CountSupplyChainImpactFindings(ctx, filter)
		if err != nil {
			t.Fatalf("CountSupplyChainImpactFindings: %v", err)
		}
		return count.TotalFindings
	}

	t.Run("service buckets fan out and match the count route", func(t *testing.T) {
		page := read(t, store, base, GroupedInventoryByService, 50)
		got := groupedLiveCounts(page)
		want := map[string]int{"service:a": 3, "service:b": 2, "service:c": 1, "service:d": 1, "": 1}
		assertGroupedLiveCounts(t, got, want)
		if page.DistinctFindings != 6 || page.DistinctFindings != total(t, base) {
			t.Fatalf("DistinctFindings = %d, want 6 and the count route total %d", page.DistinctFindings, total(t, base))
		}
		for _, row := range page.Rows {
			if row.Unattributed {
				if row.Completeness != GroupCompletenessUnattributed {
					t.Fatalf("unattributed completeness = %q", row.Completeness)
				}
				continue
			}
			if row.Completeness != GroupCompletenessComplete {
				t.Fatalf("%s completeness = %q, want complete unscoped", row.Value, row.Completeness)
			}
			filter := base
			filter.ServiceID = row.Value
			if want := total(t, filter); row.Count != want {
				t.Fatalf("bucket %s = %d, count route service_id=%s = %d", row.Value, row.Count, row.Value, want)
			}
		}
		a := groupedLiveRow(t, page, "service:a")
		if a.MaxPriorityScore != 90 || a.ByImpactStatus["affected_exact"] != 3 || a.BySeverity["critical"] != 1 {
			t.Fatalf("service:a = %#v", a)
		}
	})

	t.Run("workload and environment buckets match their filters", func(t *testing.T) {
		workloads := read(t, store, base, GroupedInventoryByWorkload, 50)
		assertGroupedLiveCounts(t, groupedLiveCounts(workloads), map[string]int{
			"workload:w1": 2, "workload:w2": 2, "workload:w3": 1, "": 3,
		})
		environments := read(t, store, base, GroupedInventoryByEnvironment, 50)
		assertGroupedLiveCounts(t, groupedLiveCounts(environments), map[string]int{"prod": 2, "qa": 1, "": 3})
		for _, row := range append(workloads.Rows, environments.Rows...) {
			if row.Unattributed {
				continue
			}
			filter := base
			if row.Dimension == GroupedInventoryByWorkload {
				filter.WorkloadID = row.Value
			} else {
				filter.Environment = row.Value
			}
			if want := total(t, filter); row.Count != want {
				t.Fatalf("%s bucket %q = %d, count route = %d", row.Dimension, row.Value, row.Count, want)
			}
		}
		composed := base
		composed.ServiceID = "service:a"
		assertGroupedLiveCounts(t, groupedLiveCounts(read(t, store, composed, GroupedInventoryByEnvironment, 50)),
			map[string]int{"prod": 2, "qa": 1})
	})

	t.Run("operator suppression expiry is evaluated at read time", func(t *testing.T) {
		withSuppressed := base
		withSuppressed.IncludeSuppressed = true
		assertGroupedLiveCounts(t, groupedLiveCounts(read(t, store, withSuppressed, GroupedInventoryByService, 50)),
			map[string]int{"service:a": 3, "service:b": 2, "service:c": 1, "service:d": 2, "": 1})
		later := groupedLiveOperatorExpiry.Add(time.Minute)
		future := store
		future.Now = func() time.Time { return later }
		page := read(t, future, base, GroupedInventoryByService, 50)
		d := groupedLiveRow(t, page, "service:d")
		if d.Count != 2 {
			t.Fatalf("service:d after expiry = %d, want 2 (the hidden suppression expired)", d.Count)
		}
		// The watermark is now older than the freshness window for this clock.
		if d.Completeness != GroupCompletenessReadModelUnavailable || page.Freshness.State != packet.FreshnessLabelStale {
			t.Fatalf("service:d completeness/freshness = %q/%q, want read_model_unavailable/stale", d.Completeness, page.Freshness.State)
		}
		laterCounts := PostgresAggregateStore{DB: database, Now: func() time.Time { return later }}
		filter := base
		filter.ServiceID = "service:d"
		count, err := laterCounts.CountSupplyChainImpactFindings(ctx, filter)
		if err != nil || count.TotalFindings != 2 {
			t.Fatalf("count route after expiry = %d (%v), want 2", count.TotalFindings, err)
		}
	})

	t.Run("ordering and truncation keep the whole-set distinct count", func(t *testing.T) {
		page := read(t, store, base, GroupedInventoryByService, 2)
		if len(page.Rows) != 2 || page.Rows[0].Value != "service:a" || page.Rows[1].Value != "service:b" {
			t.Fatalf("first page = %#v, want service:a then service:b (max 90, count 3 then 2)", page.Rows)
		}
		if page.DistinctFindings != 6 {
			t.Fatalf("truncated DistinctFindings = %d, want whole-set 6", page.DistinctFindings)
		}
		all := read(t, store, base, GroupedInventoryByService, 50)
		order := make([]string, 0, len(all.Rows))
		for _, row := range all.Rows {
			order = append(order, row.Value)
		}
		want := []string{"service:a", "service:b", "service:c", "service:d", ""}
		if len(order) != len(want) {
			t.Fatalf("order = %q, want %q", order, want)
		}
		for i := range want {
			if order[i] != want[i] {
				t.Fatalf("order = %q, want %q", order, want)
			}
		}
	})

	t.Run("kubernetes namespace environment attribution positive negative ambiguous parity", func(t *testing.T) {
		runGroupedInventoryK8sNamespaceEnvLive(t, ctx, database)
	})

	t.Run("kubernetes namespace environment corpus-scale EXPLAIN custom and generic", func(t *testing.T) {
		runK8sNamespaceEnvCorpusScaleExplainLive(t, ctx, database)
	})

	t.Run("aws image reference environment attribution positive negative unattributed exact", func(t *testing.T) {
		runGroupedInventoryAWSImageReferenceEnvLive(t, ctx, database)
	})

	t.Run("gate off and absent watermark answer the typed error", func(t *testing.T) {
		off := PostgresGroupedInventoryStore{DB: database}
		if _, err := off.SupplyChainImpactGroupedInventory(ctx, base, GroupedInventoryByService, 10, 0); !errors.Is(err, ErrGroupedInventoryReadModelUnavailable) {
			t.Fatalf("gate off err = %v", err)
		}
		if _, err := database.ExecContext(ctx, `DELETE FROM supply_chain_impact_winners_materialization`); err != nil {
			t.Fatalf("delete watermark: %v", err)
		}
		if _, err := store.SupplyChainImpactGroupedInventory(ctx, base, GroupedInventoryByService, 10, 0); !errors.Is(err, ErrGroupedInventoryReadModelUnavailable) {
			t.Fatalf("absent watermark err = %v", err)
		}
	})
}

func groupedLiveCounts(page GroupedInventoryPage) map[string]int {
	out := map[string]int{}
	for _, row := range page.Rows {
		out[row.Value] = row.Count
	}
	return out
}

func assertGroupedLiveCounts(t *testing.T, got, want map[string]int) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("buckets = %v, want %v", got, want)
	}
	for value, count := range want {
		if got[value] != count {
			t.Fatalf("buckets = %v, want %v", got, want)
		}
	}
}

func groupedLiveRow(t *testing.T, page GroupedInventoryPage, value string) GroupedInventoryRow {
	t.Helper()
	for _, row := range page.Rows {
		if row.Value == value {
			return row
		}
	}
	t.Fatalf("bucket %q missing from %v", value, groupedLiveCounts(page))
	return GroupedInventoryRow{}
}

// seedGroupedInventoryLive seeds six repositories. r1 maps to service:a and
// service:b, workload:w1 (and workload:w2 only through entity_keys), and prod;
// r2 maps to service:a, workload:w3 (catalog), and " qa "; r3 maps only to
// service:c; r4 is unmapped; r5 maps to service:d and carries one expired and
// one still-active operator suppression; r6 maps to service:a and has no
// findings. A superseded-generation service fact on r4 must be ignored.
func seedGroupedInventoryLive(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	for _, repo := range []string{"r1", "r2", "r3", "r4", "r5", "r6"} {
		groupedLiveScope(t, ctx, database, "git-repository-scope:repository:"+repo, "gen:"+repo)
	}
	groupedLiveScope(t, ctx, database, supplyChainImpactOperatorSuppressionScopeID, "gen:operator")
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ('gen:r4:old', 'git-repository-scope:repository:r4', 'synthetic', NOW(), NOW(), 'superseded', NOW(), '{}'::jsonb)`); err != nil {
		t.Fatalf("insert superseded generation: %v", err)
	}

	runtime := []struct {
		repo, kind, generation string
		payload                map[string]any
	}{
		{"r1", serviceCatalogCorrelationFactKind, "", map[string]any{"service_id": "service:a", "outcome": "exact"}},
		{"r1", serviceCatalogCorrelationFactKind, "", map[string]any{"service_id": "service:b", "outcome": "derived"}},
		{"r1", "reducer_workload_identity", "", map[string]any{"workload_id": "workload:w1", "entity_keys": []string{"workload:w2", "k8s:r1"}}},
		{"r1", cicdRunCorrelationFactKind, "", map[string]any{"environment": "prod", "outcome": "exact"}},
		{"r2", serviceCatalogCorrelationFactKind, "", map[string]any{"service_id": "service:a", "workload_id": "workload:w3", "outcome": "exact"}},
		{"r2", serviceCatalogCorrelationFactKind, "", map[string]any{"service_id": "service:rejected", "outcome": "ambiguous"}},
		{"r2", cicdRunCorrelationFactKind, "", map[string]any{"environment": " qa ", "outcome": "exact"}},
		{"r3", serviceCatalogCorrelationFactKind, "", map[string]any{"service_id": "service:c", "outcome": "exact"}},
		{"r4", serviceCatalogCorrelationFactKind, "gen:r4:old", map[string]any{"service_id": "service:stale", "outcome": "exact"}},
		{"r5", serviceCatalogCorrelationFactKind, "", map[string]any{"service_id": "service:d", "outcome": "exact"}},
		{"r6", serviceCatalogCorrelationFactKind, "", map[string]any{"service_id": "service:a", "outcome": "exact"}},
	}
	for i, fact := range runtime {
		fact.payload["repository_id"] = "repository:" + fact.repo
		generation := fact.generation
		if generation == "" {
			generation = "gen:" + fact.repo
		}
		groupedLiveFact(t, ctx, database, "runtime:"+string(rune('a'+i)), "git-repository-scope:repository:"+fact.repo, generation, fact.kind, fact.payload)
	}

	findings := []struct {
		id, repo string
		score    int
		cvss     float64
	}{
		{"f1", "r1", 90, 9.5},
		{"f2", "r1", 50, 7.5},
		{"f3", "r2", 70, 7.0},
		{"f4", "r3", 80, 8.0},
		{"f5", "r4", 30, 4.0},
		{"f6", "r5", 60, 6.0},
		{"f7", "r5", 55, 5.0},
	}
	for _, finding := range findings {
		payload := groupedLiveFindingPayload(finding.id, finding.repo, finding.score, finding.cvss)
		groupedLiveFact(t, ctx, database, "finding:"+finding.id, "git-repository-scope:repository:"+finding.repo, "gen:"+finding.repo, FindingFactKind, payload)
	}
	for id, expiresAt := range map[string]string{
		"f6": time.Now().UTC().Add(-time.Hour).Format(time.RFC3339),
		"f7": groupedLiveOperatorExpiry.Format(time.RFC3339),
	} {
		payload := groupedLiveFindingPayload(id, "r5", 0, 0)
		delete(payload, "finding_id")
		delete(payload, "priority_score")
		delete(payload, "cvss_score")
		payload["suppression_state"] = "accepted_risk"
		payload["suppression"] = map[string]any{"state": "accepted_risk", "expires_at": expiresAt}
		groupedLiveFact(t, ctx, database, "operator:"+id, supplyChainImpactOperatorSuppressionScopeID, "gen:operator", FindingFactKind, payload)
	}
}

func groupedLiveFindingPayload(id, repo string, score int, cvss float64) map[string]any {
	return map[string]any{
		"finding_id":        "finding:" + id,
		"cve_id":            "CVE-2026-" + id,
		"package_id":        "pkg:npm/example-" + id + "@1.0.0",
		"repository_id":     "repository:" + repo,
		"impact_status":     "affected_exact",
		"detection_profile": ProfilePrecise,
		"observed_version":  "1.0.0",
		"match_reason":      "npm_semver_affected_range",
		"cvss_score":        cvss,
		"priority_score":    score,
		"priority_bucket":   "high",
		"suppression_state": "active",
		"service_ids":       []string{},
		"workload_ids":      []string{},
		"environments":      []string{},
	}
}

func groupedLiveScope(t *testing.T, ctx context.Context, database *sql.DB, scopeID, generationID string) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'synthetic', 'synthetic', $1, 'synthetic', $1, NOW(), NOW(), 'active', $2, '{}'::jsonb)`, scopeID, generationID); err != nil {
		t.Fatalf("insert scope %s: %v", scopeID, err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'synthetic', NOW(), NOW(), 'active', NOW(), '{}'::jsonb)`, generationID, scopeID); err != nil {
		t.Fatalf("insert generation %s: %v", generationID, err)
	}
}

func groupedLiveFact(t *testing.T, ctx context.Context, database *sql.DB, factID, scopeID, generationID, kind string, payload map[string]any) {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal %s: %v", factID, err)
	}
	// The finding write stop refuses reducer_supply_chain_impact_finding
	// fact_records writes on an armed proof database (#10880 PR-C2 k). Plant
	// the frozen row inside a scoped window; the code under test then runs
	// armed. Correlation rows of other kinds pass through the same window
	// unharmed, and the window never runs the code under test.
	postgresproof.SeedFindingFacts(t, database, func() {
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence, source_system,
  source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ($1, $2, $3, $4, $1, '1.0.0', 'synthetic', 1, 'observed', 'synthetic', $1, NOW(), NOW(), $5::jsonb, fact_domain_family($4))`,
			factID, scopeID, generationID, kind, string(body)); err != nil {
			t.Fatalf("insert fact %s: %v", factID, err)
		}
	})
}

func groupedLiveNonEOLFindingPadBulk(t *testing.T, ctx context.Context, database *sql.DB, scopeID, generationID, repositoryID string, count int) {
	t.Helper()
	postgresproof.SeedFindingFacts(t, database, func() {
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence, source_system,
  source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT 'fact:eol_pad:' || LPAD(n::text, 4, '0'),
       $1, $2, $3, 'fact:eol_pad:' || LPAD(n::text, 4, '0'),
       '1.0.0', 'synthetic', 1, 'observed', 'synthetic',
       'fact:eol_pad:' || LPAD(n::text, 4, '0'), NOW(), NOW(),
       jsonb_build_object(
         'finding_id', 'finding:eol_pad:' || LPAD(n::text, 4, '0'),
         'cve_id', 'CVE-2026-' || LPAD(n::text, 4, '0'),
         'advisory_id', 'CVE-2026-' || LPAD(n::text, 4, '0'),
         'package_id', 'pkg:npm/pad-' || n,
         'impact_status', 'affected_exact',
         'repository_id', $4::text,
         'priority_score', 40,
         'priority_bucket', 'medium',
         'cvss_score', 5.0
       ), fact_domain_family($3)
FROM generate_series(1, $5::int) AS n`, scopeID, generationID, FindingFactKind, repositoryID, count); err != nil {
			t.Fatalf("seed %d non-EOL findings: %v", count, err)
		}
	})
}

// seedGroupedInventoryCentralCatalogLive adds a central catalog scope whose
// facts map repository:r7 and repository:r8 to service:e, with one finding in
// each repository's own scope.
func seedGroupedInventoryCentralCatalogLive(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	for _, repo := range []string{"r7", "r8"} {
		groupedLiveScope(t, ctx, database, "git-repository-scope:repository:"+repo, "gen:"+repo)
	}
	groupedLiveScope(t, ctx, database, "catalog:central", "gen:catalog")
	for _, repo := range []string{"r7", "r8"} {
		groupedLiveFact(t, ctx, database, "central:"+repo, "catalog:central", "gen:catalog", serviceCatalogCorrelationFactKind,
			map[string]any{"service_id": "service:e", "repository_id": "repository:" + repo, "outcome": "exact"})
	}
	groupedLiveFact(t, ctx, database, "finding:f8", "git-repository-scope:repository:r7", "gen:r7", FindingFactKind,
		groupedLiveFindingPayload("f8", "r7", 65, 6.5))
	groupedLiveFact(t, ctx, database, "finding:f9", "git-repository-scope:repository:r8", "gen:r8", FindingFactKind,
		groupedLiveFindingPayload("f9", "r8", 64, 6.4))
}

func groupedLiveClusterScope(t *testing.T, ctx context.Context, database *sql.DB, scopeID, generationID string) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'cluster', 'kubernetes_live', $1, 'kubernetes_live', $1, NOW(), NOW(), 'active', $2, '{}'::jsonb)`, scopeID, generationID); err != nil {
		t.Fatalf("insert cluster scope %s: %v", scopeID, err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'snapshot', NOW(), NOW(), 'active', NOW(), '{}'::jsonb)`, generationID, scopeID); err != nil {
		t.Fatalf("insert cluster generation %s: %v", generationID, err)
	}
}

func groupedLiveFactAt(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	factID, scopeID, generationID, kind string,
	observedAt time.Time,
	tombstone bool,
	payload map[string]any,
) {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal %s: %v", factID, err)
	}
	postgresproof.SeedFindingFacts(t, database, func() {
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence, source_system,
  source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES ($1, $2, $3, $4, $1, '1.0.0', 'kubernetes_live', 1, 'observed', 'kubernetes_live', $1, $5, $5, $6, $7::jsonb, fact_domain_family($4))`,
			factID, scopeID, generationID, kind, observedAt, tombstone, string(body)); err != nil {
			t.Fatalf("insert fact %s: %v", factID, err)
		}
	})
}

// groupedLiveNamespaceReadModel mirrors what the kubernetes/objects
// projector writes for one kubernetes_live.namespace fact into
// kubernetes_live_objects_current (#12920 PR1): a cluster-scoped Namespace
// row (name is the namespace, namespace column blank) keyed by
// (cluster_id, object_id), only when generationID is the scope's active
// generation, replacing labels wholesale when the incoming observed_at is
// no older than the stored row (the fencing-equal case every seed here
// uses), and deleting the row for a tombstone. Differential proof through
// the real projector lives in k8s_namespace_readmodel_live_test.go.
func groupedLiveNamespaceReadModel(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	scopeID, generationID, objectID, clusterID, namespace string,
	observedAt time.Time,
	tombstone bool,
	labels map[string]any,
) {
	t.Helper()
	if tombstone {
		if _, err := database.ExecContext(ctx, `
DELETE FROM kubernetes_live_objects_current WHERE cluster_id = $1 AND object_id = $2`, clusterID, objectID); err != nil {
			t.Fatalf("delete namespace read-model row %s: %v", objectID, err)
		}
		return
	}
	body, err := json.Marshal(labels)
	if err != nil {
		t.Fatalf("marshal namespace labels %s: %v", objectID, err)
	}
	if string(body) == "null" {
		body = []byte("{}")
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO kubernetes_live_objects_current (
  cluster_id, object_id, scope_id, generation_id, namespace, kind, name, labels, observed_at
)
SELECT $3, $4, $1, $2, '', 'Namespace', $5, $6::jsonb, $7
FROM ingestion_scopes AS s
WHERE s.scope_id = $1 AND s.active_generation_id = $2
ON CONFLICT (cluster_id, object_id) DO UPDATE SET
  scope_id = EXCLUDED.scope_id,
  generation_id = EXCLUDED.generation_id,
  name = EXCLUDED.name,
  labels = EXCLUDED.labels,
  observed_at = EXCLUDED.observed_at
WHERE EXCLUDED.observed_at >= kubernetes_live_objects_current.observed_at`,
		scopeID, generationID, clusterID, objectID, namespace, string(body), observedAt); err != nil {
		t.Fatalf("upsert namespace read-model row %s: %v", objectID, err)
	}
}

func groupedLiveK8sFindingPayload(id, cve, repo, digest, imageRef string, score int) map[string]any {
	payload := groupedLiveFindingPayload(id, repo, score, 8.0)
	payload["cve_id"] = cve
	if repo == "" {
		payload["repository_id"] = ""
	} else {
		payload["repository_id"] = "repository:" + repo
	}
	payload["subject_digest"] = digest
	payload["image_ref"] = imageRef
	return payload
}

// runGroupedInventoryK8sNamespaceEnvLive proves #12160 correlation-truth
// positive, negative, and ambiguous cases across plain winners, route V
// supplement, supports image_ref, count route, and findings list route.
func runGroupedInventoryK8sNamespaceEnvLive(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	const cve = "CVE-2026-12160"
	const sharedImage = "ghcr.io/example/12160:v1"
	now := time.Now().UTC()

	// Cluster scopes c1 and c2 (+ superseded generation on c1).
	groupedLiveClusterScope(t, ctx, database, "kubernetes_live:c1", "gen:c1:active")
	groupedLiveClusterScope(t, ctx, database, "kubernetes_live:c2", "gen:c2:active")
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, superseded_at, payload)
VALUES ('gen:c1:old', 'kubernetes_live:c1', 'snapshot', NOW(), NOW(), 'superseded', NOW(), '{}'::jsonb)`); err != nil {
		t.Fatalf("insert superseded c1 gen: %v", err)
	}
	for _, repo := range []string{"k12160_prod", "k12160_prec", "k12160_fall", "k12160_dual", "k12160_noleak", "k12160_neg", "k12160_ambig", "k12160_latest"} {
		groupedLiveScope(t, ctx, database, "git-repository-scope:repository:"+repo, "gen:"+repo)
	}
	groupedLiveScope(t, ctx, database, "image:standalone:12160", "gen:standalone:12160")

	// CI/CD fact for r_dual -> "prod" (tests dual CI/CD + K8s match = COUNT 1, no double-count).
	groupedLiveFact(t, ctx, database, "cicd:12160:dual", "git-repository-scope:repository:k12160_dual", "gen:k12160_dual", cicdRunCorrelationFactKind,
		map[string]any{"repository_id": "repository:k12160_dual", "environment": "prod", "outcome": "exact"})

	// Active kubernetes_live.namespace facts (#5434 label rules).
	ns := func(id, scopeID, genID, clusterID, namespace string, at time.Time, tombstone bool, labels map[string]any) {
		objectID := "kubernetes_live:" + clusterID + ":/v1/namespaces:" + namespace
		groupedLiveFactAt(t, ctx, database, id, scopeID, genID, "kubernetes_live.namespace", at, tombstone, map[string]any{
			"object_id":  objectID,
			"cluster_id": clusterID,
			"namespace":  namespace,
			"labels":     labels,
		})
		groupedLiveNamespaceReadModel(t, ctx, database, scopeID, genID, objectID, clusterID, namespace, at, tombstone, labels)
	}
	// Positive: app.kubernetes.io/environment: production -> prod
	ns("ns:12160:prod", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-prod", now, false,
		map[string]any{"app.kubernetes.io/environment": "production"})
	// Positive: precedence (environment: qa beats app.kubernetes.io/environment: production) -> qa
	ns("ns:12160:prec", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-prec", now, false,
		map[string]any{"environment": "qa", "app.kubernetes.io/environment": "production"})
	// Positive: fallback (environment: unknown-token falls through to app.kubernetes.io/environment: staging) -> stage
	ns("ns:12160:fall", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-fall", now, false,
		map[string]any{"environment": "unknown-token", "app.kubernetes.io/environment": "staging"})
	// Negative: unknown label custom-qa rejected; env: prod wrong key rejected; cluster/ns named prod with no labels rejected.
	ns("ns:12160:unknown", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-unknown", now, false,
		map[string]any{"environment": "custom-qa"})
	ns("ns:12160:wrongkey", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-wrongkey", now, false,
		map[string]any{"env": "prod"})
	ns("ns:12160:nolabels", "kubernetes_live:c1", "gen:c1:active", "c1", "prod", now, false,
		map[string]any{})
	// Negative: cross-cluster isolation: (c1, shared-ns) has prod, (c2, shared-ns) has NO labels.
	ns("ns:12160:c1-shared", "kubernetes_live:c1", "gen:c1:active", "c1", "shared-ns", now, false,
		map[string]any{"environment": "prod"})
	ns("ns:12160:c2-shared", "kubernetes_live:c2", "gen:c2:active", "c2", "shared-ns", now, false,
		map[string]any{})
	// Negative: tombstoned & superseded namespace facts excluded.
	ns("ns:12160:tomb", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-tomb", now, true,
		map[string]any{"environment": "prod"})
	ns("ns:12160:superseded", "kubernetes_live:c1", "gen:c1:old", "c1", "ns-superseded", now, false,
		map[string]any{"environment": "prod"})
	// Ambiguous/latest-wins:
	// (a) observed_at DESC: newer uat beats older dev
	ns("ns:12160:latest:old", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-latest", now.Add(-10*time.Minute), false,
		map[string]any{"environment": "dev"})
	ns("ns:12160:latest:new", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-latest", now.Add(-1*time.Minute), false,
		map[string]any{"environment": "uat"})
	// (b) tie-break fact_id DESC at equal observed_at: b (preview) beats a (sandbox)
	tieTime := now.Add(-5 * time.Minute)
	ns("ns:12160:tie:a", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-tie", tieTime, false,
		map[string]any{"environment": "sandbox"})
	ns("ns:12160:tie:b", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-tie", tieTime, false,
		map[string]any{"environment": "preview"})
	// (c) label removal: newer empty labels MUST NOT resurrect older prod
	ns("ns:12160:cleared:old", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-cleared", now.Add(-10*time.Minute), false,
		map[string]any{"environment": "prod"})
	ns("ns:12160:cleared:new", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-cleared", now.Add(-1*time.Minute), false,
		map[string]any{})

	// reducer_kubernetes_correlation facts.
	corr := func(id, scopeID, genID, clusterID, namespace, digest, outcome, joinMode, edgeKey string, provOnly any, tombstone bool) {
		groupedLiveFactAt(t, ctx, database, id, scopeID, genID, "reducer_kubernetes_correlation", now, tombstone, map[string]any{
			"cluster_id":        clusterID,
			"namespace":         namespace,
			"source_digest":     digest,
			"outcome":           outcome,
			"join_mode":         joinMode,
			"identity_edge_key": edgeKey,
			"provenance_only":   provOnly,
		})
	}
	// Positive correlations
	corr("corr:12160:prod", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-prod", "sha256:12160-prod", "exact", "digest", "", false, false)
	corr("corr:12160:prec", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-prec", "sha256:12160-prec", "exact", "digest", "", false, false)
	corr("corr:12160:fall", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-fall", "sha256:12160-fall", "exact", "digest", "", false, false)
	corr("corr:12160:dual", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-prod", "sha256:12160-dual", "exact", "digest", "", false, false)
	corr("corr:12160:standalone", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-prod", "sha256:12160-standalone", "exact", "digest", "", false, false)
	corr("corr:12160:noleak-d1", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-prod", "sha256:12160-noleak-d1", "exact", "digest", "", false, false)
	corr("corr:12160:latest", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-latest", "sha256:12160-latest", "exact", "digest", "", false, false)
	corr("corr:12160:tie", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-tie", "sha256:12160-tie", "exact", "digest", "", false, false)

	// Negative correlations (target rejected namespaces / cross-cluster / tombstoned / superseded / cleared)
	corr("corr:12160:unknown", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-unknown", "sha256:12160-unknown", "exact", "digest", "", false, false)
	corr("corr:12160:wrongkey", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-wrongkey", "sha256:12160-wrongkey", "exact", "digest", "", false, false)
	corr("corr:12160:nolabels", "kubernetes_live:c1", "gen:c1:active", "c1", "prod", "sha256:12160-nolabels", "exact", "digest", "", false, false)
	corr("corr:12160:c2-shared", "kubernetes_live:c2", "gen:c2:active", "c2", "shared-ns", "sha256:12160-c2-shared", "exact", "digest", "", false, false)
	corr("corr:12160:tomb-ns", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-tomb", "sha256:12160-tomb-ns", "exact", "digest", "", false, false)
	corr("corr:12160:sup-ns", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-superseded", "sha256:12160-sup-ns", "exact", "digest", "", false, false)
	corr("corr:12160:cleared", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-cleared", "sha256:12160-cleared", "exact", "digest", "", false, false)
	corr("corr:12160:tomb-corr", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-prod", "sha256:12160-tomb-corr", "exact", "digest", "", false, true)
	corr("corr:12160:sup-corr", "kubernetes_live:c1", "gen:c1:old", "c1", "ns-prod", "sha256:12160-sup-corr", "exact", "digest", "", false, false)

	// Ambiguous / non-exact / non-digest / provenance-only / edge-key / blank-digest correlations (all targeting ns-prod, MUST be rejected)
	corr("corr:12160:ambig", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-prod", "sha256:12160-ambig", "ambiguous", "digest", "", false, false)
	corr("corr:12160:unres", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-prod", "sha256:12160-unres", "unresolved", "digest", "", false, false)
	corr("corr:12160:derived", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-prod", "sha256:12160-derived", "derived", "digest", "", false, false)
	corr("corr:12160:prov", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-prod", "sha256:12160-prov", "exact", "digest", "", "true", false)
	corr("corr:12160:owner-ref", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-prod", "sha256:12160-owner-ref", "exact", "", "owner_reference:1", false, false)
	corr("corr:12160:edge-key", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-prod", "sha256:12160-edge-key", "exact", "digest", "edge:nonempty", false, false)
	corr("corr:12160:tag-mode", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-prod", "sha256:12160-tag-mode", "exact", "tag", "", false, false)
	corr("corr:12160:blank-digest", "kubernetes_live:c1", "gen:c1:active", "c1", "ns-prod", "   ", "exact", "digest", "", false, false)

	// Findings anchored by CVE-2026-12160 (all carry sharedImage so image_ref route covers the same corpus!).
	addFinding := func(id, scopeID, genID, repo, digest string, score int) {
		groupedLiveFact(t, ctx, database, "finding:12160:"+id, scopeID, genID, FindingFactKind,
			groupedLiveK8sFindingPayload("12160-"+id, cve, repo, digest, sharedImage, score))
	}
	// Expected attributed:
	// prod (4): prod, dual (deduped to 1!), standalone (repo=""), noleak-d1
	// qa (1): prec
	// stage (1): fall
	// uat (1): latest
	// preview (1): tie
	addFinding("prod", "git-repository-scope:repository:k12160_prod", "gen:k12160_prod", "k12160_prod", "sha256:12160-prod", 95)
	addFinding("prec", "git-repository-scope:repository:k12160_prec", "gen:k12160_prec", "k12160_prec", "sha256:12160-prec", 90)
	addFinding("fall", "git-repository-scope:repository:k12160_fall", "gen:k12160_fall", "k12160_fall", "sha256:12160-fall", 85)
	addFinding("dual", "git-repository-scope:repository:k12160_dual", "gen:k12160_dual", "k12160_dual", "sha256:12160-dual", 80)
	addFinding("standalone", "image:standalone:12160", "gen:standalone:12160", "", "sha256:12160-standalone", 75)
	addFinding("noleak-d1", "git-repository-scope:repository:k12160_noleak", "gen:k12160_noleak", "k12160_noleak", "sha256:12160-noleak-d1", 70)
	addFinding("latest", "git-repository-scope:repository:k12160_latest", "gen:k12160_latest", "k12160_latest", "sha256:12160-latest", 68)
	addFinding("tie", "git-repository-scope:repository:k12160_latest", "gen:k12160_latest", "k12160_latest", "sha256:12160-tie", 67)

	// Expected unattributed (18):
	// noleak-d2 (same repo as noleak-d1, idle digest), noleak-empty (same repo, empty digest)
	// + 9 negative + 7 ambiguous
	addFinding("noleak-d2", "git-repository-scope:repository:k12160_noleak", "gen:k12160_noleak", "k12160_noleak", "sha256:12160-noleak-d2", 60)
	addFinding("noleak-empty", "git-repository-scope:repository:k12160_noleak", "gen:k12160_noleak", "k12160_noleak", "", 59)
	for i, digest := range []string{
		"sha256:12160-unknown",
		"sha256:12160-wrongkey",
		"sha256:12160-nolabels",
		"sha256:12160-c2-shared",
		"sha256:12160-tomb-ns",
		"sha256:12160-sup-ns",
		"sha256:12160-cleared",
		"sha256:12160-tomb-corr",
		"sha256:12160-sup-corr",
	} {
		addFinding("neg-"+string(rune('a'+i)), "git-repository-scope:repository:k12160_neg", "gen:k12160_neg", "k12160_neg", digest, 50-i)
	}
	for i, digest := range []string{
		"sha256:12160-ambig",
		"sha256:12160-unres",
		"sha256:12160-derived",
		"sha256:12160-prov",
		"sha256:12160-owner-ref",
		"sha256:12160-edge-key",
		"sha256:12160-tag-mode",
	} {
		addFinding("ambig-"+string(rune('a'+i)), "git-repository-scope:repository:k12160_ambig", "gen:k12160_ambig", "k12160_ambig", digest, 30-i)
	}

	// Re-run supports backfill & winners rebuild so all read models contain the new findings.
	if _, err := database.ExecContext(ctx, `
UPDATE supply_chain_impact_finding_supports_backfill
SET completed_at = NULL, cursor_scope_id = '', cursor_generation_id = '', cursor_fact_id = ''`); err != nil {
		t.Fatalf("reset supports backfill marker: %v", err)
	}
	runSupportsBackfillToCompletion(t, ctx, database)
	if err := storagepostgres.NewSupplyChainImpactWinnersStore(storagepostgres.SQLDB{DB: database}).
		RebuildAllWinners(ctx); err != nil {
		t.Fatalf("RebuildAllWinners: %v", err)
	}

	grouped := PostgresGroupedInventoryStore{DB: database, ReadFromWinners: true}
	countsLegacy := PostgresAggregateStore{DB: database}
	countsWinners := PostgresAggregateStore{DB: database, ReadFromWinners: true}
	findingsLegacy := PostgresFindingStore{DB: database}
	findingsWinners := PostgresFindingStore{DB: database, ReadFromWinners: true}

	wantBuckets := map[string]int{
		"prod":    4,
		"qa":      1,
		"stage":   1,
		"uat":     1,
		"preview": 1,
		"":        18,
	}

	// Verify all 3 unscoped grouped routes (plain winners, Route V supplement, supports image_ref).
	for name, filter := range map[string]AggregateFilter{
		"winners":    {CVEID: cve},
		"supplement": {CVEID: cve, DetectionProfile: ProfilePrecise},
		"image_ref":  {CVEID: cve, ImageRef: sharedImage},
	} {
		t.Run(name, func(t *testing.T) {
			page, err := grouped.SupplyChainImpactGroupedInventory(ctx, filter, GroupedInventoryByEnvironment, 50, 0)
			if err != nil {
				t.Fatalf("grouped(%s): %v", name, err)
			}
			assertGroupedLiveCounts(t, groupedLiveCounts(page), wantBuckets)
			if page.DistinctFindings != 26 {
				t.Fatalf("%s DistinctFindings = %d, want 26", name, page.DistinctFindings)
			}
			// Dual match breakdown must not double-count status or severity.
			prodRow := groupedLiveRow(t, page, "prod")
			if prodRow.ByImpactStatus["affected_exact"] != 4 || prodRow.BySeverity["high"] != 4 {
				t.Fatalf("%s prod breakdown = status:%v sev:%v, want 4/4 (no dual double-count)",
					name, prodRow.ByImpactStatus, prodRow.BySeverity)
			}
			// Every named bucket must match both legacy and winners count routes AND list routes.
			for _, row := range page.Rows {
				if row.Unattributed {
					continue
				}
				envFilter := filter
				envFilter.Environment = row.Value
				legCount, err := countsLegacy.CountSupplyChainImpactFindings(ctx, envFilter)
				if err != nil {
					t.Fatalf("%s legacy count env=%s: %v", name, row.Value, err)
				}
				winCount, err := countsWinners.CountSupplyChainImpactFindings(ctx, envFilter)
				if err != nil {
					t.Fatalf("%s winners count env=%s: %v", name, row.Value, err)
				}
				if row.Count != legCount.TotalFindings || row.Count != winCount.TotalFindings {
					t.Fatalf("%s env=%q grouped=%d legacy_count=%d winners_count=%d",
						name, row.Value, row.Count, legCount.TotalFindings, winCount.TotalFindings)
				}
				listFilter := FindingFilter{
					CVEID:            cve,
					Environment:      row.Value,
					DetectionProfile: filter.DetectionProfile,
					ImageRef:         filter.ImageRef,
					Limit:            50,
				}
				legRows, err := findingsLegacy.ListSupplyChainImpactFindings(ctx, listFilter)
				if err != nil {
					t.Fatalf("%s legacy list env=%s: %v", name, row.Value, err)
				}
				winRows, err := findingsWinners.ListSupplyChainImpactFindings(ctx, listFilter)
				if err != nil {
					t.Fatalf("%s winners list env=%s: %v", name, row.Value, err)
				}
				if len(legRows) != row.Count || len(winRows) != row.Count {
					t.Fatalf("%s env=%q grouped=%d legacy_list=%d winners_list=%d",
						name, row.Value, row.Count, len(legRows), len(winRows))
				}
			}
			// Negative: repo-coincident leakage check on ?environment=prod for k12160_noleak.
			noleakFilter := filter
			noleakFilter.RepositoryID = "repository:k12160_noleak"
			noleakFilter.Environment = "prod"
			noleakCount, err := countsWinners.CountSupplyChainImpactFindings(ctx, noleakFilter)
			if err != nil {
				t.Fatalf("%s noleak count: %v", name, err)
			}
			if noleakCount.TotalFindings != 1 {
				t.Fatalf("%s noleak repo ?environment=prod count = %d, want 1 (only running digest D1, zero leakage to D2 or empty digest)",
					name, noleakCount.TotalFindings)
			}
		})
	}
}

// runK8sNamespaceEnvCorpusScaleExplainLive seeds realistic corpus scope scale
// (8,000 active non-cluster repository scopes + 25 active cluster scopes with
// 2,500 active kubernetes_live.namespace facts + 1,000 exact digest-mode
// reducer_kubernetes_correlation facts + 10,000 unrelated fact_records rows)
// and proves under both force_custom_plan and force_generic_plan that:
//   - grouped_inventory and runtime_filter (?environment=prod) ACTUALLY EXECUTE
//     with bounded index-backed plans (the namespace leg on a
//     kubernetes_live_objects_current index with no fact_records namespace
//     scan, #12920 PR1; the correlation leg bounded to active cluster scopes
//     through the partitioned scope/generation index; no historical
//     generation scans, no quadratic Nested Loops);
//   - default unfiltered ListFindingsFromWinnersQuery ($11 = ”) and
//     AggregateWinnersCombinedCountQuery ($10 = ”) NEVER execute the k8s
//     namespace or correlation scans under force_generic_plan;
//   - SelectKubernetesNamespaceEnvironmentsByDigestQuery on a 2-digest page
//     bounds its namespace lookup to the page's matched (cluster_id, namespace)
//     pairs (at most the seeded generations per pair, never scanning/ranking
//     all 2,500+ fleet namespaces).
func runK8sNamespaceEnvCorpusScaleExplainLive(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	// 8,000 active repository scopes + active generations.
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, active_generation_id, payload
)
SELECT
  'git-repository-scope:repository:scale-' || g,
  'repository', 'git', 'repository:scale-' || g, 'git',
  'scale-' || g, NOW(), NOW(), 'active', 'gen:scale:repo:' || g, '{}'::jsonb
FROM generate_series(1, 8000) AS g`); err != nil {
		t.Fatalf("seed 8000 repository scopes: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload
)
SELECT
  'gen:scale:repo:' || g,
  'git-repository-scope:repository:scale-' || g,
  'snapshot', NOW(), NOW(), 'active', NOW(), '{}'::jsonb
FROM generate_series(1, 8000) AS g`); err != nil {
		t.Fatalf("seed 8000 repository generations: %v", err)
	}

	// 25 active cluster scopes + active generations.
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, active_generation_id, payload
)
SELECT
  'kubernetes_live:scale-c' || c,
  'cluster', 'kubernetes_live', 'scale-c' || c, 'kubernetes_live',
  'scale-c' || c, NOW(), NOW(), 'active', 'gen:scale:c' || c, '{}'::jsonb
FROM generate_series(1, 25) AS c`); err != nil {
		t.Fatalf("seed 25 cluster scopes: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload
)
SELECT
  'gen:scale:c' || c,
  'kubernetes_live:scale-c' || c,
  'snapshot', NOW(), NOW(), 'active', NOW(), '{}'::jsonb
FROM generate_series(1, 25) AS c`); err != nil {
		t.Fatalf("seed 25 cluster generations: %v", err)
	}

	// Seed 5 superseded generations per cluster (non-tombstoned historical facts)
	// so any historical full-outcome scan over fact_records_kubernetes_correlation_image_lookup_idx
	// would probe 5,000+ superseded correlation facts instead of anchoring on the
	// 25 active cluster generations.
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, superseded_at, payload
)
SELECT
  'gen:scale:c' || c || ':sup:' || s,
  'kubernetes_live:scale-c' || c,
  'snapshot', NOW() - (s || ' hours')::interval, NOW(), 'superseded', NOW(), '{}'::jsonb
FROM generate_series(1, 25) AS c, generate_series(1, 5) AS s`); err != nil {
		t.Fatalf("seed superseded cluster generations: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence, source_system,
  source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
)
SELECT
  'fact:scale:ns:sup:' || s || ':' || c || ':' || n,
  'kubernetes_live:scale-c' || c,
  'gen:scale:c' || c || ':sup:' || s,
  'kubernetes_live.namespace',
  'stable:scale:ns:sup:' || s || ':' || c || ':' || n,
  '1.0.0', 'kubernetes_live', 1, 'observed', 'kubernetes_live',
  'src:scale:ns:sup:' || s || ':' || c || ':' || n, NOW() - (s || ' hours')::interval, NOW(), FALSE,
  jsonb_build_object(
    'object_id', 'k8s:scale-c' || c || ':/v1/namespaces:ns-' || n,
    'cluster_id', 'scale-c' || c,
    'namespace', 'ns-' || n,
    'labels', jsonb_build_object('app.kubernetes.io/environment', CASE WHEN n % 2 = 0 THEN 'production' ELSE 'staging' END)
  ), fact_domain_family('kubernetes_live.namespace')
FROM generate_series(1, 5) AS s, generate_series(1, 25) AS c, generate_series(1, 20) AS n`); err != nil {
		t.Fatalf("seed superseded namespace facts: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence, source_system,
  source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
)
SELECT
  'fact:scale:corr:sup:' || s || ':' || i,
  'kubernetes_live:scale-c' || ((i % 25) + 1),
  'gen:scale:c' || ((i % 25) + 1) || ':sup:' || s,
  'reducer_kubernetes_correlation',
  'stable:scale:corr:sup:' || s || ':' || i,
  '1.0.0', 'kubernetes_live', 1, 'inferred', 'kubernetes_live',
  'src:scale:corr:sup:' || s || ':' || i, NOW() - (s || ' hours')::interval, NOW(), FALSE,
  jsonb_build_object(
    'cluster_id', 'scale-c' || ((i % 25) + 1),
    'namespace', 'ns-' || ((i % 100) + 1),
    'source_digest', 'sha256:scale-digest-' || i,
    'outcome', 'exact',
    'join_mode', 'digest',
    'identity_edge_key', '',
    'provenance_only', false
  ), fact_domain_family('reducer_kubernetes_correlation')
FROM generate_series(1, 5) AS s, generate_series(1, 1000) AS i`); err != nil {
		t.Fatalf("seed superseded correlation facts: %v", err)
	}

	// 2,500 active kubernetes_live.namespace rows (100 per cluster across 25 clusters)
	// + 1,000 exact digest correlations + 10,000 unrelated facts.
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence, source_system,
  source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
)
SELECT
  'fact:scale:ns:' || c || ':' || n,
  'kubernetes_live:scale-c' || c,
  'gen:scale:c' || c,
  'kubernetes_live.namespace',
  'stable:scale:ns:' || c || ':' || n,
  '1.0.0', 'kubernetes_live', 1, 'observed', 'kubernetes_live',
  'src:scale:ns:' || c || ':' || n, NOW(), NOW(), FALSE,
  jsonb_build_object(
    'object_id', 'k8s:scale-c' || c || ':/v1/namespaces:ns-' || n,
    'cluster_id', 'scale-c' || c,
    'namespace', 'ns-' || n,
    'labels', jsonb_build_object('app.kubernetes.io/environment', CASE WHEN n % 2 = 0 THEN 'production' ELSE 'staging' END)
  ), fact_domain_family('kubernetes_live.namespace')
FROM generate_series(1, 25) AS c, generate_series(1, 100) AS n`); err != nil {
		t.Fatalf("seed 2500 namespace facts: %v", err)
	}
	// Mirror the active namespace facts into kubernetes_live_objects_current
	// (#12920 PR1): the grouped and runtime-filter namespace legs read the
	// read model, while SelectKubernetesNamespaceEnvironmentsByDigestQuery
	// still reads the facts above.
	if _, err := database.ExecContext(ctx, `
INSERT INTO kubernetes_live_objects_current (
  cluster_id, object_id, scope_id, generation_id, namespace, kind, name, labels, observed_at
)
SELECT
  'scale-c' || c,
  'k8s:scale-c' || c || ':/v1/namespaces:ns-' || n,
  'kubernetes_live:scale-c' || c,
  'gen:scale:c' || c,
  '', 'Namespace', 'ns-' || n,
  jsonb_build_object('app.kubernetes.io/environment', CASE WHEN n % 2 = 0 THEN 'production' ELSE 'staging' END),
  NOW()
FROM generate_series(1, 25) AS c, generate_series(1, 100) AS n`); err != nil {
		t.Fatalf("seed 2500 namespace read-model rows: %v", err)
	}
	// Pad the read model with 25,000 Pod rows so Namespace rows are a
	// selective minority of the table, as in a real fleet: without the
	// padding the planner correctly sequence-scans a table that is almost
	// all Namespace rows, and the grouped/runtime index assertions below
	// could never distinguish the read-model index leg from a table scan.
	if _, err := database.ExecContext(ctx, `
INSERT INTO kubernetes_live_objects_current (
  cluster_id, object_id, scope_id, generation_id, namespace, kind, name, labels, observed_at
)
SELECT
  'scale-c' || c,
  'k8s:scale-c' || c || ':/v1/pods:ns-' || ((n % 100) + 1) || '/pod-' || n,
  'kubernetes_live:scale-c' || c,
  'gen:scale:c' || c,
  'ns-' || ((n % 100) + 1), 'Pod', 'pod-' || n,
  '{}'::jsonb,
  NOW()
FROM generate_series(1, 25) AS c, generate_series(1, 1000) AS n`); err != nil {
		t.Fatalf("seed 25000 pod read-model padding rows: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence, source_system,
  source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
)
SELECT
  'fact:scale:corr:' || i,
  'kubernetes_live:scale-c' || ((i % 25) + 1),
  'gen:scale:c' || ((i % 25) + 1),
  'reducer_kubernetes_correlation',
  'stable:scale:corr:' || i,
  '1.0.0', 'kubernetes_live', 1, 'inferred', 'kubernetes_live',
  'src:scale:corr:' || i, NOW(), NOW(), FALSE,
  jsonb_build_object(
    'cluster_id', 'scale-c' || ((i % 25) + 1),
    'namespace', 'ns-' || ((i % 100) + 1),
    'source_digest', 'sha256:scale-digest-' || i,
    'outcome', 'exact',
    'join_mode', 'digest',
    'identity_edge_key', '',
    'provenance_only', false
  ), fact_domain_family('reducer_kubernetes_correlation')
FROM generate_series(1, 1000) AS i`); err != nil {
		t.Fatalf("seed 1000 correlation facts: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence, source_system,
  source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
)
SELECT
  'fact:scale:noise:' || i,
  'git-repository-scope:repository:scale-' || ((i % 8000) + 1),
  'gen:scale:repo:' || ((i % 8000) + 1),
  'content_entity',
  'stable:scale:noise:' || i,
  '1.0.0', 'git', 1, 'observed', 'git',
  'src:scale:noise:' || i, NOW(), NOW(), FALSE,
  jsonb_build_object('repo_id', 'repository:scale-' || ((i % 8000) + 1)), fact_domain_family('content_entity')
FROM generate_series(1, 10000) AS i`); err != nil {
		t.Fatalf("seed 10000 noise facts: %v", err)
	}
	// Seed 200 winners rows for CVE-2026-12160-SCALE carrying sha256:scale-digest-1..200
	// so grouped_findings, runtime_filter_digests, and grouped_map_rows ALL ACTUALLY
	// EXECUTE (never short-circuited by an empty findings set).
	if _, err := database.ExecContext(ctx, `
INSERT INTO supply_chain_impact_canonical_winners (
  canonical_key, finding_id, winner_fact_id, winner_scope_id, owner_scope_id,
  cve_id, advisory_id, package_id, repository_id, subject_digest, image_ref,
  impact_status, ecosystem, detection_profile, observed_version, match_reason,
  severity_bucket, priority_bucket, priority_score, suppression_state,
  source_confidence, payload, materialized_at
)
SELECT
  'key:scale:12160:' || i,
  'finding:scale:12160:' || i,
  'fact:scale:finding:' || i,
  'git-repository-scope:repository:scale-' || i,
  'git-repository-scope:repository:scale-' || i,
  'CVE-2026-12160-SCALE',
  '',
  'pkg:npm/scale-' || i || '@1.0.0',
  'repository:scale-' || i,
  'sha256:scale-digest-' || i,
  'ghcr.io/example/scale:' || i,
  'affected_exact',
  'npm',
  'precise',
  '1.0.0',
  'npm_semver_affected_range',
  'high',
  'high',
  80,
  'active',
  'inferred',
  jsonb_build_object('finding_id', 'finding:scale:12160:' || i, 'cve_id', 'CVE-2026-12160-SCALE'),
  NOW()
FROM generate_series(1, 200) AS i`); err != nil {
		t.Fatalf("seed 200 scale winners: %v", err)
	}
	if _, err := database.ExecContext(ctx, `ANALYZE ingestion_scopes, scope_generations, fact_records, supply_chain_impact_canonical_winners, kubernetes_live_objects_current`); err != nil {
		t.Fatalf("ANALYZE: %v", err)
	}

	groupedSQL, err := groupedInventoryQuery(GroupedInventoryByEnvironment)
	if err != nil {
		t.Fatalf("groupedInventoryQuery: %v", err)
	}
	candidateDigests := make([]string, 0, 200)
	for i := 1; i <= 200; i++ {
		candidateDigests = append(candidateDigests, "sha256:scale-digest-"+strconv.Itoa(i))
	}

	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("database.Conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	explainPrepared := func(t *testing.T, planMode, label, stmt, execArgs string) string {
		t.Helper()
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer func() { _ = tx.Rollback() }()
		deallocatePresentPruneProbes(t, ctx, tx, label)
		if _, err := tx.ExecContext(ctx, `PREPARE `+label+` AS `+stmt); err != nil {
			t.Fatalf("PREPARE %s: %v", label, err)
		}
		if _, err := tx.ExecContext(ctx, `SET LOCAL plan_cache_mode = `+planMode); err != nil {
			t.Fatalf("set plan_cache_mode=%s: %v", planMode, err)
		}
		rows, err := tx.QueryContext(ctx, `EXPLAIN (ANALYZE, BUFFERS) EXECUTE `+label+`(`+execArgs+`)`)
		if err != nil {
			t.Fatalf("EXPLAIN %s (%s): %v", label, planMode, err)
		}
		defer func() { _ = rows.Close() }()
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("scan explain: %v", err)
			}
			lines = append(lines, line)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("rows err: %v", err)
		}
		plan := strings.Join(lines, "\n")
		t.Logf("=== EXPLAIN %s [%s] ===\n%s", label, planMode, plan)
		return plan
	}

	assertIndexExecuted := func(t *testing.T, label, planMode, plan, idx string) {
		t.Helper()
		found := false
		executed := false
		for _, line := range strings.Split(plan, "\n") {
			if strings.Contains(line, idx) {
				found = true
				if !strings.Contains(line, "(never executed)") {
					executed = true
				}
			}
		}
		if !found {
			t.Errorf("%s [%s]: plan did not use index %s", label, planMode, idx)
			return
		}
		if !executed {
			t.Errorf("%s [%s]: all occurrences of %s were (never executed)", label, planMode, idx)
		}
	}

	assertNoIndex := func(t *testing.T, label, planMode, plan, idx string) {
		t.Helper()
		if strings.Contains(plan, idx) {
			t.Errorf("%s [%s]: plan unexpectedly used %s (historical generation scan):\n%s", label, planMode, idx, plan)
		}
	}

	// assertAnyIndexExecuted passes when at least one of idxs was used by an
	// executed node. The read-model namespace leg may serve kind='Namespace'
	// from the kind/name index or the browse index depending on the window
	// sort; either proves the bounded read-model leg, so the proof names the
	// set instead of pinning one planner choice.
	assertAnyIndexExecuted := func(t *testing.T, label, planMode, plan string, idxs []string) {
		t.Helper()
		for _, idx := range idxs {
			for _, line := range strings.Split(plan, "\n") {
				if strings.Contains(line, idx) && !strings.Contains(line, "(never executed)") {
					return
				}
			}
		}
		t.Errorf("%s [%s]: plan used none of the read-model indexes %v:\n%s", label, planMode, idxs, plan)
	}

	// assertNoFactNamespaceScan proves the #12920 PR1 namespace leg left
	// fact_records: a legacy namespace probe always renders the
	// kubernetes_live.namespace fact-kind literal (index condition or
	// filter) and an ns_fact alias somewhere in its Append subtree.
	assertNoFactNamespaceScan := func(t *testing.T, label, planMode, plan string) {
		t.Helper()
		if strings.Contains(plan, "kubernetes_live.namespace") || strings.Contains(plan, "ns_fact") {
			t.Errorf("%s [%s]: plan still scans fact_records for kubernetes_live.namespace:\n%s", label, planMode, plan)
		}
		if !strings.Contains(plan, "kubernetes_live_objects_current ns_obj") {
			t.Errorf("%s [%s]: plan does not scan kubernetes_live_objects_current ns_obj:\n%s", label, planMode, plan)
		}
	}

	assertNoQuadraticNestedLoopImpl := func(t *testing.T, label, planMode, plan string, skipScopeJoins bool) {
		t.Helper()
		lines := strings.Split(plan, "\n")
		for i, line := range lines {
			if !strings.Contains(line, "Nested Loop") {
				continue
			}
			indent := len(line) - len(strings.TrimLeft(line, " "))
			scopeJoin := false
			for _, next := range lines[i+1:] {
				trimmed := strings.TrimLeft(next, " ")
				if trimmed == "" {
					continue
				}
				nextIndent := len(next) - len(trimmed)
				if nextIndent <= indent && strings.HasPrefix(trimmed, "->") {
					break
				}
				if strings.HasPrefix(trimmed, "Join Filter:") && strings.Contains(trimmed, "_scope.scope_id") {
					scopeJoin = true
				}
				if strings.HasPrefix(trimmed, "Rows Removed by Join Filter:") {
					if skipScopeJoins && scopeJoin {
						continue
					}
					rawCount := strings.TrimSpace(strings.TrimPrefix(trimmed, "Rows Removed by Join Filter:"))
					removed, convErr := strconv.Atoi(rawCount)
					if convErr == nil && removed > 0 {
						t.Errorf("%s [%s]: quadratic Nested Loop with %s at line %q:\n%s",
							label, planMode, trimmed, strings.TrimSpace(line), plan)
					}
				}
			}
		}
	}

	assertNoQuadraticNestedLoop := func(t *testing.T, label, planMode, plan string) {
		t.Helper()
		assertNoQuadraticNestedLoopImpl(t, label, planMode, plan, false)
	}

	// assertNoQuadraticNestedLoopExceptScopeJoins is the runtime-context
	// variant: it keeps the ns-by-correlation cross-product guard but skips
	// the corr_scope/ns_scope membership joins. Under the partitioned
	// fact_records Append the CTE row estimates stay at rows=1, and the
	// custom plan can flip that one membership join to a scope sequence
	// scan (the generic plan of the same statement uses the
	// ingestion_scopes_active_generation index); the scope-probe bound for
	// the migrated legs is proven by assertNoSupersededCorrelationProbes
	// plus those index executions, not by this helper.
	assertNoQuadraticNestedLoopExceptScopeJoins := func(t *testing.T, label, planMode, plan string) {
		t.Helper()
		assertNoQuadraticNestedLoopImpl(t, label, planMode, plan, true)
	}

	var activeClusterScopes, totalClusterGenerations int
	if err := database.QueryRowContext(ctx, `
		SELECT COUNT(*) FILTER (WHERE active_generation_id <> '' AND COALESCE(status, 'active') <> 'retired'),
		       (SELECT COUNT(*) FROM scope_generations sg JOIN ingestion_scopes s ON s.scope_id = sg.scope_id WHERE s.scope_kind = 'cluster')
		FROM ingestion_scopes
		WHERE scope_kind = 'cluster'`).Scan(&activeClusterScopes, &totalClusterGenerations); err != nil {
		t.Fatalf("count cluster scopes/generations: %v", err)
	}
	if activeClusterScopes < 20 || totalClusterGenerations < activeClusterScopes+100 {
		t.Fatalf("unexpected cluster counts: active=%d totalGenerations=%d", activeClusterScopes, totalClusterGenerations)
	}

	// fact_records is partitioned by domain_family, so the scope/generation
	// probe renders as an Append over partitions and the one partition that
	// holds reducer_kubernetes_correlation (reducer_derived) is probed via
	// its truncated per-partition descendant of
	// fact_records_scope_generation_idx. The bound this proof owns is
	// unchanged: that probe must execute exactly once per active cluster
	// scope, never once per historical generation.
	assertNoSupersededCorrelationProbes := func(t *testing.T, label, planMode, plan string) {
		t.Helper()
		wantLoops := "loops=" + strconv.Itoa(activeClusterScopes)
		lines := strings.Split(plan, "\n")
		for i, line := range lines {
			if !strings.Contains(line, "Index Scan using fact_records_reducer_derived_scope_id_generation_id") ||
				!strings.Contains(line, "on fact_records_reducer_derived corr_fact") {
				continue
			}
			if strings.Contains(line, "(never executed)") {
				continue
			}
			if strings.Contains(line, wantLoops) {
				return
			}
			t.Errorf("%s [%s]: corr_fact scan did not bound to %s active cluster scopes (totalClusterGenerations=%d, line %d: %q):\n%s",
				label, planMode, wantLoops, totalClusterGenerations, i+1, strings.TrimSpace(line), plan)
			return
		}
		t.Errorf("%s [%s]: plan missing executed partitioned scope/generation scan on corr_fact:\n%s", label, planMode, plan)
	}

	assertK8sFilterCTEsNeverExecuted := func(t *testing.T, label, planMode, plan, envParam string) {
		t.Helper()
		lines := strings.Split(plan, "\n")
		inK8sCTE := false
		k8sIndent := -1
		sawK8sCTE := false
		sawK8sOneTimeFilter := false
		inDigestCTE := false
		digestIndent := -1
		sawDigestCTE := false
		sawDigestOneTimeFilter := false
		for _, line := range lines {
			trimmed := strings.TrimLeft(line, " ")
			indent := len(line) - len(trimmed)
			if strings.HasPrefix(trimmed, "CTE runtime_kubernetes_environment_matches") {
				inK8sCTE = true
				k8sIndent = indent
				sawK8sCTE = true
				inDigestCTE = false
				continue
			}
			if strings.HasPrefix(trimmed, "CTE runtime_filter_digests") {
				inDigestCTE = true
				digestIndent = indent
				sawDigestCTE = true
				inK8sCTE = false
				continue
			}
			if inK8sCTE && (strings.HasPrefix(trimmed, "CTE ") || strings.HasPrefix(trimmed, "->")) && indent <= k8sIndent {
				inK8sCTE = false
			}
			if inDigestCTE && (strings.HasPrefix(trimmed, "CTE ") || strings.HasPrefix(trimmed, "->")) && indent <= digestIndent {
				inDigestCTE = false
			}
			if inK8sCTE {
				if strings.Contains(trimmed, "One-Time Filter:") && strings.Contains(trimmed, envParam+" <> ''::text") {
					sawK8sOneTimeFilter = true
				}
				if strings.Contains(trimmed, "fact_records") || strings.Contains(trimmed, "ingestion_scopes") || strings.Contains(trimmed, "kubernetes_live_objects_current") {
					if !strings.Contains(trimmed, "(never executed)") {
						t.Errorf("%s [%s]: k8s filter CTE executed scan on empty/non-canonical env: %q\n%s", label, planMode, trimmed, plan)
					}
				}
			}
			if inDigestCTE {
				if strings.Contains(trimmed, "One-Time Filter:") && strings.Contains(trimmed, envParam+" <> ''::text") {
					sawDigestOneTimeFilter = true
				}
			}
		}
		if !sawK8sCTE {
			t.Errorf("%s [%s]: plan missing CTE runtime_kubernetes_environment_matches:\n%s", label, planMode, plan)
		}
		if !sawDigestCTE {
			t.Errorf("%s [%s]: plan missing CTE runtime_filter_digests:\n%s", label, planMode, plan)
		}
		if planMode == "force_generic_plan" && !sawK8sOneTimeFilter {
			t.Errorf("%s [%s]: runtime_kubernetes_environment_matches missing Result One-Time Filter gating %s <> ''::text:\n%s", label, planMode, envParam, plan)
		}
		if planMode == "force_generic_plan" && !sawDigestOneTimeFilter {
			t.Errorf("%s [%s]: runtime_filter_digests missing Result One-Time Filter gating %s <> ''::text:\n%s", label, planMode, envParam, plan)
		}
	}

	// assertNoSeqScanOutsideFactPartitions is the runtime-context variant
	// for the partitioned fact_records Append: a probe without a
	// domain_family predicate visits every partition, and partitions with
	// no serving index (or no pages) render as Seq Scans, while the one
	// partition that holds the probed kind serves it from the lookup index
	// assertIndexExecuted pins. A Seq Scan on any other relation (scopes,
	// generations, winners, the read model) still fails, except the
	// corr_scope/ns_scope membership join discussed on
	// assertNoQuadraticNestedLoopExceptScopeJoins.
	assertNoSeqScanOutsideFactPartitions := func(t *testing.T, label, planMode, plan string) {
		t.Helper()
		for _, line := range strings.Split(plan, "\n") {
			if !strings.Contains(line, "Seq Scan on ") {
				continue
			}
			if strings.Contains(line, "Seq Scan on fact_records_") ||
				strings.Contains(line, "Seq Scan on ingestion_scopes corr_scope") ||
				strings.Contains(line, "Seq Scan on ingestion_scopes ns_scope") {
				continue
			}
			t.Errorf("%s [%s]: unexpected Seq Scan outside fact_records partitions at %q:\n%s", label, planMode, strings.TrimSpace(line), plan)
		}
	}

	assertLatestNamespaceBounded := func(t *testing.T, label, planMode, plan string, maxRows int) {
		t.Helper()
		lines := strings.Split(plan, "\n")
		inLatestNS := false
		latestIndent := -1
		sawLatestNS := false
		for _, line := range lines {
			trimmed := strings.TrimLeft(line, " ")
			indent := len(line) - len(trimmed)
			if strings.HasPrefix(trimmed, "CTE latest_namespace_envs") {
				inLatestNS = true
				latestIndent = indent
				sawLatestNS = true
				continue
			}
			if inLatestNS && (strings.HasPrefix(trimmed, "CTE ") || strings.HasPrefix(trimmed, "->")) && indent <= latestIndent {
				inLatestNS = false
			}
			if !inLatestNS {
				continue
			}
			if idx := strings.Index(trimmed, "actual time="); idx >= 0 {
				rest := trimmed[idx:]
				if rIdx := strings.Index(rest, "rows="); rIdx >= 0 {
					after := rest[rIdx+len("rows="):]
					end := strings.IndexAny(after, " )")
					if end > 0 {
						after = after[:end]
					}
					rowsFloat, err := strconv.ParseFloat(after, 64)
					if err == nil {
						loops := 1.0
						if lIdx := strings.Index(rest, "loops="); lIdx >= 0 {
							lAfter := rest[lIdx+len("loops="):]
							if lEnd := strings.IndexAny(lAfter, " )"); lEnd > 0 {
								lAfter = lAfter[:lEnd]
							}
							if lv, lErr := strconv.ParseFloat(lAfter, 64); lErr == nil {
								loops = lv
							}
						}
						totalRows := rowsFloat * loops
						if int(totalRows+0.5) > maxRows {
							t.Errorf("%s [%s]: latest_namespace_envs touched %.0f total rows (> %d page bound) at %q:\n%s",
								label, planMode, totalRows, maxRows, trimmed, plan)
						}
					}
				}
			}
		}
		if !sawLatestNS {
			t.Errorf("%s [%s]: plan missing CTE latest_namespace_envs:\n%s", label, planMode, plan)
		}
	}

	nowLit := `'` + time.Now().UTC().Format(time.RFC3339Nano) + `'::timestamptz`
	digestArrayLit := `ARRAY['` + strings.Join(candidateDigests, `','`) + `']::text[]`
	twoDigestArrayLit := `ARRAY['sha256:scale-digest-1','sha256:scale-digest-2']::text[]`
	groupedExecArgs := `'CVE-2026-12160-SCALE', '', '', '', '', '', '', '', '', '', '', '', '', 0, '', FALSE, '', ARRAY[]::text[], ARRAY[]::text[], ` + nowLit + `, 50, 0`
	rfExecArgs := `'` + FindingFactKind + `', 'CVE-2026-12160-SCALE', '', '', '', '', '', '', '', '', 'prod', '', '', '', 0, '', '', 'priority_score_desc', 50, '', FALSE, ARRAY[]::text[], ARRAY[]::text[], ` + nowLit + `, FALSE, '', '', '', '', ARRAY[]::text[], '', ''`
	rfEmptyEnvExecArgs := `'` + FindingFactKind + `', 'CVE-2026-12160-SCALE', '', '', '', '', '', '', '', '', '', '', '', '', 0, '', '', 'priority_score_desc', 50, '', FALSE, ARRAY[]::text[], ARRAY[]::text[], ` + nowLit + `, FALSE, '', '', '', '', ARRAY[]::text[], '', ''`
	rfNonCanonicalEnvExecArgs := `'` + FindingFactKind + `', 'CVE-2026-12160-SCALE', '', '', '', '', '', '', '', '', 'custom-cicd-env', '', '', '', 0, '', '', 'priority_score_desc', 50, '', FALSE, ARRAY[]::text[], ARRAY[]::text[], ` + nowLit + `, FALSE, '', '', '', '', ARRAY[]::text[], '', ''`
	aggEmptyEnvExecArgs := `'CVE-2026-12160-SCALE', '', '', '', '', '', '', '', '', '', '', '', '', 0, '', FALSE, '', ARRAY[]::text[], ARRAY[]::text[], ` + nowLit + `, FALSE, '', '', '', '', ARRAY[]::text[], '', ''`
	rcExecArgs := digestArrayLit + `, ARRAY[]::text[], ARRAY[]::text[]`
	rcTwoDigestExecArgs := twoDigestArrayLit + `, ARRAY[]::text[], ARRAY[]::text[]`

	for _, planMode := range []string{"force_custom_plan", "force_generic_plan"} {
		t.Run(planMode, func(t *testing.T) {
			readModelIdxs := []string{"kubernetes_live_objects_current_kind_name_idx", "kubernetes_live_objects_current_browse_idx"}

			// 1. grouped_inventory (GroupedInventoryByEnvironment): the
			//    namespace leg must run on the read model (#12920 PR1, no
			//    fact_records kubernetes_live.namespace scan anywhere), and
			//    the correlation leg must stay bounded to active scopes.
			gPlan := explainPrepared(t, planMode, "explain_grouped_env", groupedSQL, groupedExecArgs)
			assertNoIndex(t, "grouped_inventory_env", planMode, gPlan, "fact_records_kubernetes_correlation_image_lookup_idx")
			assertNoFactNamespaceScan(t, "grouped_inventory_env", planMode, gPlan)
			assertAnyIndexExecuted(t, "grouped_inventory_env", planMode, gPlan, readModelIdxs)
			assertNoSupersededCorrelationProbes(t, "grouped_inventory_env", planMode, gPlan)
			assertNoQuadraticNestedLoop(t, "grouped_inventory_env", planMode, gPlan)

			// 2. runtime_filter (ListFindingsFromWinnersQuery with ?environment=prod)
			rfPlan := explainPrepared(t, planMode, "explain_rf_env_prod", ListFindingsFromWinnersQuery, rfExecArgs)
			assertNoIndex(t, "runtime_filter_env_prod", planMode, rfPlan, "fact_records_kubernetes_correlation_image_lookup_idx")
			assertNoFactNamespaceScan(t, "runtime_filter_env_prod", planMode, rfPlan)
			assertAnyIndexExecuted(t, "runtime_filter_env_prod", planMode, rfPlan, readModelIdxs)
			assertNoSupersededCorrelationProbes(t, "runtime_filter_env_prod", planMode, rfPlan)
			assertNoQuadraticNestedLoop(t, "runtime_filter_env_prod", planMode, rfPlan)

			// 3. Default unfiltered ListFindingsFromWinnersQuery ($11 = ''),
			//    non-canonical env ($11 = 'custom-cicd-env'), and
			//    AggregateWinnersCombinedCountQuery ($10 = ''): k8s CTE scans must
			//    never execute under force_generic_plan or force_custom_plan.
			rfEmptyPlan := explainPrepared(t, planMode, "explain_rf_env_empty", ListFindingsFromWinnersQuery, rfEmptyEnvExecArgs)
			assertK8sFilterCTEsNeverExecuted(t, "runtime_filter_env_empty", planMode, rfEmptyPlan, "$11")
			assertNoQuadraticNestedLoop(t, "runtime_filter_env_empty", planMode, rfEmptyPlan)

			rfNonCanPlan := explainPrepared(t, planMode, "explain_rf_env_noncanonical", ListFindingsFromWinnersQuery, rfNonCanonicalEnvExecArgs)
			assertK8sFilterCTEsNeverExecuted(t, "runtime_filter_env_noncanonical", planMode, rfNonCanPlan, "$11")
			assertNoQuadraticNestedLoop(t, "runtime_filter_env_noncanonical", planMode, rfNonCanPlan)

			aggEmptyPlan := explainPrepared(t, planMode, "explain_agg_env_empty", AggregateWinnersCombinedCountQuery, aggEmptyEnvExecArgs)
			assertK8sFilterCTEsNeverExecuted(t, "aggregate_winners_env_empty", planMode, aggEmptyPlan, "$10")
			assertNoQuadraticNestedLoop(t, "aggregate_winners_env_empty", planMode, aggEmptyPlan)

			// 4. runtime_context digest lookup (2-digest page over 2,500+ fleet namespaces across 25 clusters):
			//    must probe fact_records_kubernetes_live_namespace_lookup_idx and bound
			//    latest_namespace_envs to the page's matched namespaces. Under the
			//    partitioned fact_records Append the probe gathers every generation's
			//    fact for a matched pair from the kubernetes_runtime partition before
			//    the Limit, so the bound is pairs x (1 active + 5 superseded seeded
			//    generations) = 12 rows, never the 2,500-row fleet. The exact
			//    pre-partition parent index name never renders in a partitioned
			//    plan, so scope-first probing is bounded by the two lookup-index
			//    executions plus this row bound instead of an index-name absence.
			rc2Plan := explainPrepared(t, planMode, "explain_rc_k8s_ns_env_2digest", SelectKubernetesNamespaceEnvironmentsByDigestQuery, rcTwoDigestExecArgs)
			assertIndexExecuted(t, "runtime_context_k8s_ns_env_2digest", planMode, rc2Plan, "fact_records_kubernetes_correlation_image_lookup_idx")
			assertIndexExecuted(t, "runtime_context_k8s_ns_env_2digest", planMode, rc2Plan, "fact_records_kubernetes_live_namespace_lookup_idx")
			assertNoSeqScanOutsideFactPartitions(t, "runtime_context_k8s_ns_env_2digest", planMode, rc2Plan)
			assertNoQuadraticNestedLoopExceptScopeJoins(t, "runtime_context_k8s_ns_env_2digest", planMode, rc2Plan)
			assertLatestNamespaceBounded(t, "runtime_context_k8s_ns_env_2digest", planMode, rc2Plan, 12)
			if strings.Contains(rc2Plan, "(never executed)") {
				t.Errorf("runtime_context_k8s_ns_env_2digest [%s] had (never executed) node — non-empty proof failed:\n%s", planMode, rc2Plan)
			}

			// 5. runtime_context digest lookup (200 matching digests)
			rcPlan := explainPrepared(t, planMode, "explain_rc_k8s_ns_env", SelectKubernetesNamespaceEnvironmentsByDigestQuery, rcExecArgs)
			assertIndexExecuted(t, "runtime_context_k8s_ns_env", planMode, rcPlan, "fact_records_kubernetes_correlation_image_lookup_idx")
			assertIndexExecuted(t, "runtime_context_k8s_ns_env", planMode, rcPlan, "fact_records_kubernetes_live_namespace_lookup_idx")
			assertNoSeqScanOutsideFactPartitions(t, "runtime_context_k8s_ns_env", planMode, rcPlan)
			assertNoQuadraticNestedLoopExceptScopeJoins(t, "runtime_context_k8s_ns_env", planMode, rcPlan)
			if strings.Contains(rcPlan, "(never executed)") {
				t.Errorf("runtime_context_k8s_ns_env [%s] had (never executed) node — non-empty proof failed:\n%s", planMode, rcPlan)
			}
		})
	}
}

// groupedLiveAWSFindingPayload mirrors groupedLiveK8sFindingPayload for the
// #12341 corpus: digest-anchored findings carrying the AWS ECR image ref so
// the winners, supplement, and image_ref routes cover the same corpus.
func groupedLiveAWSFindingPayload(id, repo, digest string, score int) map[string]any {
	payload := groupedLiveFindingPayload(id, repo, score, 8.0)
	payload["cve_id"] = "CVE-2026-12341"
	if repo == "" {
		payload["repository_id"] = ""
	} else {
		payload["repository_id"] = "repository:" + repo
	}
	payload["subject_digest"] = digest
	payload["image_ref"] = "111122223333.dkr.ecr.us-east-1.amazonaws.com/app:v1"
	return payload
}

// groupedLiveAWSImageReferenceFact inserts one aws_image_reference fact with an
// explicit tombstone flag, mirroring groupedLiveFactAt for the synthetic
// collector kind the AWS fixtures use.
func groupedLiveAWSImageReferenceFact(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	factID, scopeID, generationID string,
	tombstone bool,
	payload map[string]any,
) {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal %s: %v", factID, err)
	}
	postgresproof.SeedFindingFacts(t, database, func() {
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence, source_system,
  source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES ($1, $2, $3, 'aws_image_reference', $1, '1.0.0', 'synthetic', 1, 'observed', 'synthetic', $1, NOW(), NOW(), $4, $5::jsonb, fact_domain_family('aws_image_reference'))`,
			factID, scopeID, generationID, tombstone, string(body)); err != nil {
			t.Fatalf("insert fact %s: %v", factID, err)
		}
	})
}

// runGroupedInventoryAWSImageReferenceEnvLive proves #12341 positive,
// negative, and unattributed-exact cases for the digest-anchored AWS leg:
// active ECS aws_image_reference facts bucket findings by deployment account
// id (multi-region facts for one digest stay one bucket; a cross-account pull
// still attributes to the deploying boundary account), while tombstoned,
// superseded-generation, blank-account, blank-digest, and ECR
// registry-inventory facts attribute nothing. A finding carrying both a CI/CD
// environment and an AWS digest fans out to both buckets without
// double-counting, and findings with no AWS evidence stay exactly
// unattributed. The account bucket equals the count route for
// environment=<account> on all three routes (bucket==filter parity).
func runGroupedInventoryAWSImageReferenceEnvLive(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	const cve = "CVE-2026-12341"
	const account = "111122223333"
	const sharedImage = "111122223333.dkr.ecr.us-east-1.amazonaws.com/app:v1"
	const awsScope = "aws:111122223333:us-east-1:ecr"

	groupedLiveScope(t, ctx, database, awsScope, "gen:aws:111122223333")
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, superseded_at, payload)
VALUES ('gen:aws:111122223333:old', $1, 'snapshot', NOW(), NOW(), 'superseded', NOW(), '{}'::jsonb)`, awsScope); err != nil {
		t.Fatalf("insert superseded aws gen: %v", err)
	}
	for _, repo := range []string{"aws12341pos", "aws12341pos2", "aws12341xacct", "aws12341neg", "aws12341dual"} {
		groupedLiveScope(t, ctx, database, "git-repository-scope:repository:"+repo, "gen:"+repo)
	}

	ref := func(id, genID string, tombstone bool, payload map[string]any) {
		groupedLiveAWSImageReferenceFact(t, ctx, database, id, awsScope, genID, tombstone, payload)
	}
	baseRef := func(digest string) map[string]any {
		return map[string]any{
			"account_id":      account,
			"region":          "us-east-1",
			"repository_name": "app",
			"registry_id":     account,
			"service_kind":    "ecs",
			"image_digest":    digest,
			"manifest_digest": digest,
			"tag":             "v1",
		}
	}
	// Positive: two regions, one account, one digest stay one bucket.
	ref("awsref:12341:pos-a", "gen:aws:111122223333", false, baseRef("sha256:12341-pos"))
	posB := baseRef("sha256:12341-pos")
	posB["region"] = "eu-west-1"
	ref("awsref:12341:pos-b", "gen:aws:111122223333", false, posB)
	// Positive: cross-account pull still attributes to the deploying account.
	xacct := baseRef("sha256:12341-xacct")
	xacct["registry_id"] = "999988887777"
	ref("awsref:12341:xacct", "gen:aws:111122223333", false, xacct)
	// Negative: blank account, blank digests, tombstone, superseded gen.
	noacct := baseRef("sha256:12341-noacct")
	noacct["account_id"] = ""
	ref("awsref:12341:noacct", "gen:aws:111122223333", false, noacct)
	blankDigest := baseRef("")
	blankDigest["image_digest"] = ""
	blankDigest["manifest_digest"] = "   "
	ref("awsref:12341:blankdigest", "gen:aws:111122223333", false, blankDigest)
	ref("awsref:12341:tomb", "gen:aws:111122223333", true, baseRef("sha256:12341-tomb"))
	ref("awsref:12341:sup", "gen:aws:111122223333:old", false, baseRef("sha256:12341-sup"))
	// Negative: ECR registry inventory is not deployment evidence — the
	// idle finding shares this digest but must stay unattributed.
	ecrInventory := baseRef("sha256:12341-idle")
	ecrInventory["service_kind"] = "ecr"
	ref("awsref:12341:ecr-inventory", "gen:aws:111122223333", false, ecrInventory)

	// CI/CD environment fact on the dual repo: the dual finding must fan out
	// to both the CI/CD bucket and the AWS account bucket.
	groupedLiveFact(t, ctx, database, "cicd:12341:dual", "git-repository-scope:repository:aws12341dual", "gen:aws12341dual",
		cicdRunCorrelationFactKind, map[string]any{"repository_id": "repository:aws12341dual", "environment": "prod", "outcome": "exact"})

	addFinding := func(id, repo, digest string, score int) {
		groupedLiveFact(t, ctx, database, "finding:12341:"+id, "git-repository-scope:repository:"+repo, "gen:"+repo,
			FindingFactKind, groupedLiveAWSFindingPayload("12341-"+id, repo, digest, score))
	}
	addFinding("pos", "aws12341pos", "sha256:12341-pos", 95)
	addFinding("pos2", "aws12341pos2", "sha256:12341-pos", 90)
	addFinding("xacct", "aws12341xacct", "sha256:12341-xacct", 85)
	addFinding("dual", "aws12341dual", "sha256:12341-pos", 88)
	addFinding("tomb", "aws12341neg", "sha256:12341-tomb", 60)
	addFinding("sup", "aws12341neg", "sha256:12341-sup", 59)
	addFinding("noacct", "aws12341neg", "sha256:12341-noacct", 58)
	addFinding("idle", "aws12341neg", "sha256:12341-idle", 57)
	addFinding("empty", "aws12341neg", "", 56)

	// Re-run supports backfill & winners rebuild so all read models contain the new findings.
	if _, err := database.ExecContext(ctx, `
UPDATE supply_chain_impact_finding_supports_backfill
SET completed_at = NULL, cursor_scope_id = '', cursor_generation_id = '', cursor_fact_id = ''`); err != nil {
		t.Fatalf("reset supports backfill marker: %v", err)
	}
	runSupportsBackfillToCompletion(t, ctx, database)
	if err := storagepostgres.NewSupplyChainImpactWinnersStore(storagepostgres.SQLDB{DB: database}).
		RebuildAllWinners(ctx); err != nil {
		t.Fatalf("RebuildAllWinners: %v", err)
	}

	grouped := PostgresGroupedInventoryStore{DB: database, ReadFromWinners: true}
	counts := PostgresAggregateStore{DB: database}
	wantBuckets := map[string]int{account: 4, "prod": 1, "": 5}

	// All three unscoped grouped routes see the same corpus: the dual finding
	// fans out to both buckets without double-counting the whole-set total.
	for name, filter := range map[string]AggregateFilter{
		"winners":    {CVEID: cve},
		"supplement": {CVEID: cve, DetectionProfile: ProfilePrecise},
		"image_ref":  {CVEID: cve, ImageRef: sharedImage},
	} {
		t.Run(name, func(t *testing.T) {
			page, err := grouped.SupplyChainImpactGroupedInventory(ctx, filter, GroupedInventoryByEnvironment, 50, 0)
			if err != nil {
				t.Fatalf("grouped(%s): %v", name, err)
			}
			assertGroupedLiveCounts(t, groupedLiveCounts(page), wantBuckets)
			if page.DistinctFindings != 9 {
				t.Fatalf("%s DistinctFindings = %d, want 9", name, page.DistinctFindings)
			}
			awsRow := groupedLiveRow(t, page, account)
			if awsRow.ByImpactStatus["affected_exact"] != 4 || awsRow.BySeverity["high"] != 4 {
				t.Fatalf("%s account breakdown = status:%v sev:%v, want 4/4 (no double-count across the two regional facts)",
					name, awsRow.ByImpactStatus, awsRow.BySeverity)
			}
			if awsRow.Unattributed || awsRow.Completeness != GroupCompletenessComplete {
				t.Fatalf("%s account row = %#v, want a named complete bucket unscoped", name, awsRow)
			}
			// The shared CI/CD leg is undisturbed: its bucket still equals
			// the count route for the same filter.
			prodFilter := filter
			prodFilter.Environment = "prod"
			prodCount, err := counts.CountSupplyChainImpactFindings(ctx, prodFilter)
			if err != nil {
				t.Fatalf("%s count env=prod: %v", name, err)
			}
			if prodCount.TotalFindings != 1 {
				t.Fatalf("%s env=prod count = %d, want 1 (the dual finding only)", name, prodCount.TotalFindings)
			}
			// Unattributed stays exact: five findings with no AWS evidence,
			// and the bucket is never complete.
			unattributed := groupedLiveRow(t, page, "")
			if !unattributed.Unattributed || unattributed.Count != 5 {
				t.Fatalf("%s unattributed row = %#v, want 5 unattributed findings", name, unattributed)
			}
			if unattributed.Completeness != GroupCompletenessUnattributed {
				t.Fatalf("%s unattributed completeness = %q, want unattributed (never complete)", name, unattributed.Completeness)
			}
			// Filter parity: the environment filter surface carries the
			// matching AWS account arm, so the account bucket equals the
			// count route for the same environment filter.
			awsFilter := filter
			awsFilter.Environment = account
			awsCount, err := counts.CountSupplyChainImpactFindings(ctx, awsFilter)
			if err != nil {
				t.Fatalf("%s count env=account: %v", name, err)
			}
			if awsCount.TotalFindings != 4 {
				t.Fatalf("%s env=account count = %d, want 4 (the account bucket)", name, awsCount.TotalFindings)
			}
		})
	}
}
