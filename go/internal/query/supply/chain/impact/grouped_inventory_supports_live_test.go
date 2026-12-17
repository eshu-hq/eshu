// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #10880 PR-B2a disposable PostgreSQL 18 proof of the supports-sourced grouped inventory (service_id, workload_id, environment) for granted calls: repository and scope grants, a central-catalog scope grant with a finding-level hide, filter-independent partial completeness, image_ref and the precise profile served from every copy, bucket counts and distinct findings equal to the legacy count route for each grant shape on the multi-support corpus, and a not-ready supports table refused; reads ESHU_GROUPED_INVENTORY_PROOF_DSN with its disposable opt-in
//eshu:readiness:env ESHU_GROUPED_INVENTORY_PROOF_DISPOSABLE ESHU_GROUPED_INVENTORY_PROOF_DSN

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// runSupportsBackfillToCompletion fills the supports table with the real
// marker-gated backfill, so the readiness predicate the store probes is true.
func runSupportsBackfillToCompletion(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	runSupportsBackfillWithChunk(t, ctx, database, 3)
}

// runSupportsBackfillWithChunk is runSupportsBackfillToCompletion with a chunk
// size, so a corpus of tens of thousands of facts fills in a few steps.
func runSupportsBackfillWithChunk(t *testing.T, ctx context.Context, database *sql.DB, chunk int) {
	t.Helper()
	backfill := storagepostgres.SupplyChainImpactSupportsBackfill{DB: storagepostgres.SQLDB{DB: database}, ChunkSize: chunk}
	for step := 0; ; step++ {
		report, err := backfill.RunStep(ctx)
		if err != nil {
			t.Fatalf("backfill step %d: %v", step, err)
		}
		if report.Complete {
			return
		}
		if step > 200 {
			t.Fatal("backfill did not complete")
		}
	}
}

