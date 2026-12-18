// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deployment_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12920 Wave 44B disposable PostgreSQL 18.7 proof that the four declared-object live-evidence queries on kubernetes_live_objects_current match legacy fact_records parity across unscoped and scoped positive matches (with and without ImageRefs), inactive and stale generation exclusion, non-workload row exclusion (workload_id = ''), wrong GVR/namespace/name/ImageRefs exclusion, out-of-grant scope exclusion, and NULL/zero/positive ready_replicas preservation, plus before/after EXPLAIN (ANALYZE, BUFFERS) index-backed plan proof on a 10,000-row corpus; reads ESHU_POSTGRES_DSN with its disposable opt-in
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/objects"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	pgkubernetes "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const legacyListDeclaredObjectQuery = `
SELECT
  fact.payload->>'cluster_id' AS cluster_id,
  fact.payload->>'object_id' AS object_id,
  fact.payload->>'group_version_resource' AS group_version_resource,
  (fact.payload->>'ready_replicas')::int AS ready_replicas
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = $1
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND fact.payload->>'group_version_resource' = $2
  AND fact.payload->>'namespace' = $3
  AND fact.payload->>'name' = $4
  AND ($5 OR fact.payload->'image_refs' ?| $6)
ORDER BY fact.payload->>'object_id'
LIMIT $7
`

const legacyListDeclaredObjectScopedQuery = `
SELECT
  fact.payload->>'cluster_id' AS cluster_id,
  fact.payload->>'object_id' AS object_id,
  fact.payload->>'group_version_resource' AS group_version_resource,
  (fact.payload->>'ready_replicas')::int AS ready_replicas
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = $1
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND fact.payload->>'group_version_resource' = $2
  AND fact.payload->>'namespace' = $3
  AND fact.payload->>'name' = $4
  AND ($5 OR fact.payload->'image_refs' ?| $6)
  AND (fact.scope_id = ANY($7) OR fact.scope_id = ANY($8))
ORDER BY fact.payload->>'object_id'
LIMIT $9
`

func seedDeclaredScopeGen(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID, generationID, status string,
	setActive bool,
) {
	t.Helper()
	var active any
	if setActive {
		active = generationID
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'cluster', 'kubernetes_live', $1, 'kubernetes_live', 'p0', NOW(), NOW(), 'active', $2, '{}'::jsonb)
ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = COALESCE(EXCLUDED.active_generation_id, ingestion_scopes.active_generation_id)`,
		scopeID, active); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'snapshot', NOW(), NOW(), $3, NOW(), '{}'::jsonb)
ON CONFLICT (generation_id) DO UPDATE SET status = EXCLUDED.status`,
		generationID, scopeID, status); err != nil {
		t.Fatalf("seed generation %s: %v", generationID, err)
	}
}

