// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

//eshu:readiness-helper live-postgres-readiness
//eshu:readiness-helper:reason #8835 helper-only source exercised through a pinned enrolled PostgreSQL runtime or suppression root.

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// bootstrapRuntimeFilterSchema makes each runtime proof independent of test order.
func bootstrapRuntimeFilterSchema(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	if err := storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: database}); err != nil {
		t.Fatalf("apply runtime-filter bootstrap schema: %v", err)
	}
}

// runtimeFilterOwnTx hands the open proof transaction to a store that begins and
// commits its own, so the store runs inside the proof's rolled-back transaction,
// the only place its seeded facts are visible. The outer rollback stays in charge.
type runtimeFilterOwnTx struct{ storagepostgres.SQLTx }

func (tx runtimeFilterOwnTx) Begin(context.Context) (db.Transaction, error) { return tx, nil }
func (runtimeFilterOwnTx) Commit() error                                    { return nil }
func (runtimeFilterOwnTx) Rollback() error                                  { return nil }

// fillSupplyChainImpactSupports runs the real supports backfill over the proof's
// own transaction and fails unless it completes. A grant, an image reference or a
// supplement read is served from the per-support table (#10880 PR-B2a) and is
// refused while the table's readiness marker is incomplete, so a proof that seeds
// finding facts and then reads with the winners gate on must fill the supports
// first, as the migration's backfill does in a deployment.
func fillSupplyChainImpactSupports(t *testing.T, ctx context.Context, tx *sql.Tx) {
	t.Helper()
	resetSupplyChainImpactSupportsMarker(t, ctx, tx)
	backfill := storagepostgres.SupplyChainImpactSupportsBackfill{
		DB:        runtimeFilterOwnTx{storagepostgres.SQLTx{Tx: tx}},
		ChunkSize: 50,
	}
	for step := 0; ; step++ {
		report, err := backfill.RunStep(ctx)
		if err != nil {
			t.Fatalf("supports backfill step %d: %v", step, err)
		}
		if report.Complete {
			return
		}
		if step > 200 {
			t.Fatal("supports backfill did not complete")
		}
	}
}

// resetSupplyChainImpactSupportsMarker returns the supports backfill marker to
// "not started" inside the proof's transaction. The database is shared across
// the readiness packages and an earlier proof may have committed a completed
// marker; the rollback restores it. Without the reset the backfill would find the
// marker complete and fill none of the facts this proof just seeded.
func resetSupplyChainImpactSupportsMarker(t *testing.T, ctx context.Context, tx *sql.Tx) {
	t.Helper()
	if _, err := tx.ExecContext(ctx, `
UPDATE supply_chain_impact_finding_supports_backfill
SET completed_at = NULL, cursor_scope_id = '', cursor_generation_id = '', cursor_fact_id = ''
WHERE marker_name = $1`, storagepostgres.SupplyChainImpactSupportsBackfillMarker); err != nil {
		t.Fatalf("reset supports backfill marker: %v", err)
	}
}

// assertGrantReadRefusedWhileSupportsUnfilled pins the fail-closed contract the
// proofs here used to cover by accident: with the winners gate on, a granted call
// is served from the per-support table and is refused with
// impact.ErrFindingSupportsUnavailable while that table's readiness marker is
// incomplete, instead of falling back to the winners row or the fact table.
func assertGrantReadRefusedWhileSupportsUnfilled(
	t *testing.T,
	ctx context.Context,
	tx *sql.Tx,
	filter impact.FindingFilter,
) {
	t.Helper()
	resetSupplyChainImpactSupportsMarker(t, ctx, tx)
	store := impact.NewPostgresFindingStoreWithReadModel(tx, true)
	_, err := store.ListSupplyChainImpactFindings(ctx, filter)
	if !errors.Is(err, impact.ErrFindingSupportsUnavailable) {
		t.Fatalf("grant list on an unfilled supports table error = %v, want ErrFindingSupportsUnavailable", err)
	}
	// The sentinel also wraps a failed readiness probe. The probe wraps its error
	// with this text, so its absence plus a probe that answers "not ready" without
	// an error pins the reset marker as the reason, not a broken probe.
	if strings.Contains(err.Error(), "read supply chain impact supports readiness") {
		t.Fatalf("grant list refused because the readiness probe failed, not because the marker is incomplete: %v", err)
	}
	if ready, probeErr := storagepostgres.SupplyChainImpactSupportsReady(ctx, storagepostgres.SQLTx{Tx: tx}); probeErr != nil || ready {
		t.Fatalf("supports readiness after the marker reset = %v (err %v), want false with no error", ready, probeErr)
	}
}