// TestGroupedInventorySupportsServesGrantsLive drives the gate-on grouped store
// on the committed grouped seed with the supports table filled. Every granted
// call reads the supports table; the legacy count route (gate off) is the
// independent oracle for the totals and the buckets.
func TestGroupedInventorySupportsServesGrantsLive(t *testing.T) {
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
	seedGroupedInventoryCentralCatalogLive(t, ctx, database)
	runSupportsBackfillToCompletion(t, ctx, database)

	store := PostgresGroupedInventoryStore{DB: database, ReadFromWinners: true}
	legacy := PostgresAggregateStore{DB: database}
	read := func(t *testing.T, filter AggregateFilter, dimension GroupedInventoryDimension) GroupedInventoryPage {
		t.Helper()
		page, err := store.SupplyChainImpactGroupedInventory(ctx, filter, dimension, 50, 0)
		if err != nil {
			t.Fatalf("SupplyChainImpactGroupedInventory(%s): %v", dimension, err)
		}
		return page
	}
	total := func(t *testing.T, filter AggregateFilter) int {
		t.Helper()
		count, err := legacy.CountSupplyChainImpactFindings(ctx, filter)
		if err != nil {
			t.Fatalf("legacy count: %v", err)
		}
		return count.TotalFindings
	}
	bucketFilter := func(filter AggregateFilter, dimension GroupedInventoryDimension, value string) AggregateFilter {
		switch dimension {
		case GroupedInventoryByService:
			filter.ServiceID = value
		case GroupedInventoryByWorkload:
			filter.WorkloadID = value
		default:
			filter.Environment = value
		}
		return filter
	}

	t.Run("scope grant hides ungranted services and marks spanning buckets partial", func(t *testing.T) {
		scoped := AggregateFilter{AllowedScopeIDs: []string{"git-repository-scope:repository:r1", "git-repository-scope:repository:r2"}}
		page := read(t, scoped, GroupedInventoryByService)
		assertGroupedLiveCounts(t, groupedLiveCounts(page), map[string]int{"service:a": 3, "service:b": 2})
		if got := groupedLiveRow(t, page, "service:a").Completeness; got != GroupCompletenessPartial {
			t.Fatalf("service:a completeness = %q, want partial (repository:r6's scope is outside the grant)", got)
		}
		if got := groupedLiveRow(t, page, "service:b").Completeness; got != GroupCompletenessComplete {
			t.Fatalf("service:b completeness = %q, want complete", got)
		}
		if page.Freshness.State != packet.FreshnessLabelFresh || page.Freshness.LatestObservedAt != "" {
			t.Fatalf("freshness = %+v, want fresh with no winners watermark", page.Freshness)
		}
		if page.DistinctFindings != total(t, scoped) {
			t.Fatalf("DistinctFindings = %d, count route = %d", page.DistinctFindings, total(t, scoped))
		}
		for _, row := range page.Rows {
			if want := total(t, bucketFilter(scoped, GroupedInventoryByService, row.Value)); row.Count != want {
				t.Fatalf("bucket %s = %d, count route = %d", row.Value, row.Count, want)
			}
		}
	})

	t.Run("repository grant marks the same buckets partial", func(t *testing.T) {
		scoped := AggregateFilter{AllowedRepositoryIDs: []string{"repository:r1", "repository:r2"}}
		page := read(t, scoped, GroupedInventoryByService)
		assertGroupedLiveCounts(t, groupedLiveCounts(page), map[string]int{"service:a": 3, "service:b": 2})
		if got := groupedLiveRow(t, page, "service:a").Completeness; got != GroupCompletenessPartial {
			t.Fatalf("service:a completeness = %q, want partial", got)
		}
		if got := groupedLiveRow(t, page, "service:b").Completeness; got != GroupCompletenessComplete {
			t.Fatalf("service:b completeness = %q, want complete", got)
		}
	})

	t.Run("central catalog scope grant marks finding-level hides partial", func(t *testing.T) {
		scoped := AggregateFilter{AllowedScopeIDs: []string{"catalog:central", "git-repository-scope:repository:r7"}}
		page := read(t, scoped, GroupedInventoryByService)
		e := groupedLiveRow(t, page, "service:e")
		if e.Count != 1 || e.Count != total(t, bucketFilter(scoped, GroupedInventoryByService, "service:e")) {
			t.Fatalf("service:e = %d, want 1 (repository:r8's finding scope is not granted)", e.Count)
		}
		if e.Completeness != GroupCompletenessPartial {
			t.Fatalf("service:e completeness = %q, want partial: the grant hides repository:r8's finding", e.Completeness)
		}
		if e.MaxPriorityScore != 65 || e.ByImpactStatus["affected_exact"] != 1 {
			t.Fatalf("service:e = %#v, want only the granted finding f8 in its breakdowns", e)
		}
		// Completeness must not depend on the request filters (a filter-dependent
		// oracle on the hidden finding f9).
		for name, vary := range map[string]func(*AggregateFilter){
			"cve_id of the granted finding":               func(f *AggregateFilter) { f.CVEID = "CVE-2026-f8" },
			"min_priority_score above the hidden finding": func(f *AggregateFilter) { f.MinPriorityScore = 65 },
			"severity of the granted finding":             func(f *AggregateFilter) { f.Severity = "medium" },
		} {
			variant := scoped
			vary(&variant)
			row := groupedLiveRow(t, read(t, variant, GroupedInventoryByService), "service:e")
			if row.Completeness != GroupCompletenessPartial || row.Count != 1 {
				t.Fatalf("%s: service:e = %q count %d, want partial count 1 regardless of the filter", name, row.Completeness, row.Count)
			}
		}
		hidden := read(t, AggregateFilter{AllowedScopeIDs: []string{"catalog:central"}}, GroupedInventoryByService)
		if len(hidden.Rows) != 0 || hidden.DistinctFindings != 0 {
			t.Fatalf("catalog-only grant page = %v (distinct %d), want no bucket", groupedLiveCounts(hidden), hidden.DistinctFindings)
		}
	})

	t.Run("image_ref and the precise profile are served to a granted call", func(t *testing.T) {
		scoped := AggregateFilter{AllowedScopeIDs: []string{"git-repository-scope:repository:r1", "git-repository-scope:repository:r2"}}
		for name, filter := range map[string]AggregateFilter{
			"precise profile":       {DetectionProfile: ProfilePrecise},
			"comprehensive profile": {DetectionProfile: ProfileComprehensive},
			"image_ref":             {ImageRef: "registry.example/none:0"},
		} {
			filter.AllowedScopeIDs = scoped.AllowedScopeIDs
			page := read(t, filter, GroupedInventoryByService)
			if page.DistinctFindings != total(t, filter) {
				t.Fatalf("%s: DistinctFindings = %d, count route = %d", name, page.DistinctFindings, total(t, filter))
			}
		}
	})

	t.Run("unscoped image_ref and precise are served and agree with the count route", func(t *testing.T) {
		// Route V (winners plus the supplement) and the image read replace the typed
		// refusal an unscoped call with these filters used to get. The grouped seed
		// has one support per key, so the legacy count is the exact oracle. The
		// precise route reads the winners table, so the table is rebuilt first.
		if err := storagepostgres.NewSupplyChainImpactWinnersStore(storagepostgres.SQLDB{DB: database}).RebuildAllWinners(ctx); err != nil {
			t.Fatalf("RebuildAllWinners: %v", err)
		}
		for name, filter := range map[string]AggregateFilter{
			"precise profile":   {DetectionProfile: ProfilePrecise},
			"image_ref (none)":  {ImageRef: "registry.example/none:0"},
			"precise and image": {DetectionProfile: ProfilePrecise, ImageRef: "registry.example/none:0"},
		} {
			page := read(t, filter, GroupedInventoryByService)
			if want := total(t, filter); page.DistinctFindings != want {
				t.Fatalf("%s: DistinctFindings = %d, legacy count route = %d", name, page.DistinctFindings, want)
			}
		}
	})

	t.Run("a supports table that is not ready refuses a granted call", func(t *testing.T) {
		if _, err := database.ExecContext(ctx, `INSERT INTO supply_chain_impact_finding_supports_dirty (scope_id) VALUES ('scope:dirty')`); err != nil {
			t.Fatalf("fence: %v", err)
		}
		_, err := store.SupplyChainImpactGroupedInventory(ctx,
			AggregateFilter{AllowedScopeIDs: []string{"git-repository-scope:repository:r1"}}, GroupedInventoryByService, 10, 0)
		if _, restoreErr := database.ExecContext(ctx, `DELETE FROM supply_chain_impact_finding_supports_dirty`); restoreErr != nil {
			t.Fatalf("restore: %v", restoreErr)
		}
		if !errors.Is(err, ErrGroupedInventoryReadModelUnavailable) || !errors.Is(err, ErrFindingSupportsUnavailable) {
			t.Fatalf("not-ready grouped call = %v, want the typed unavailable error naming the supports model", err)
		}
	})

	t.Run("kubernetes namespace environment grants fail closed and mark hidden buckets partial", func(t *testing.T) {
		const cve = "CVE-2026-12160-GRANT"
		now := time.Now().UTC()
		groupedLiveScope(t, ctx, database, "git-repository-scope:repository:r_k8s_g1", "gen:r_k8s_g1")
		groupedLiveScope(t, ctx, database, "git-repository-scope:repository:r_k8s_g2", "gen:r_k8s_g2")
		groupedLiveScope(t, ctx, database, "git-repository-scope:repository:r_k8s_secret", "gen:r_k8s_secret")
		groupedLiveScope(t, ctx, database, "image://ungranted/secret:1", "gen:image:secret")
		groupedLiveClusterScope(t, ctx, database, "kubernetes_live:grant-corr", "gen:grant-corr")
		groupedLiveClusterScope(t, ctx, database, "kubernetes_live:grant-ns", "gen:grant-ns")
		groupedLiveClusterScope(t, ctx, database, "kubernetes_live:grant-hidden", "gen:grant-hidden")

		// Cluster A splits corr and ns across two cluster scopes so we can test both partial grants.
		// Use "preprod" (not seeded by seedGroupedInventoryLive) so partial vs complete
		// reflects ONLY the K8s cluster grants below, never r1's CI/CD "prod" row.
		groupedLiveFactAt(t, ctx, database, "ns:grant:a", "kubernetes_live:grant-ns", "gen:grant-ns", "kubernetes_live.namespace", now, false,
			map[string]any{"object_id": "k8s:grant-a:ns:app", "cluster_id": "grant-a", "namespace": "app", "labels": map[string]any{"app.kubernetes.io/environment": "preprod"}})
		groupedLiveNamespaceReadModel(t, ctx, database, "kubernetes_live:grant-ns", "gen:grant-ns", "k8s:grant-a:ns:app", "grant-a", "app", now, false,
			map[string]any{"app.kubernetes.io/environment": "preprod"})
		groupedLiveFactAt(t, ctx, database, "corr:grant:a", "kubernetes_live:grant-corr", "gen:grant-corr", "reducer_kubernetes_correlation", now, false,
			map[string]any{"cluster_id": "grant-a", "namespace": "app", "source_digest": "sha256:grant-d1", "outcome": "exact", "join_mode": "digest", "identity_edge_key": "", "provenance_only": false})

		// Cluster B is hidden when caller only holds Cluster A grants, producing hidden_by_grant on "preprod".
		groupedLiveFactAt(t, ctx, database, "ns:grant:b", "kubernetes_live:grant-hidden", "gen:grant-hidden", "kubernetes_live.namespace", now, false,
			map[string]any{"object_id": "k8s:grant-b:ns:app", "cluster_id": "grant-b", "namespace": "app", "labels": map[string]any{"environment": "preprod"}})
		groupedLiveNamespaceReadModel(t, ctx, database, "kubernetes_live:grant-hidden", "gen:grant-hidden", "k8s:grant-b:ns:app", "grant-b", "app", now, false,
			map[string]any{"environment": "preprod"})
		groupedLiveFactAt(t, ctx, database, "corr:grant:b", "kubernetes_live:grant-hidden", "gen:grant-hidden", "reducer_kubernetes_correlation", now, false,
			map[string]any{"cluster_id": "grant-b", "namespace": "app", "source_digest": "sha256:grant-d2", "outcome": "exact", "join_mode": "digest", "identity_edge_key": "", "provenance_only": false})

		groupedLiveFact(t, ctx, database, "finding:grant:g1", "git-repository-scope:repository:r_k8s_g1", "gen:r_k8s_g1", FindingFactKind,
			groupedLiveK8sFindingPayload("grant-g1", cve, "r_k8s_g1", "sha256:grant-d1", "ghcr.io/example/g1:1", 80))
		groupedLiveFact(t, ctx, database, "finding:grant:g2", "git-repository-scope:repository:r_k8s_g2", "gen:r_k8s_g2", FindingFactKind,
			groupedLiveK8sFindingPayload("grant-g2", cve, "r_k8s_g2", "sha256:grant-d2", "ghcr.io/example/g2:1", 70))
		// Ungranted repo + ungranted standalone image:// scope sharing sha256:grant-d1.
		// Even when ALL cluster scopes are granted (hidden_map.granted = TRUE), preprod
		// MUST mark partial because these active static supports on sha256:grant-d1 are ungranted.
		groupedLiveFact(t, ctx, database, "finding:grant:secret-repo", "git-repository-scope:repository:r_k8s_secret", "gen:r_k8s_secret", FindingFactKind,
			groupedLiveK8sFindingPayload("grant-secret-repo", cve, "r_k8s_secret", "sha256:grant-d1", "ghcr.io/example/g1:1", 75))
		groupedLiveFact(t, ctx, database, "finding:grant:secret-image", "image://ungranted/secret:1", "gen:image:secret", FindingFactKind,
			groupedLiveK8sFindingPayload("grant-secret-image", cve, "", "sha256:grant-d1", "ghcr.io/example/g1:1", 74))

		if _, err := database.ExecContext(ctx, `
UPDATE supply_chain_impact_finding_supports_backfill
SET completed_at = NULL, cursor_scope_id = '', cursor_generation_id = '', cursor_fact_id = ''`); err != nil {
			t.Fatalf("reset supports backfill marker: %v", err)
		}
		runSupportsBackfillToCompletion(t, ctx, database)

		// 1. Repo-only grant: fails closed on K8s cluster facts -> unattributed, ?environment=preprod = 0.
		repoOnly := AggregateFilter{CVEID: cve, AllowedRepositoryIDs: []string{"repository:r_k8s_g1"}}
		assertGroupedLiveCounts(t, groupedLiveCounts(read(t, repoOnly, GroupedInventoryByEnvironment)), map[string]int{"": 1})
		repoOnlyPreprod := repoOnly
		repoOnlyPreprod.Environment = "preprod"
		if got := total(t, repoOnlyPreprod); got != 0 {
			t.Fatalf("repo-only grant ?environment=preprod count = %d, want 0 (fail closed)", got)
		}

		// 2. Partial cluster scope grant (only corr scope, missing ns scope): fails closed!
		corrOnly := AggregateFilter{CVEID: cve, AllowedScopeIDs: []string{"git-repository-scope:repository:r_k8s_g1", "kubernetes_live:grant-corr"}}
		assertGroupedLiveCounts(t, groupedLiveCounts(read(t, corrOnly, GroupedInventoryByEnvironment)), map[string]int{"": 1})

		// 3. Partial cluster scope grant (only ns scope, missing corr scope): fails closed!
		nsOnly := AggregateFilter{CVEID: cve, AllowedScopeIDs: []string{"git-repository-scope:repository:r_k8s_g1", "kubernetes_live:grant-ns"}}
		assertGroupedLiveCounts(t, groupedLiveCounts(read(t, nsOnly, GroupedInventoryByEnvironment)), map[string]int{"": 1})

		// 4. Both corr + ns cluster scopes granted, but grant-hidden NOT granted:
		//    attributes g1 to "preprod", matches count route = 1, AND marks "preprod" partial (hidden_by_grant)!
		bothA := AggregateFilter{
			CVEID:           cve,
			AllowedScopeIDs: []string{"git-repository-scope:repository:r_k8s_g1", "kubernetes_live:grant-corr", "kubernetes_live:grant-ns"},
		}
		pageA := read(t, bothA, GroupedInventoryByEnvironment)
		assertGroupedLiveCounts(t, groupedLiveCounts(pageA), map[string]int{"preprod": 1})
		if got := groupedLiveRow(t, pageA, "preprod").Completeness; got != GroupCompletenessPartial {
			t.Fatalf("preprod completeness = %q, want partial (kubernetes_live:grant-hidden is ungranted)", got)
		}
		bothAPreprod := bothA
		bothAPreprod.Environment = "preprod"
		if got := total(t, bothAPreprod); got != 1 {
			t.Fatalf("bothA ?environment=preprod count = %d, want 1", got)
		}

		// 5. All cluster scopes + r_k8s_g1 + r_k8s_g2 granted, but ungranted repo r_k8s_secret and
		//    ungranted image:// scope still share sha256:grant-d1 -> hidden_map.granted = TRUE, yet
		//    preprod MUST STILL be partial (hidden_by_grant = true)!
		clustersGrantedSecretHidden := AggregateFilter{
			CVEID: cve,
			AllowedScopeIDs: []string{
				"git-repository-scope:repository:r_k8s_g1",
				"git-repository-scope:repository:r_k8s_g2",
				"kubernetes_live:grant-corr",
				"kubernetes_live:grant-ns",
				"kubernetes_live:grant-hidden",
			},
		}
		pageSecretHidden := read(t, clustersGrantedSecretHidden, GroupedInventoryByEnvironment)
		assertGroupedLiveCounts(t, groupedLiveCounts(pageSecretHidden), map[string]int{"preprod": 2})
		if got := groupedLiveRow(t, pageSecretHidden, "preprod").Completeness; got != GroupCompletenessPartial {
			t.Fatalf("all-clusters-granted with ungranted shared digest repo/image preprod completeness = %q, want partial", got)
		}

		// 6. Granting r_k8s_secret while image://ungranted/secret:1 remains ungranted -> still partial (count 3)!
		imageStillHidden := AggregateFilter{
			CVEID: cve,
			AllowedScopeIDs: []string{
				"git-repository-scope:repository:r_k8s_g1",
				"git-repository-scope:repository:r_k8s_g2",
				"git-repository-scope:repository:r_k8s_secret",
				"kubernetes_live:grant-corr",
				"kubernetes_live:grant-ns",
				"kubernetes_live:grant-hidden",
			},
		}
		pageImageHidden := read(t, imageStillHidden, GroupedInventoryByEnvironment)
		assertGroupedLiveCounts(t, groupedLiveCounts(pageImageHidden), map[string]int{"preprod": 3})
		if got := groupedLiveRow(t, pageImageHidden, "preprod").Completeness; got != GroupCompletenessPartial {
			t.Fatalf("ungranted image:// scope sharing digest preprod completeness = %q, want partial", got)
		}

		// 7. All cluster + repo + image scopes granted -> all 4 findings attribute to "preprod" with completeness=complete.
		allGranted := AggregateFilter{
			CVEID: cve,
			AllowedScopeIDs: append(append([]string(nil), imageStillHidden.AllowedScopeIDs...),
				"image://ungranted/secret:1"),
		}
		pageAll := read(t, allGranted, GroupedInventoryByEnvironment)
		assertGroupedLiveCounts(t, groupedLiveCounts(pageAll), map[string]int{"preprod": 4})
		if got := groupedLiveRow(t, pageAll, "preprod").Completeness; got != GroupCompletenessComplete {
			t.Fatalf("all-granted preprod completeness = %q, want complete", got)
		}

		// 8. Seed 1,500 decoy supports rows in a rolled-back transaction and verify
		//    groupedInventorySupportsQuery(GroupedInventoryByEnvironment) uses
		//    supply_chain_impact_finding_supports_subject_digest_idx for the digest hidden probe
		//    under both force_custom_plan and force_generic_plan with zero Seq Scan on supports.
		supportsSQL, err := groupedInventorySupportsQuery(GroupedInventoryByEnvironment)
		if err != nil {
			t.Fatalf("groupedInventorySupportsQuery: %v", err)
		}
		conn, err := database.Conn(ctx)
		if err != nil {
			t.Fatalf("database.Conn: %v", err)
		}
		defer func() { _ = conn.Close() }()
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, `
INSERT INTO supply_chain_impact_finding_supports (
  fact_id, scope_id, generation_id, canonical_key, finding_id, package_id, repository_id,
  subject_digest, image_ref, cve_id, advisory_id, impact_status, ecosystem,
  detection_profile, observed_version, match_reason, severity_bucket, priority_bucket,
  priority_score, has_payload_finding_id, suppression_state, source_confidence, payload,
  owner_scope_id
)
SELECT
  'fact:decoy:digest:' || i,
  'git-repository-scope:repository:r_k8s_g1',
  'gen:r_k8s_g1',
  'ck:decoy:digest:' || i,
  'finding:decoy:digest:' || i,
  'pkg:npm/decoy-' || i || '@1.0.0',
  'repository:r_k8s_g1',
  'sha256:decoy-digest-' || i,
  '', 'CVE-2026-DECOY', '', 'affected_exact', 'npm', 'precise', '1.0.0',
  'npm_semver_affected_range', 'high', 'high', 80, 1, 'active', 'observed', '{}'::jsonb,
  'git-repository-scope:repository:r_k8s_g1'
FROM generate_series(1, 1500) AS i`); err != nil {
			t.Fatalf("seed 1500 decoy supports: %v", err)
		}
		if _, err := tx.ExecContext(ctx, `ANALYZE supply_chain_impact_finding_supports`); err != nil {
			t.Fatalf("analyze supports: %v", err)
		}
		explainArgs := []any{
			cve, "", "", "", "", "", "", "", "", "", "", "", "", 0, "", false, "",
			array.Of([]string{}), array.Of(clustersGrantedSecretHidden.AllowedScopeIDs), now, 50, 0,
		}
		for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
			if _, err := tx.ExecContext(ctx, `SET LOCAL plan_cache_mode = `+mode); err != nil {
				t.Fatalf("set plan_cache_mode=%s: %v", mode, err)
			}
			rows, err := tx.QueryContext(ctx, `EXPLAIN (ANALYZE, BUFFERS) `+supportsSQL, explainArgs...)
			if err != nil {
				t.Fatalf("EXPLAIN supports grouped (%s): %v", mode, err)
			}
			var lines []string
			for rows.Next() {
				var line string
				if err := rows.Scan(&line); err != nil {
					_ = rows.Close()
					t.Fatalf("scan explain: %v", err)
				}
				lines = append(lines, line)
			}
			_ = rows.Close()
			if err := rows.Err(); err != nil {
				t.Fatalf("explain rows err: %v", err)
			}
			plan := strings.Join(lines, "\n")
			t.Logf("=== EXPLAIN grouped supports hidden_by_grant [%s] ===\n%s", mode, plan)
			if strings.Contains(plan, "Seq Scan on supply_chain_impact_finding_supports") {
				t.Fatalf("grouped supports hidden probe [%s] did Seq Scan on supply_chain_impact_finding_supports:\n%s", mode, plan)
			}
			if !strings.Contains(plan, "supply_chain_impact_finding_supports_subject_digest_idx") {
				t.Fatalf("grouped supports hidden probe [%s] did not use supply_chain_impact_finding_supports_subject_digest_idx:\n%s", mode, plan)
			}
		}
	})
}