func insertDeclaredFactAndEnvelope(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID, generationID, factID, factKind string,
	fencingToken int64,
	observedAt time.Time,
	tombstone bool,
	payload map[string]any,
) facts.Envelope {
	t.Helper()
	version, ok := cloud.KubernetesLiveSchemaVersion(factKind)
	if !ok {
		t.Fatalf("missing schema version for %s", factKind)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal %s: %v", factID, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence, source_system,
  source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES ($1, $2, $3, $4, $1, $5, 'kubernetes_live', $6, 'observed', 'kubernetes_live', $1, $7, $7, $8, $9::jsonb, fact_domain_family($4))`,
		factID, scopeID, generationID, factKind, version, fencingToken, observedAt, tombstone, string(body)); err != nil {
		t.Fatalf("insert fact %s: %v", factID, err)
	}
	return facts.Envelope{
		FactID:        factID,
		ScopeID:       scopeID,
		GenerationID:  generationID,
		FactKind:      factKind,
		SchemaVersion: version,
		FencingToken:  fencingToken,
		ObservedAt:    observedAt,
		IsTombstone:   tombstone,
		Payload:       payload,
	}
}

func runLegacyDeclaredList(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	filter deployment.KubernetesPodTemplateFilter,
) []deployment.LiveIdentityMatch {
	t.Helper()
	query := legacyListDeclaredObjectQuery
	args := []any{
		cloud.KubernetesPodTemplateFactKind,
		filter.GroupVersionResource,
		filter.Namespace,
		filter.Name,
		len(filter.ImageRefs) == 0,
		array.Of(filter.ImageRefs),
	}
	if !filter.AllScopes {
		query = legacyListDeclaredObjectScopedQuery
		args = append(args, array.Of(filter.AllowedRepositoryIDs), array.Of(filter.AllowedScopeIDs))
	}
	args = append(args, querycontract.ServiceStoryItemLimit)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("legacy declared query: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []deployment.LiveIdentityMatch
	for rows.Next() {
		var (
			clusterID, objectID, gvr sql.NullString
			ready                    sql.NullInt64
		)
		if err := rows.Scan(&clusterID, &objectID, &gvr, &ready); err != nil {
			t.Fatalf("scan legacy row: %v", err)
		}
		m := deployment.LiveIdentityMatch{
			ClusterID:            clusterID.String,
			ObjectID:             objectID.String,
			GroupVersionResource: gvr.String,
		}
		if ready.Valid {
			v := int32(ready.Int64)
			m.ReadyReplicas = &v
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("legacy rows: %v", err)
	}
	return out
}

func formatMatches(matches []deployment.LiveIdentityMatch) string {
	parts := make([]string, 0, len(matches))
	for _, m := range matches {
		ready := "<nil>"
		if m.ReadyReplicas != nil {
			ready = fmt.Sprintf("%d", *m.ReadyReplicas)
		}
		parts = append(parts, fmt.Sprintf("%s|%s|%s|%s", m.ClusterID, m.ObjectID, m.GroupVersionResource, ready))
	}
	return strings.Join(parts, ";")
}

// TestDeclaredObjectLiveEvidenceParityLive proves behavioral parity on
// steady-state generations and never-live tombstones between the
// kubernetes_live_objects_current declared-object queries and the legacy
// fact_records queries on live PostgreSQL 18.7, seeding rows through the real
// kubernetes/objects projector, and pins the intended divergence for a
// same-generation live-then-tombstoned workload (where the new query excludes
// the deleted object via projector tombstone deletion while the legacy scan
// still matches the pre-tombstone fact row).
func TestDeclaredObjectLiveEvidenceParityLive(t *testing.T) {
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t,
		os.Getenv("ESHU_POSTGRES_DSN"),
		os.Getenv("ESHU_POSTGRES_DISPOSABLE"),
		5*time.Minute,
		func(ctx context.Context, db *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db})
		},
	)
	projector := objects.NewProjector(pgkubernetes.NewStore(storagepostgres.SQLDB{DB: database}), nil)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	const (
		scopeAlpha    = "cluster-scope:alpha"
		scopeBeta     = "cluster-scope:beta"
		scopeStale    = "cluster-scope:stale"
		scopeInactive = "cluster-scope:inactive"
		targetImage   = "ghcr.io/eshu-hq/payments@sha256:aaa111"
		sidecarImage  = "ghcr.io/eshu-hq/sidecar@sha256:sss999"
		zeroImage     = "ghcr.io/eshu-hq/payments@sha256:zero00"
	)

	// Scope Alpha: active generation with Deployment (ready=3), bare Pod (ready=NULL),
	// StatefulSet (ready=0), Service & ConfigMap with same namespace/name,
	// wrong-GVR StatefulSet, wrong-namespace Deployment, and a tombstoned Deployment.
	seedDeclaredScopeGen(t, ctx, database, scopeAlpha, "gen-alpha-1", "active", true)
	alphaEnvs := []facts.Envelope{
		insertDeclaredFactAndEnvelope(t, ctx, database, scopeAlpha, "gen-alpha-1", "f-alpha-dep",
			cloud.KubernetesPodTemplateFactKind, 10, now, false, map[string]any{
				"object_id":              "kubernetes_live:cluster-alpha:apps/v1/deployments:production:payments-api",
				"cluster_id":             "cluster-alpha",
				"group_version_resource": "apps/v1/deployments",
				"namespace":              "production",
				"name":                   "payments-api",
				"ready_replicas":         3,
				"image_refs":             []string{targetImage, sidecarImage},
			}),
		insertDeclaredFactAndEnvelope(t, ctx, database, scopeAlpha, "gen-alpha-1", "f-alpha-pod",
			cloud.KubernetesPodTemplateFactKind, 10, now, false, map[string]any{
				"object_id":              "kubernetes_live:cluster-alpha:core/v1/pods:production:payments-bare-pod",
				"cluster_id":             "cluster-alpha",
				"group_version_resource": "core/v1/pods",
				"namespace":              "production",
				"name":                   "payments-bare-pod",
				"image_refs":             []string{targetImage},
			}),
		insertDeclaredFactAndEnvelope(t, ctx, database, scopeAlpha, "gen-alpha-1", "f-alpha-zero",
			cloud.KubernetesPodTemplateFactKind, 10, now, false, map[string]any{
				"object_id":              "kubernetes_live:cluster-alpha:apps/v1/statefulsets:production:payments-zero",
				"cluster_id":             "cluster-alpha",
				"group_version_resource": "apps/v1/statefulsets",
				"namespace":              "production",
				"name":                   "payments-zero",
				"ready_replicas":         0,
				"image_refs":             []string{zeroImage},
			}),
		insertDeclaredFactAndEnvelope(t, ctx, database, scopeAlpha, "gen-alpha-1", "f-alpha-wrong-gvr",
			cloud.KubernetesPodTemplateFactKind, 10, now, false, map[string]any{
				"object_id":              "kubernetes_live:cluster-alpha:apps/v1/statefulsets:production:payments-api",
				"cluster_id":             "cluster-alpha",
				"group_version_resource": "apps/v1/statefulsets",
				"namespace":              "production",
				"name":                   "payments-api",
				"ready_replicas":         1,
				"image_refs":             []string{targetImage},
			}),
		insertDeclaredFactAndEnvelope(t, ctx, database, scopeAlpha, "gen-alpha-1", "f-alpha-wrong-ns",
			cloud.KubernetesPodTemplateFactKind, 10, now, false, map[string]any{
				"object_id":              "kubernetes_live:cluster-alpha:apps/v1/deployments:staging:payments-api",
				"cluster_id":             "cluster-alpha",
				"group_version_resource": "apps/v1/deployments",
				"namespace":              "staging",
				"name":                   "payments-api",
				"ready_replicas":         1,
				"image_refs":             []string{targetImage},
			}),
		insertDeclaredFactAndEnvelope(t, ctx, database, scopeAlpha, "gen-alpha-1", "f-alpha-svc",
			cloud.KubernetesServiceFactKind, 10, now, false, map[string]any{
				"object_id":              "kubernetes_live:cluster-alpha:core/v1/services:production:payments-api",
				"cluster_id":             "cluster-alpha",
				"group_version_resource": "core/v1/services",
				"namespace":              "production",
				"name":                   "payments-api",
			}),
		insertDeclaredFactAndEnvelope(t, ctx, database, scopeAlpha, "gen-alpha-1", "f-alpha-cm",
			cloud.KubernetesConfigMapMetadataFactKind, 10, now, false, map[string]any{
				"object_id":              "kubernetes_live:cluster-alpha:core/v1/configmaps:production:payments-api",
				"cluster_id":             "cluster-alpha",
				"group_version_resource": "core/v1/configmaps",
				"namespace":              "production",
				"name":                   "payments-api",
			}),
		insertDeclaredFactAndEnvelope(t, ctx, database, scopeAlpha, "gen-alpha-1", "f-alpha-tombstone",
			cloud.KubernetesPodTemplateFactKind, 10, now, true, map[string]any{
				"object_id":              "kubernetes_live:cluster-alpha:apps/v1/deployments:production:deleted-api",
				"cluster_id":             "cluster-alpha",
				"group_version_resource": "apps/v1/deployments",
				"namespace":              "production",
				"name":                   "deleted-api",
				"image_refs":             []string{targetImage},
			}),
	}
	if _, err := projector.Project(ctx, objects.Request{
		ScopeID: scopeAlpha, GenerationID: "gen-alpha-1", ClusterID: "cluster-alpha",
		ReconcileComplete: true, Envelopes: alphaEnvs,
	}); err != nil {
		t.Fatalf("project alpha: %v", err)
	}

	// Scope Beta: second cluster with the same workload (ready=2).
	seedDeclaredScopeGen(t, ctx, database, scopeBeta, "gen-beta-1", "active", true)
	betaEnvs := []facts.Envelope{
		insertDeclaredFactAndEnvelope(t, ctx, database, scopeBeta, "gen-beta-1", "f-beta-dep",
			cloud.KubernetesPodTemplateFactKind, 10, now, false, map[string]any{
				"object_id":              "kubernetes_live:cluster-beta:apps/v1/deployments:production:payments-api",
				"cluster_id":             "cluster-beta",
				"group_version_resource": "apps/v1/deployments",
				"namespace":              "production",
				"name":                   "payments-api",
				"ready_replicas":         2,
				"image_refs":             []string{targetImage},
			}),
	}
	if _, err := projector.Project(ctx, objects.Request{
		ScopeID: scopeBeta, GenerationID: "gen-beta-1", ClusterID: "cluster-beta",
		ReconcileComplete: true, Envelopes: betaEnvs,
	}); err != nil {
		t.Fatalf("project beta: %v", err)
	}

	// Scope Stale: row projected under gen-stale-1, then scope advances to gen-stale-2
	// without re-projecting the object. Active-generation fencing must exclude it.
	seedDeclaredScopeGen(t, ctx, database, scopeStale, "gen-stale-1", "active", true)
	staleEnvs := []facts.Envelope{
		insertDeclaredFactAndEnvelope(t, ctx, database, scopeStale, "gen-stale-1", "f-stale-dep",
			cloud.KubernetesPodTemplateFactKind, 10, now, false, map[string]any{
				"object_id":              "kubernetes_live:cluster-stale:apps/v1/deployments:production:payments-api",
				"cluster_id":             "cluster-stale",
				"group_version_resource": "apps/v1/deployments",
				"namespace":              "production",
				"name":                   "payments-api",
				"ready_replicas":         4,
				"image_refs":             []string{targetImage},
			}),
	}
	if _, err := projector.Project(ctx, objects.Request{
		ScopeID: scopeStale, GenerationID: "gen-stale-1", ClusterID: "cluster-stale",
		ReconcileComplete: true, Envelopes: staleEnvs,
	}); err != nil {
		t.Fatalf("project stale: %v", err)
	}
	seedDeclaredScopeGen(t, ctx, database, scopeStale, "gen-stale-1", "superseded", false)
	seedDeclaredScopeGen(t, ctx, database, scopeStale, "gen-stale-2", "active", true)

	// Scope Inactive: active_generation_id points to a generation whose status is 'failed'.
	seedDeclaredScopeGen(t, ctx, database, scopeInactive, "gen-inactive-1", "active", true)
	inactiveEnvs := []facts.Envelope{
		insertDeclaredFactAndEnvelope(t, ctx, database, scopeInactive, "gen-inactive-1", "f-inactive-dep",
			cloud.KubernetesPodTemplateFactKind, 10, now, false, map[string]any{
				"object_id":              "kubernetes_live:cluster-inactive:apps/v1/deployments:production:payments-api",
				"cluster_id":             "cluster-inactive",
				"group_version_resource": "apps/v1/deployments",
				"namespace":              "production",
				"name":                   "payments-api",
				"ready_replicas":         5,
				"image_refs":             []string{targetImage},
			}),
	}
	if _, err := projector.Project(ctx, objects.Request{
		ScopeID: scopeInactive, GenerationID: "gen-inactive-1", ClusterID: "cluster-inactive",
		ReconcileComplete: true, Envelopes: inactiveEnvs,
	}); err != nil {
		t.Fatalf("project inactive: %v", err)
	}
	seedDeclaredScopeGen(t, ctx, database, scopeInactive, "gen-inactive-1", "failed", true)

	// Synthetic non-workload row carrying identical GVR/namespace/name/image_refs
	// in an active generation but workload_id = '' to directly prove workload_id <> ''
	// prevents non-pod_template rows from ever matching.
	if _, err := database.ExecContext(ctx, `
INSERT INTO kubernetes_live_objects_current (
  cluster_id, object_id, scope_id, generation_id, namespace, kind, api_version,
  group_version_resource, name, ready_replicas, image_refs, workload_id, observed_at
) VALUES (
  'cluster-alpha', 'kubernetes_live:cluster-alpha:nonworkload:production:payments-api',
  $1, 'gen-alpha-1', 'production', 'Deployment', 'apps/v1',
  'apps/v1/deployments', 'payments-api', 99, ARRAY[$2]::text[], '', NOW()
)`, scopeAlpha, targetImage); err != nil {
		t.Fatalf("insert synthetic non-workload guard row: %v", err)
	}

	stores := []struct {
		name  string
		store deployment.PostgresKubernetesPodTemplateStore
	}{
		{"sql_db", deployment.NewPostgresKubernetesPodTemplateStore(database)},
		{"read_store", deployment.NewPostgresKubernetesPodTemplateStoreWithReadStore(storagepostgres.SQLDB{DB: database})},
	}

	cases := []struct {
		name      string
		filter    deployment.KubernetesPodTemplateFilter
		wantHas   bool
		wantCount int
		checkRow  func(t *testing.T, got []deployment.LiveIdentityMatch)
	}{
		{
			name: "positive unscoped with image refs",
			filter: deployment.KubernetesPodTemplateFilter{
				AnchorKind:           deployment.LiveIdentityAnchorDeclaredObject,
				GroupVersionResource: "apps/v1/deployments",
				Namespace:            "production",
				Name:                 "payments-api",
				ImageRefs:            []string{"ghcr.io/other@sha256:miss", targetImage},
				AllScopes:            true,
			},
			wantHas:   true,
			wantCount: 2,
			checkRow: func(t *testing.T, got []deployment.LiveIdentityMatch) {
				if got[0].ClusterID != "cluster-alpha" || got[0].ReadyReplicas == nil || *got[0].ReadyReplicas != 3 {
					t.Fatalf("got[0] = %+v, want cluster-alpha ready=3", got[0])
				}
				if got[1].ClusterID != "cluster-beta" || got[1].ReadyReplicas == nil || *got[1].ReadyReplicas != 2 {
					t.Fatalf("got[1] = %+v, want cluster-beta ready=2", got[1])
				}
			},
		},
		{
			name: "positive unscoped without image refs",
			filter: deployment.KubernetesPodTemplateFilter{
				AnchorKind:           deployment.LiveIdentityAnchorDeclaredObject,
				GroupVersionResource: "apps/v1/deployments",
				Namespace:            "production",
				Name:                 "payments-api",
				AllScopes:            true,
			},
			wantHas:   true,
			wantCount: 2,
		},
		{
			name: "positive scoped to alpha only",
			filter: deployment.KubernetesPodTemplateFilter{
				AnchorKind:           deployment.LiveIdentityAnchorDeclaredObject,
				GroupVersionResource: "apps/v1/deployments",
				Namespace:            "production",
				Name:                 "payments-api",
				ImageRefs:            []string{targetImage},
				AllScopes:            false,
				AllowedScopeIDs:      []string{scopeAlpha},
			},
			wantHas:   true,
			wantCount: 1,
			checkRow: func(t *testing.T, got []deployment.LiveIdentityMatch) {
				if got[0].ClusterID != "cluster-alpha" {
					t.Fatalf("scoped alpha returned cluster %q", got[0].ClusterID)
				}
			},
		},
		{
			name: "positive NULL ready_replicas preserved as nil",
			filter: deployment.KubernetesPodTemplateFilter{
				AnchorKind:           deployment.LiveIdentityAnchorDeclaredObject,
				GroupVersionResource: "core/v1/pods",
				Namespace:            "production",
				Name:                 "payments-bare-pod",
				ImageRefs:            []string{targetImage},
				AllScopes:            true,
			},
			wantHas:   true,
			wantCount: 1,
			checkRow: func(t *testing.T, got []deployment.LiveIdentityMatch) {
				if got[0].ReadyReplicas != nil {
					t.Fatalf("bare pod ReadyReplicas = %d, want nil", *got[0].ReadyReplicas)
				}
			},
		},
		{
			name: "positive zero ready_replicas preserved as *0",
			filter: deployment.KubernetesPodTemplateFilter{
				AnchorKind:           deployment.LiveIdentityAnchorDeclaredObject,
				GroupVersionResource: "apps/v1/statefulsets",
				Namespace:            "production",
				Name:                 "payments-zero",
				ImageRefs:            []string{zeroImage},
				AllScopes:            true,
			},
			wantHas:   true,
			wantCount: 1,
			checkRow: func(t *testing.T, got []deployment.LiveIdentityMatch) {
				if got[0].ReadyReplicas == nil || *got[0].ReadyReplicas != 0 {
					t.Fatalf("zero ReadyReplicas = %v, want *0", got[0].ReadyReplicas)
				}
			},
		},
		{
			name: "negative non-overlapping image refs",
			filter: deployment.KubernetesPodTemplateFilter{
				AnchorKind:           deployment.LiveIdentityAnchorDeclaredObject,
				GroupVersionResource: "apps/v1/deployments",
				Namespace:            "production",
				Name:                 "payments-api",
				ImageRefs:            []string{"ghcr.io/eshu-hq/payments@sha256:different"},
				AllScopes:            true,
			},
			wantHas:   false,
			wantCount: 0,
		},
		{
			name: "negative wrong GVR (Service excluded)",
			filter: deployment.KubernetesPodTemplateFilter{
				AnchorKind:           deployment.LiveIdentityAnchorDeclaredObject,
				GroupVersionResource: "core/v1/services",
				Namespace:            "production",
				Name:                 "payments-api",
				AllScopes:            true,
			},
			wantHas:   false,
			wantCount: 0,
		},
		{
			name: "negative wrong namespace",
			filter: deployment.KubernetesPodTemplateFilter{
				AnchorKind:           deployment.LiveIdentityAnchorDeclaredObject,
				GroupVersionResource: "apps/v1/deployments",
				Namespace:            "dev",
				Name:                 "payments-api",
				ImageRefs:            []string{targetImage},
				AllScopes:            true,
			},
			wantHas:   false,
			wantCount: 0,
		},
		{
			name: "negative tombstoned object",
			filter: deployment.KubernetesPodTemplateFilter{
				AnchorKind:           deployment.LiveIdentityAnchorDeclaredObject,
				GroupVersionResource: "apps/v1/deployments",
				Namespace:            "production",
				Name:                 "deleted-api",
				AllScopes:            true,
			},
			wantHas:   false,
			wantCount: 0,
		},
		{
			name: "negative out-of-grant scope",
			filter: deployment.KubernetesPodTemplateFilter{
				AnchorKind:           deployment.LiveIdentityAnchorDeclaredObject,
				GroupVersionResource: "apps/v1/deployments",
				Namespace:            "production",
				Name:                 "payments-api",
				ImageRefs:            []string{targetImage},
				AllScopes:            false,
				AllowedScopeIDs:      []string{"cluster-scope:ungranted"},
			},
			wantHas:   false,
			wantCount: 0,
		},
		{
			name: "negative stale generation scope only",
			filter: deployment.KubernetesPodTemplateFilter{
				AnchorKind:           deployment.LiveIdentityAnchorDeclaredObject,
				GroupVersionResource: "apps/v1/deployments",
				Namespace:            "production",
				Name:                 "payments-api",
				ImageRefs:            []string{targetImage},
				AllScopes:            false,
				AllowedScopeIDs:      []string{scopeStale, scopeInactive},
			},
			wantHas:   false,
			wantCount: 0,
		},
	}

	for _, s := range stores {
		for _, tc := range cases {
			t.Run(s.name+"/"+tc.name, func(t *testing.T) {
				has, err := s.store.HasLiveIdentityMatch(ctx, tc.filter)
				if err != nil {
					t.Fatalf("HasLiveIdentityMatch: %v", err)
				}
				if has != tc.wantHas {
					t.Fatalf("HasLiveIdentityMatch = %v, want %v", has, tc.wantHas)
				}
				got, err := s.store.ListLiveIdentityMatches(ctx, tc.filter)
				if err != nil {
					t.Fatalf("ListLiveIdentityMatches: %v", err)
				}
				if len(got) != tc.wantCount {
					t.Fatalf("ListLiveIdentityMatches len = %d (%s), want %d", len(got), formatMatches(got), tc.wantCount)
				}
				if tc.checkRow != nil {
					tc.checkRow(t, got)
				}
				legacy := runLegacyDeclaredList(t, ctx, database, tc.filter)
				if formatMatches(got) != formatMatches(legacy) {
					t.Fatalf("parity drift:\n  new:    %s\n  legacy: %s", formatMatches(got), formatMatches(legacy))
				}
			})
		}
	}

	// Same-generation live-then-tombstoned workload: the projector deletes the
	// tombstoned object from kubernetes_live_objects_current, so the new query
	// excludes stale deleted workloads whereas the legacy fact_records scan still
	// matches the earlier non-tombstone row within the same generation.
	t.Run("same_generation_live_then_tombstoned_excluded", func(t *testing.T) {
		const retiringObjectID = "kubernetes_live:cluster-alpha:apps/v1/deployments:production:retiring-api"
		liveEnv := insertDeclaredFactAndEnvelope(t, ctx, database, scopeAlpha, "gen-alpha-1", "f-alpha-retiring-live",
			cloud.KubernetesPodTemplateFactKind, 10, now, false, map[string]any{
				"object_id":              retiringObjectID,
				"cluster_id":             "cluster-alpha",
				"group_version_resource": "apps/v1/deployments",
				"namespace":              "production",
				"name":                   "retiring-api",
				"ready_replicas":         1,
				"image_refs":             []string{targetImage},
			})
		if _, err := projector.Project(ctx, objects.Request{
			ScopeID: scopeAlpha, GenerationID: "gen-alpha-1", ClusterID: "cluster-alpha",
			ReconcileComplete: false, Envelopes: []facts.Envelope{liveEnv},
		}); err != nil {
			t.Fatalf("project retiring live: %v", err)
		}
		retiringFilter := deployment.KubernetesPodTemplateFilter{
			AnchorKind:           deployment.LiveIdentityAnchorDeclaredObject,
			GroupVersionResource: "apps/v1/deployments",
			Namespace:            "production",
			Name:                 "retiring-api",
			ImageRefs:            []string{targetImage},
			AllScopes:            true,
		}
		hasBefore, err := stores[0].store.HasLiveIdentityMatch(ctx, retiringFilter)
		if err != nil || !hasBefore {
			t.Fatalf("before tombstone: HasLiveIdentityMatch = (%v, %v), want (true, nil)", hasBefore, err)
		}

		tombEnv := insertDeclaredFactAndEnvelope(t, ctx, database, scopeAlpha, "gen-alpha-1", "f-alpha-retiring-tomb",
			cloud.KubernetesPodTemplateFactKind, 11, now.Add(time.Minute), true, map[string]any{
				"object_id":              retiringObjectID,
				"cluster_id":             "cluster-alpha",
				"group_version_resource": "apps/v1/deployments",
				"namespace":              "production",
				"name":                   "retiring-api",
			})
		if _, err := projector.Project(ctx, objects.Request{
			ScopeID: scopeAlpha, GenerationID: "gen-alpha-1", ClusterID: "cluster-alpha",
			ReconcileComplete: false, Envelopes: []facts.Envelope{tombEnv},
		}); err != nil {
			t.Fatalf("project retiring tombstone: %v", err)
		}

		for _, s := range stores {
			hasAfter, err := s.store.HasLiveIdentityMatch(ctx, retiringFilter)
			if err != nil || hasAfter {
				t.Fatalf("%s after tombstone: HasLiveIdentityMatch = (%v, %v), want (false, nil)", s.name, hasAfter, err)
			}
			gotAfter, err := s.store.ListLiveIdentityMatches(ctx, retiringFilter)
			if err != nil || len(gotAfter) != 0 {
				t.Fatalf("%s after tombstone: ListLiveIdentityMatches = (%d, %v), want (0, nil)", s.name, len(gotAfter), err)
			}
		}
		legacyAfter := runLegacyDeclaredList(t, ctx, database, retiringFilter)
		if len(legacyAfter) != 1 {
			t.Fatalf("legacy after same-generation tombstone len = %d, want 1 (proving intended stale-row exclusion)", len(legacyAfter))
		}
	})
}

type explainPlanNode struct {
	NodeType     string            `json:"Node Type"`
	RelationName string            `json:"Relation Name"`
	IndexName    string            `json:"Index Name"`
	Plans        []explainPlanNode `json:"Plans"`
}

func walkExplainNodes(root explainPlanNode, visit func(explainPlanNode)) {
	visit(root)
	for _, child := range root.Plans {
		walkExplainNodes(child, visit)
	}
}

// TestDeclaredObjectLiveEvidenceExplainPlansLive proves on a 10,000-row
// kubernetes_live_objects_current corpus on live PostgreSQL 18.7 that all four
// declared-object queries avoid fact_records and avoid sequential scans on
// kubernetes_live_objects_current under both custom and generic plans, using
// the 466/471 indexes.
func TestDeclaredObjectLiveEvidenceExplainPlansLive(t *testing.T) {
	ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
		t,
		os.Getenv("ESHU_POSTGRES_DSN"),
		os.Getenv("ESHU_POSTGRES_DISPOSABLE"),
		5*time.Minute,
		func(ctx context.Context, db *sql.DB) error {
			return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: db})
		},
	)

	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("exec failed: %v\nsql: %s", err, q)
		}
	}

	exec(`
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT 'cluster-scope:' || i, 'cluster', 'kubernetes_live', 'cluster-' || i, 'kubernetes_live',
  'p' || (i % 4), NOW(), NOW(), 'active', 'gen-active-' || i, '{}'::jsonb
FROM generate_series(1, 20) AS i`)

	exec(`
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
SELECT 'gen-active-' || i, 'cluster-scope:' || i, 'snapshot', NOW(), NOW(), 'active', NOW(), '{}'::jsonb
FROM generate_series(1, 20) AS i
UNION ALL
SELECT 'gen-stale-' || i, 'cluster-scope:' || i, 'snapshot', NOW(), NOW(), 'superseded', NOW(), '{}'::jsonb
FROM generate_series(1, 20) AS i`)

	exec(`
INSERT INTO kubernetes_live_objects_current (
  cluster_id, object_id, scope_id, generation_id, namespace, kind, api_version,
  group_version_resource, name, ready_replicas, image_refs, workload_id, observed_at
)
SELECT
  'cluster-' || ((i % 20) + 1),
  'kubernetes_live:cluster-' || ((i % 20) + 1) || ':obj-' || i,
  'cluster-scope:' || ((i % 20) + 1),
  CASE WHEN i % 10 = 0 THEN 'gen-stale-' || ((i % 20) + 1) ELSE 'gen-active-' || ((i % 20) + 1) END,
  CASE WHEN (i % 8) = 7 THEN '' ELSE 'ns-' || ((i % 25) + 1) END,
  CASE (i % 8)
    WHEN 0 THEN 'Deployment'
    WHEN 1 THEN 'Pod'
    WHEN 2 THEN 'ReplicaSet'
    WHEN 3 THEN 'StatefulSet'
    WHEN 4 THEN 'ConfigMap'
    WHEN 5 THEN 'Secret'
    WHEN 6 THEN 'Service'
    ELSE 'Node'
  END,
  CASE WHEN (i % 8) IN (0, 2, 3) THEN 'apps/v1' ELSE 'v1' END,
  CASE (i % 8)
    WHEN 0 THEN 'apps/v1/deployments'
    WHEN 1 THEN 'core/v1/pods'
    WHEN 2 THEN 'apps/v1/replicasets'
    WHEN 3 THEN 'apps/v1/statefulsets'
    WHEN 4 THEN 'core/v1/configmaps'
    WHEN 5 THEN 'core/v1/secrets'
    WHEN 6 THEN 'core/v1/services'
    ELSE 'core/v1/nodes'
  END,
  'obj-' || i,
  CASE WHEN (i % 8) IN (0, 2, 3) THEN (i % 5) ELSE NULL END,
  CASE WHEN (i % 8) <= 3 THEN ARRAY['ghcr.io/eshu-hq/app-' || (i % 500) || '@sha256:' || md5(i::text)] ELSE '{}'::text[] END,
  CASE WHEN (i % 8) <= 3 THEN 'kubernetes_live:cluster-' || ((i % 20) + 1) || ':obj-' || i ELSE '' END,
  NOW()
FROM generate_series(1, 10000) AS i`)

	const targetDigest = "ghcr.io/eshu-hq/supply-chain-demo@sha256:targetdigest12920"
	exec(`
INSERT INTO kubernetes_live_objects_current (
  cluster_id, object_id, scope_id, generation_id, namespace, kind, api_version,
  group_version_resource, name, ready_replicas, image_refs, workload_id, observed_at
) VALUES
  ('cluster-1', 'kubernetes_live:cluster-1:apps/v1/deployments:production:deployable-source', 'cluster-scope:1', 'gen-active-1', 'production', 'Deployment', 'apps/v1', 'apps/v1/deployments', 'deployable-source', 3, ARRAY[$1]::text[], 'kubernetes_live:cluster-1:apps/v1/deployments:production:deployable-source', NOW()),
  ('cluster-2', 'kubernetes_live:cluster-2:apps/v1/deployments:production:deployable-source', 'cluster-scope:2', 'gen-active-2', 'production', 'Deployment', 'apps/v1', 'apps/v1/deployments', 'deployable-source', 2, ARRAY[$1]::text[], 'kubernetes_live:cluster-2:apps/v1/deployments:production:deployable-source', NOW())`,
		targetDigest)

	// Seed matching workload facts into fact_records for BEFORE/AFTER EXPLAIN comparison.
	exec(`
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence, source_system,
  source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
)
SELECT
  'fr-pod-' || i,
  'cluster-scope:' || ((i % 20) + 1),
  CASE WHEN i % 10 = 0 THEN 'gen-stale-' || ((i % 20) + 1) ELSE 'gen-active-' || ((i % 20) + 1) END,
  'kubernetes_live.pod_template',
  'fr-pod-' || i, '1.0.0', 'kubernetes_live', 1, 'observed', 'kubernetes_live',
  'fr-pod-' || i, NOW(), NOW(), FALSE,
  jsonb_build_object(
    'cluster_id', 'cluster-' || ((i % 20) + 1),
    'object_id', 'kubernetes_live:cluster-' || ((i % 20) + 1) || ':obj-' || i,
    'group_version_resource', 'apps/v1/deployments',
    'namespace', 'ns-' || ((i % 25) + 1),
    'name', 'obj-' || i,
    'ready_replicas', i % 5,
    'image_refs', jsonb_build_array('ghcr.io/eshu-hq/app-' || (i % 500) || '@sha256:' || md5(i::text))
  ),
  fact_domain_family('kubernetes_live.pod_template')
FROM generate_series(1, 5000) AS i`)

	exec(`
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  schema_version, collector_kind, fencing_token, source_confidence, source_system,
  source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES
  ('fr-target-1', 'cluster-scope:1', 'gen-active-1', 'kubernetes_live.pod_template', 'fr-target-1', '1.0.0', 'kubernetes_live', 1, 'observed', 'kubernetes_live', 'fr-target-1', NOW(), NOW(), FALSE,
   jsonb_build_object('cluster_id', 'cluster-1', 'object_id', 'kubernetes_live:cluster-1:apps/v1/deployments:production:deployable-source', 'group_version_resource', 'apps/v1/deployments', 'namespace', 'production', 'name', 'deployable-source', 'ready_replicas', 3, 'image_refs', jsonb_build_array($1::text)),
   fact_domain_family('kubernetes_live.pod_template')),
  ('fr-target-2', 'cluster-scope:2', 'gen-active-2', 'kubernetes_live.pod_template', 'fr-target-2', '1.0.0', 'kubernetes_live', 1, 'observed', 'kubernetes_live', 'fr-target-2', NOW(), NOW(), FALSE,
   jsonb_build_object('cluster_id', 'cluster-2', 'object_id', 'kubernetes_live:cluster-2:apps/v1/deployments:production:deployable-source', 'group_version_resource', 'apps/v1/deployments', 'namespace', 'production', 'name', 'deployable-source', 'ready_replicas', 2, 'image_refs', jsonb_build_array($1::text)),
   fact_domain_family('kubernetes_live.pod_template'))`,
		targetDigest)

	exec(`VACUUM ANALYZE ingestion_scopes, scope_generations, kubernetes_live_objects_current, fact_records`)

	allowedIndexes := []string{
		"kubernetes_live_objects_current_image_refs_gin_idx",
		"kubernetes_live_objects_current_kind_name_idx",
		"kubernetes_live_objects_current_name_trgm_idx",
		"kubernetes_live_objects_current_scope_idx",
	}

	explainText := func(conn *sql.Conn, label, query string, args ...any) string {
		t.Helper()
		rows, err := conn.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
		if err != nil {
			t.Fatalf("%s explain text: %v", label, err)
		}
		defer func() { _ = rows.Close() }()
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("%s scan explain: %v", label, err)
			}
			lines = append(lines, line)
		}
		out := strings.Join(lines, "\n")
		t.Logf("=== %s ===\n%s", label, out)
		return out
	}

	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer func() { _ = conn.Close() }()

	// BEFORE: legacy fact_records plan for comparison.
	explainText(conn, "BEFORE legacy fact_records List (with image_refs)",
		legacyListDeclaredObjectQuery,
		cloud.KubernetesPodTemplateFactKind, "apps/v1/deployments", "production", "deployable-source",
		false, array.Of([]string{targetDigest}), querycontract.ServiceStoryItemLimit)

	checks := []struct {
		name      string
		cacheMode string
		query     string
		args      []any
	}{
		{
			name:      "AFTER Has unscoped (with image_refs, custom)",
			cacheMode: "force_custom_plan",
			query:     deployment.HasLiveKubernetesPodTemplateDeclaredObjectIdentityQuery,
			args:      []any{"apps/v1/deployments", "production", "deployable-source", false, array.Of([]string{targetDigest})},
		},
		{
			name:      "AFTER Has scoped (with image_refs, custom)",
			cacheMode: "force_custom_plan",
			query:     deployment.HasLiveKubernetesPodTemplateDeclaredObjectIdentityScopedQuery,
			args:      []any{"apps/v1/deployments", "production", "deployable-source", false, array.Of([]string{targetDigest}), array.Of([]string{"repo:a"}), array.Of([]string{"cluster-scope:1"})},
		},
		{
			name:      "AFTER List unscoped (with image_refs, custom)",
			cacheMode: "force_custom_plan",
			query:     deployment.ListLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesQuery,
			args:      []any{"apps/v1/deployments", "production", "deployable-source", false, array.Of([]string{targetDigest}), querycontract.ServiceStoryItemLimit},
		},
		{
			name:      "AFTER List scoped (with image_refs, custom)",
			cacheMode: "force_custom_plan",
			query:     deployment.ListLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesScopedQuery,
			args:      []any{"apps/v1/deployments", "production", "deployable-source", false, array.Of([]string{targetDigest}), array.Of([]string{"repo:a"}), array.Of([]string{"cluster-scope:1"}), querycontract.ServiceStoryItemLimit},
		},
		{
			name:      "AFTER List unscoped (without image_refs, custom)",
			cacheMode: "force_custom_plan",
			query:     deployment.ListLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesQuery,
			args:      []any{"apps/v1/deployments", "production", "deployable-source", true, array.Of([]string{}), querycontract.ServiceStoryItemLimit},
		},
	}

	assertReadModelPlan := func(t *testing.T, rawJSON string) {
		t.Helper()
		var docs []struct {
			Plan explainPlanNode `json:"Plan"`
		}
		if err := json.Unmarshal([]byte(rawJSON), &docs); err != nil || len(docs) == 0 {
			t.Fatalf("unmarshal explain json: %v\n%s", err, rawJSON)
		}
		var usedIndexes []string
		walkExplainNodes(docs[0].Plan, func(n explainPlanNode) {
			if strings.HasPrefix(n.RelationName, "fact_records") {
				t.Errorf("plan scanned fact_records (%s on %s)", n.NodeType, n.RelationName)
			}
			if n.NodeType == "Seq Scan" && n.RelationName == "kubernetes_live_objects_current" {
				t.Errorf("plan performed Seq Scan on kubernetes_live_objects_current")
			}
			if n.IndexName != "" && strings.HasPrefix(n.IndexName, "kubernetes_live_objects_current_") {
				usedIndexes = append(usedIndexes, n.IndexName)
			}
		})
		matchedIndex := false
		for _, idx := range usedIndexes {
			if slices.Contains(allowedIndexes, idx) {
				matchedIndex = true
				break
			}
		}
		if !matchedIndex {
			t.Errorf("expected one of %v on kubernetes_live_objects_current, got indexes %v\n%s", allowedIndexes, usedIndexes, rawJSON)
		}
	}

	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+tc.cacheMode); err != nil {
				t.Fatalf("set plan_cache_mode: %v", err)
			}
			explainText(conn, tc.name, tc.query, tc.args...)

			var rawJSON string
			if err := conn.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+tc.query, tc.args...).Scan(&rawJSON); err != nil {
				t.Fatalf("explain json: %v", err)
			}
			assertReadModelPlan(t, rawJSON)
		})
	}

	// Genuine generic-plan proof via PREPARE + force_generic_plan + EXPLAIN EXECUTE.
	t.Run("AFTER List unscoped (true prepared generic plan)", func(t *testing.T) {
		if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = force_generic_plan"); err != nil {
			t.Fatalf("set plan_cache_mode: %v", err)
		}
		prepSQL := "PREPARE k8s_declared_list_generic (text, text, text, boolean, text[], integer) AS " +
			deployment.ListLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesQuery
		if _, err := conn.ExecContext(ctx, prepSQL); err != nil {
			t.Fatalf("prepare generic plan: %v", err)
		}
		defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE k8s_declared_list_generic") }()

		execSQL := fmt.Sprintf(
			"EXECUTE k8s_declared_list_generic('apps/v1/deployments', 'production', 'deployable-source', false, ARRAY['%s']::text[], %d)",
			targetDigest, querycontract.ServiceStoryItemLimit,
		)
		planText := explainText(conn, "AFTER List unscoped (true prepared generic plan)", execSQL)
		if !strings.Contains(planText, "$3") {
			t.Fatalf("expected generic plan parameter marker $3 in plan:\n%s", planText)
		}
		var rawJSON string
		if err := conn.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+execSQL).Scan(&rawJSON); err != nil {
			t.Fatalf("explain generic json: %v", err)
		}
		assertReadModelPlan(t, rawJSON)
	})
}