func assertSupplyChainRuntimeContextScopesLive(
	t *testing.T,
	ctx context.Context,
	store impact.PostgresFindingStore,
) {
	t.Helper()
	for _, tc := range []struct {
		name                 string
		access               querycontract.RepositoryAccessFilter
		wantCrossScope       bool
		wantConflictingFacts bool
		wantWorkloadCount    int
	}{
		{
			name:              "scope_a_only",
			access:            querycontract.RepositoryAccessFilter{AllowedScopeIDs: []string{runtimeFilterLiveScopeA}},
			wantWorkloadCount: 6,
		},
		{
			name: "lower_precedence_decoy_repository_grant",
			access: querycontract.RepositoryAccessFilter{
				AllowedRepositoryIDs: []string{runtimeFilterLiveDecoyRepo},
				AllowedScopeIDs:      []string{runtimeFilterLiveScopeA},
			},
			wantWorkloadCount: 6,
		},
		{
			name:                 "canonical_repository_grant",
			access:               querycontract.RepositoryAccessFilter{AllowedRepositoryIDs: []string{runtimeFilterLiveRepository}},
			wantCrossScope:       true,
			wantConflictingFacts: true,
			wantWorkloadCount:    8,
		},
		{
			name:                 "unrestricted",
			access:               querycontract.RepositoryAccessFilter{AllScopes: true},
			wantCrossScope:       true,
			wantConflictingFacts: true,
			wantWorkloadCount:    8,
		},
	} {
		tc := tc
		t.Run("runtime_context_"+tc.name, func(t *testing.T) {
			handler := &Handler{ImpactFindings: store}
			rows := []impact.FindingRow{{RepositoryID: runtimeFilterLiveRepository}}
			if err := handler.applySupplyChainRuntimeContext(ctx, rows, tc.access); err != nil {
				t.Fatalf("apply runtime context: %v", err)
			}
			resolved := rows[0].RuntimeContext
			if resolved == nil {
				t.Fatal("runtime context = nil, want labeled context")
			}
			if got := len(resolved.WorkloadIDs); got != tc.wantWorkloadCount {
				t.Fatalf("workload count = %d, want %d: %v", got, tc.wantWorkloadCount, resolved.WorkloadIDs)
			}
			hasCrossScope := querycontract.ContainsAuthString(resolved.ServiceIDs, "service:5747:tenant-b") &&
				querycontract.ContainsAuthString(resolved.WorkloadIDs, "workload:5747:tenant-b") &&
				querycontract.ContainsAuthString(resolved.Environments, "staging-5747")
			if hasCrossScope != tc.wantCrossScope {
				t.Fatalf("cross-scope context present = %v, want %v: %+v", hasCrossScope, tc.wantCrossScope, resolved)
			}
			hasConflictingFacts := querycontract.ContainsAuthString(resolved.WorkloadIDs, "workload:5747:conflicting-payload-scope") &&
				querycontract.ContainsAuthString(resolved.ServiceIDs, "service:5747:conflicting-related-scope") &&
				querycontract.ContainsAuthString(resolved.Environments, "conflicting-envelope-5747")
			if hasConflictingFacts != tc.wantConflictingFacts {
				t.Fatalf("conflicting-anchor context present = %v, want %v: %+v", hasConflictingFacts, tc.wantConflictingFacts, resolved)
			}
		})
	}
}