// TestGroupedInventorySupportsEqualsTheCountRouteLive holds the granted grouped
// inventory to the legacy count route on the multi-support corpus, where one
// canonical key has copies in several scopes: for every grant shape and every
// non-rank filter, DistinctFindings equals the legacy total and each named
// bucket equals the legacy count for that bucket's own filter. The winners-based
// grouped read could not match here for a scope grant (the pick ran across
// scopes before the grant applied).
func TestGroupedInventorySupportsEqualsTheCountRouteLive(t *testing.T) {
	ctx, database := openSupportsEqualityDatabase(t)
	store := PostgresGroupedInventoryStore{DB: database, ReadFromWinners: true}
	legacy := PostgresAggregateStore{DB: database}
	dimensions := []GroupedInventoryDimension{GroupedInventoryByService, GroupedInventoryByWorkload, GroupedInventoryByEnvironment}

	compared, buckets := 0, 0
	for _, grant := range supportsEqualityGrants() {
		for _, tc := range supportsEqualityFilters() {
			if tc.rank || tc.filter.Limit != 0 {
				continue
			}
			t.Run(grant.name+"/"+tc.name, func(t *testing.T) {
				filter := supportsAggregateFilter(tc.filter)
				filter.AllowedRepositoryIDs, filter.AllowedScopeIDs = grant.repositories, grant.scopes
				want, err := legacy.CountSupplyChainImpactFindings(ctx, filter)
				if err != nil {
					t.Fatalf("legacy count: %v", err)
				}
				for _, dimension := range dimensions {
					page, err := store.SupplyChainImpactGroupedInventory(ctx, filter, dimension, 50, 0)
					if err != nil {
						t.Fatalf("grouped %s: %v", dimension, err)
					}
					if page.DistinctFindings != want.TotalFindings {
						t.Fatalf("%s DistinctFindings = %d, legacy total = %d", dimension, page.DistinctFindings, want.TotalFindings)
					}
					for _, row := range page.Rows {
						if row.Unattributed {
							continue
						}
						bucket := filter
						switch dimension {
						case GroupedInventoryByService:
							bucket.ServiceID = row.Value
						case GroupedInventoryByWorkload:
							bucket.WorkloadID = row.Value
						default:
							bucket.Environment = row.Value
						}
						got, err := legacy.CountSupplyChainImpactFindings(ctx, bucket)
						if err != nil {
							t.Fatalf("legacy bucket count: %v", err)
						}
						if row.Count != got.TotalFindings {
							t.Fatalf("%s bucket %q = %d, legacy count = %d", dimension, row.Value, row.Count, got.TotalFindings)
						}
						buckets++
					}
				}
				compared++
			})
		}
	}
	if compared == 0 || buckets == 0 {
		t.Fatalf("compared %d cases and %d named buckets: the matrix lost its signal", compared, buckets)
	}
}