func assertSupplyChainConflictingAnchorFiltersLive(
	t *testing.T,
	ctx context.Context,
	findingStore impact.PostgresFindingStore,
	aggregateStore impact.PostgresAggregateStore,
) {
	t.Helper()
	for _, tc := range []struct {
		name        string
		workloadID  string
		serviceID   string
		environment string
	}{
		{name: "payload_scope", workloadID: "workload:5747:conflicting-payload-scope"},
		{name: "related_scope", serviceID: "service:5747:conflicting-related-scope"},
		{name: "envelope_scope", environment: "conflicting-envelope-5747"},
	} {
		tc := tc
		t.Run("conflicting_anchor_filter_"+tc.name, func(t *testing.T) {
			listFilter := impact.FindingFilter{
				CVEID:                runtimeFilterLiveCVE,
				WorkloadID:           tc.workloadID,
				ServiceID:            tc.serviceID,
				Environment:          tc.environment,
				DetectionProfile:     "comprehensive",
				Limit:                10,
				AllowedRepositoryIDs: []string{runtimeFilterLiveDecoyRepo},
				AllowedScopeIDs:      []string{runtimeFilterLiveScopeA},
			}
			assertSupplyChainRuntimeFilterListCount(t, ctx, findingStore, listFilter, false, 0)
			assertSupplyChainRuntimeFilterListCount(t, ctx, findingStore, listFilter, true, 0)

			aggregateFilter := impact.AggregateFilter{
				CVEID:                runtimeFilterLiveCVE,
				WorkloadID:           tc.workloadID,
				ServiceID:            tc.serviceID,
				Environment:          tc.environment,
				DetectionProfile:     "comprehensive",
				AllowedRepositoryIDs: []string{runtimeFilterLiveDecoyRepo},
				AllowedScopeIDs:      []string{runtimeFilterLiveScopeA},
			}
			count, err := aggregateStore.CountSupplyChainImpactFindings(ctx, aggregateFilter)
			if err != nil {
				t.Fatalf("count conflicting anchor: %v", err)
			}
			if count.TotalFindings != 0 {
				t.Fatalf("count conflicting anchor = %d, want 0", count.TotalFindings)
			}
			inventoryPage, err := aggregateStore.SupplyChainImpactInventory(
				ctx,
				aggregateFilter,
				impact.InventoryByStatus,
				10,
				0,
			)
			inventory := inventoryPage.Rows
			if err != nil {
				t.Fatalf("inventory conflicting anchor: %v", err)
			}
			if len(inventory) != 0 {
				t.Fatalf("inventory conflicting anchor = %#v, want empty", inventory)
			}
			if tc.environment != "" {
				return
			}
			_, err = findingStore.ExplainSupplyChainImpact(ctx, packet.ExplanationFilter{
				CVEID:                runtimeFilterLiveCVE,
				PackageID:            runtimeFilterLivePackage,
				WorkloadID:           tc.workloadID,
				ServiceID:            tc.serviceID,
				AllowedRepositoryIDs: []string{runtimeFilterLiveDecoyRepo},
				AllowedScopeIDs:      []string{runtimeFilterLiveScopeA},
			})
			if !errors.Is(err, impact.ErrExplanationNotFound) {
				t.Fatalf("explain conflicting anchor error = %v, want not found", err)
			}
		})
	}
}

func assertSupplyChainStaleBakedFiltersLive(
	t *testing.T,
	ctx context.Context,
	findingStore impact.PostgresFindingStore,
	aggregateStore impact.PostgresAggregateStore,
) {
	t.Helper()
	for _, tc := range []struct {
		name        string
		workloadID  string
		serviceID   string
		environment string
	}{
		{name: "workload", workloadID: "workload:5747:stale-baked"},
		{name: "service", serviceID: "service:5747:stale-baked"},
		{name: "environment", environment: "stale-baked-5747"},
	} {
		tc := tc
		t.Run("stale_baked_filter_"+tc.name, func(t *testing.T) {
			listFilter := impact.FindingFilter{
				CVEID:            runtimeFilterLiveCVE,
				PackageID:        runtimeFilterLiveBakedPkg,
				WorkloadID:       tc.workloadID,
				ServiceID:        tc.serviceID,
				Environment:      tc.environment,
				DetectionProfile: "comprehensive",
				Limit:            10,
				AllowedScopeIDs:  []string{runtimeFilterLiveScopeA},
			}
			assertSupplyChainRuntimeFilterListCount(t, ctx, findingStore, listFilter, false, 0)
			assertSupplyChainRuntimeFilterListCount(t, ctx, findingStore, listFilter, true, 0)

			aggregateFilter := impact.AggregateFilter{
				CVEID:            runtimeFilterLiveCVE,
				PackageID:        runtimeFilterLiveBakedPkg,
				WorkloadID:       tc.workloadID,
				ServiceID:        tc.serviceID,
				Environment:      tc.environment,
				DetectionProfile: "comprehensive",
				AllowedScopeIDs:  []string{runtimeFilterLiveScopeA},
			}
			count, err := aggregateStore.CountSupplyChainImpactFindings(ctx, aggregateFilter)
			if err != nil {
				t.Fatalf("count stale baked selector: %v", err)
			}
			if count.TotalFindings != 0 {
				t.Fatalf("count stale baked selector = %d, want 0", count.TotalFindings)
			}
			inventoryPage, err := aggregateStore.SupplyChainImpactInventory(
				ctx,
				aggregateFilter,
				impact.InventoryByStatus,
				10,
				0,
			)
			inventory := inventoryPage.Rows
			if err != nil {
				t.Fatalf("inventory stale baked selector: %v", err)
			}
			if len(inventory) != 0 {
				t.Fatalf("inventory stale baked selector = %#v, want empty", inventory)
			}
			if tc.environment != "" {
				return
			}
			_, err = findingStore.ExplainSupplyChainImpact(ctx, packet.ExplanationFilter{
				CVEID:           runtimeFilterLiveCVE,
				PackageID:       runtimeFilterLiveBakedPkg,
				WorkloadID:      tc.workloadID,
				ServiceID:       tc.serviceID,
				AllowedScopeIDs: []string{runtimeFilterLiveScopeA},
			})
			if !errors.Is(err, impact.ErrExplanationNotFound) {
				t.Fatalf("explain stale baked selector error = %v, want not found", err)
			}
		})
	}
}

func assertSupplyChainK8sNamespaceEnvRuntimeLive(
	t *testing.T,
	ctx context.Context,
	tx *sql.Tx,
	findingStore impact.PostgresFindingStore,
	aggregateStore impact.PostgresAggregateStore,
) {
	t.Helper()
	const (
		cve           = "CVE-2026-12160-RT"
		repo          = "repository:r_12160_rt"
		repoScope     = "git-repository-scope:repository:r_12160_rt"
		repoGen       = "gen:12160:rt:repo"
		clusterScope  = "kubernetes_live:12160-rt"
		clusterGen    = "gen:12160:rt:cluster"
		runningDigest = "sha256:12160-rt-running"
		idleDigest    = "sha256:12160-rt-idle"
		standaloneDig = "sha256:12160-rt-standalone"
		standaloneScp = "image:12160:rt:standalone"
		standaloneGen = "gen:12160:rt:standalone"
	)
	for _, sc := range []struct {
		id, kind, gen string
	}{
		{repoScope, "repository", repoGen},
		{clusterScope, "cluster", clusterGen},
		{standaloneScp, "synthetic", standaloneGen},
	} {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, $2, 'kubernetes_live', $1, 'kubernetes_live', $1, NOW(), NOW(), 'active', $3, '{}'::jsonb)`,
			sc.id, sc.kind, sc.gen); err != nil {
			t.Fatalf("insert k8s rt scope %s: %v", sc.id, err)
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'snapshot', NOW(), NOW(), 'active', NOW(), '{}'::jsonb)`,
			sc.gen, sc.id); err != nil {
			t.Fatalf("insert k8s rt gen %s: %v", sc.gen, err)
		}
	}

	insertSupplyChainRuntimeFilterFact(t, ctx, tx, "ns:12160:rt:prod", clusterScope, clusterGen, "kubernetes_live.namespace", false, map[string]any{
		"object_id":  "k8s:c-rt:ns:payments",
		"cluster_id": "c-rt",
		"namespace":  "payments",
		"labels":     map[string]any{"app.kubernetes.io/environment": "production"},
	})
	// #12920 PR1: the runtime-filter namespace leg reads the read model, so
	// mirror the fact exactly as the kubernetes/objects projector writes it
	// (cluster-scoped: name is the namespace, namespace column blank). The
	// runtime-context digest lookup still reads the fact above.
	if _, err := tx.ExecContext(ctx, `
INSERT INTO kubernetes_live_objects_current (
  cluster_id, object_id, scope_id, generation_id, namespace, kind, api_version, name, labels, observed_at
) VALUES ('c-rt', 'k8s:c-rt:ns:payments', $1, $2, '', 'Namespace', 'v1', 'payments',
  '{"app.kubernetes.io/environment": "production"}'::jsonb, NOW())`, clusterScope, clusterGen); err != nil {
		t.Fatalf("insert namespace read-model row: %v", err)
	}
	insertSupplyChainRuntimeFilterFact(t, ctx, tx, "corr:12160:rt:running", clusterScope, clusterGen, "reducer_kubernetes_correlation", false, map[string]any{
		"cluster_id": "c-rt", "namespace": "payments", "source_digest": runningDigest,
		"outcome": "exact", "join_mode": "digest", "identity_edge_key": "", "provenance_only": false,
	})
	insertSupplyChainRuntimeFilterFact(t, ctx, tx, "corr:12160:rt:standalone", clusterScope, clusterGen, "reducer_kubernetes_correlation", false, map[string]any{
		"cluster_id": "c-rt", "namespace": "payments", "source_digest": standaloneDig,
		"outcome": "exact", "join_mode": "digest", "identity_edge_key": "", "provenance_only": false,
	})

	seedFinding := func(factID, findingID, scopeID, genID, repoID, digest, pkg string) {
		insertSupplyChainRuntimeFilterFact(t, ctx, tx, factID, scopeID, genID, impact.FindingFactKind, false, map[string]any{
			"finding_id":        findingID,
			"cve_id":            cve,
			"package_id":        pkg,
			"repository_id":     repoID,
			"subject_digest":    digest,
			"impact_status":     "affected_exact",
			"detection_profile": "comprehensive",
			"priority_score":    "50",
			"priority_bucket":   "high",
			"suppression_state": "active",
			"service_ids":       []string{},
			"workload_ids":      []string{},
			"environments":      []string{},
			"evidence_fact_ids": []string{},
		})
	}
	seedFinding("fact:12160:rt:f-run", "finding:12160:rt:run", repoScope, repoGen, repo, runningDigest, "pkg:deb/example/run")
	seedFinding("fact:12160:rt:f-idle", "finding:12160:rt:idle", repoScope, repoGen, repo, idleDigest, "pkg:deb/example/idle")
	seedFinding("fact:12160:rt:f-empty", "finding:12160:rt:empty", repoScope, repoGen, repo, "", "pkg:deb/example/empty")
	seedFinding("fact:12160:rt:f-standalone", "finding:12160:rt:standalone", standaloneScp, standaloneGen, "", standaloneDig, "pkg:deb/example/standalone")
	fillSupplyChainImpactSupports(t, ctx, tx)

	t.Run("k8s_ns_env_filter_and_runtime_context", func(t *testing.T) {
		grantedScopes := []string{repoScope, standaloneScp, clusterScope}
		// ?environment=prod returns ONLY runningDigest + standaloneDig (2 findings), never idleDigest or empty digest!
		filter := impact.FindingFilter{
			CVEID:            cve,
			Environment:      "prod",
			DetectionProfile: "comprehensive",
			Limit:            10,
			AllowedScopeIDs:  grantedScopes,
		}
		assertSupplyChainRuntimeFilterListCount(t, ctx, findingStore, filter, false, 2)
		assertSupplyChainRuntimeFilterListCount(t, ctx, findingStore, filter, true, 2)

		count, err := aggregateStore.CountSupplyChainImpactFindings(ctx, impact.AggregateFilter{
			CVEID:            cve,
			Environment:      "prod",
			DetectionProfile: "comprehensive",
			AllowedScopeIDs:  grantedScopes,
		})
		if err != nil {
			t.Fatalf("k8s env count: %v", err)
		}
		if count.TotalFindings != 2 {
			t.Fatalf("k8s env count = %d, want 2", count.TotalFindings)
		}

		// Without clusterScope grant, ?environment=prod fails closed -> 0 findings!
		deniedFilter := filter
		deniedFilter.AllowedScopeIDs = []string{repoScope, standaloneScp}
		assertSupplyChainRuntimeFilterListCount(t, ctx, findingStore, deniedFilter, false, 0)
		assertSupplyChainRuntimeFilterListCount(t, ctx, findingStore, deniedFilter, true, 0)

		// applySupplyChainRuntimeContext populates digest-scoped "prod" ONLY on runningDigest and standaloneDig,
		// NEVER leaking to idleDigest or emptyDigest on the same repo, and NEVER polluting EnvironmentEvidence!
		handler := &Handler{ImpactFindings: findingStore}
		rows := []impact.FindingRow{
			{FindingID: "run", RepositoryID: repo, SubjectDigest: runningDigest},
			{FindingID: "idle", RepositoryID: repo, SubjectDigest: idleDigest},
			{FindingID: "empty", RepositoryID: repo, SubjectDigest: ""},
			{FindingID: "standalone", RepositoryID: "", SubjectDigest: standaloneDig},
		}
		if err := handler.applySupplyChainRuntimeContext(ctx, rows, querycontract.RepositoryAccessFilter{AllowedScopeIDs: grantedScopes}); err != nil {
			t.Fatalf("applySupplyChainRuntimeContext granted: %v", err)
		}
		if rows[0].RuntimeContext == nil || !querycontract.ContainsAuthString(rows[0].RuntimeContext.Environments, "prod") {
			t.Fatalf("running row runtime_context = %+v, want prod", rows[0].RuntimeContext)
		}
		if len(rows[0].RuntimeContext.EnvironmentEvidence) != 0 {
			t.Fatalf("running row EnvironmentEvidence = %#v, want empty (unpolluted #5426)", rows[0].RuntimeContext.EnvironmentEvidence)
		}
		if len(rows[1].RuntimeContext.Environments) != 0 {
			t.Fatalf("idle row environments = %v, want empty (zero repo-coincident leakage)", rows[1].RuntimeContext.Environments)
		}
		if len(rows[2].RuntimeContext.Environments) != 0 {
			t.Fatalf("empty-digest row environments = %v, want empty (zero repo-coincident leakage)", rows[2].RuntimeContext.Environments)
		}
		if rows[3].RuntimeContext == nil || !querycontract.ContainsAuthString(rows[3].RuntimeContext.Environments, "prod") {
			t.Fatalf("standalone row runtime_context = %+v, want prod", rows[3].RuntimeContext)
		}

		// Scoped token without clusterScope fails closed in runtime_context too!
		deniedRows := []impact.FindingRow{
			{FindingID: "run", RepositoryID: repo, SubjectDigest: runningDigest},
			{FindingID: "standalone", RepositoryID: "", SubjectDigest: standaloneDig},
		}
		if err := handler.applySupplyChainRuntimeContext(ctx, deniedRows, querycontract.RepositoryAccessFilter{AllowedScopeIDs: []string{repoScope, standaloneScp}}); err != nil {
			t.Fatalf("applySupplyChainRuntimeContext denied: %v", err)
		}
		if len(deniedRows[0].RuntimeContext.Environments) != 0 {
			t.Fatalf("denied running row environments = %v, want empty", deniedRows[0].RuntimeContext.Environments)
		}
		if deniedRows[1].RuntimeContext != nil {
			t.Fatalf("denied standalone row runtime_context = %+v, want nil", deniedRows[1].RuntimeContext)
		}
	})
}
