// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/testutil"

	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
)

// TestKubernetesPodTemplateDeclaredObjectQueryUsesActiveFactReadModel proves
// the declared-object SQL variant reads projected kubernetes_live.pod_template
// rows from kubernetes_live_objects_current (#12920) with the same
// ACTIVE-generation join as the ArgoCD tracking-id sibling, workload_id <> ”
// isolation, group_version_resource/namespace/name equality (#5639), and the
// optional image_refs text[] overlap predicate.
func TestKubernetesPodTemplateDeclaredObjectQueryUsesActiveFactReadModel(t *testing.T) {
	t.Parallel()

	query := deployment.HasLiveKubernetesPodTemplateDeclaredObjectIdentityQuery

	for _, want := range []string{
		"FROM kubernetes_live_objects_current AS obj",
		"scope.active_generation_id = obj.generation_id",
		"generation.generation_id = obj.generation_id",
		"generation.status = 'active'",
		"obj.workload_id <> ''",
		"obj.group_version_resource = $1",
		"obj.namespace = $2",
		"obj.name = $3",
		"($4 OR obj.image_refs && $5::text[])",
		"LIMIT 1",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("deployment.HasLiveKubernetesPodTemplateDeclaredObjectIdentityQuery missing %q:\n%s", want, query)
		}
	}
	// The declared-object query must never scan fact_records or anchor on the
	// ArgoCD annotation predicate.
	for _, forbidden := range []string{"fact_records", "annotations"} {
		if strings.Contains(query, forbidden) {
			t.Fatalf("deployment.HasLiveKubernetesPodTemplateDeclaredObjectIdentityQuery must not reference %q", forbidden)
		}
	}
}

// TestKubernetesPodTemplateDeclaredObjectScopedQueryCarriesAccessPredicate
// proves the scoped variant adds the #5167 access-scoping predicate.
func TestKubernetesPodTemplateDeclaredObjectScopedQueryCarriesAccessPredicate(t *testing.T) {
	t.Parallel()

	if !strings.Contains(deployment.HasLiveKubernetesPodTemplateDeclaredObjectIdentityScopedQuery, "obj.scope_id = ANY($6) OR obj.scope_id = ANY($7)") {
		t.Fatalf("deployment.HasLiveKubernetesPodTemplateDeclaredObjectIdentityScopedQuery missing #5167 access-scoping predicate:\n%s", deployment.HasLiveKubernetesPodTemplateDeclaredObjectIdentityScopedQuery)
	}
}

// TestListLiveDeclaredObjectIdentityMatchesQueryShape mirrors
// TestListLiveIdentityMatchesQueriesUseSelectColumnsShape for the
// declared-object variant.
func TestListLiveDeclaredObjectIdentityMatchesQueryShape(t *testing.T) {
	t.Parallel()

	query := deployment.ListLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesQuery

	for _, want := range []string{
		"FROM kubernetes_live_objects_current AS obj",
		"generation.status = 'active'",
		"obj.workload_id <> ''",
		"obj.group_version_resource = $1",
		"obj.namespace = $2",
		"obj.name = $3",
		"($4 OR obj.image_refs && $5::text[])",
		"obj.cluster_id AS cluster_id",
		"obj.object_id AS object_id",
		"obj.group_version_resource AS group_version_resource",
		"obj.ready_replicas AS ready_replicas",
		"ORDER BY obj.object_id",
		"LIMIT $6",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("deployment.ListLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesQuery missing %q:\n%s", want, query)
		}
	}
	if strings.Contains(query, "fact_records") {
		t.Fatal("deployment.ListLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesQuery must not scan fact_records")
	}
	if strings.Contains(query, "LIMIT 1") {
		t.Fatal("deployment.ListLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesQuery must not reuse the existence-check LIMIT 1")
	}
}

// TestListLiveDeclaredObjectIdentityMatchesScopedQueryShape mirrors the
// scoped ArgoCD sibling: the scope predicate is added and LIMIT shifts to
// make room for the two scope-id array parameters.
func TestListLiveDeclaredObjectIdentityMatchesScopedQueryShape(t *testing.T) {
	t.Parallel()

	query := deployment.ListLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesScopedQuery

	for _, want := range []string{
		"obj.scope_id = ANY($6) OR obj.scope_id = ANY($7)",
		"LIMIT $8",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("deployment.ListLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesScopedQuery missing %q:\n%s", want, query)
		}
	}
}

// TestKubernetesPodTemplateFilterHasScopeDeclaredObjectRequiresAllThreeFields
// proves the declared-object anchor is unbounded (rejected before any query)
// unless GroupVersionResource, Namespace, AND Name are all non-empty --
// matching the ArgoCD tracking-id sibling's "reject before query" discipline.
func TestKubernetesPodTemplateFilterHasScopeDeclaredObjectRequiresAllThreeFields(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		filter deployment.KubernetesPodTemplateFilter
		want   bool
	}{
		{
			name: "all three present",
			filter: deployment.KubernetesPodTemplateFilter{
				AnchorKind: deployment.LiveIdentityAnchorDeclaredObject, GroupVersionResource: "apps/v1/deployments", Namespace: "ns", Name: "workload-a",
			},
			want: true,
		},
		{
			name:   "missing group_version_resource",
			filter: deployment.KubernetesPodTemplateFilter{AnchorKind: deployment.LiveIdentityAnchorDeclaredObject, Namespace: "ns", Name: "workload-a"},
			want:   false,
		},
		{
			name:   "missing namespace",
			filter: deployment.KubernetesPodTemplateFilter{AnchorKind: deployment.LiveIdentityAnchorDeclaredObject, GroupVersionResource: "apps/v1/deployments", Name: "workload-a"},
			want:   false,
		},
		{
			name:   "missing name",
			filter: deployment.KubernetesPodTemplateFilter{AnchorKind: deployment.LiveIdentityAnchorDeclaredObject, GroupVersionResource: "apps/v1/deployments", Namespace: "ns"},
			want:   false,
		},
	}
	for _, tc := range cases {
		if got := tc.filter.HasScope(); got != tc.want {
			t.Errorf("%s: HasScope() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestKubernetesPodTemplateFilterRejectsUnboundedDeclaredObjectScope proves
// HasLiveIdentityMatch rejects an unbounded declared-object filter before
// issuing a query, mirroring TestKubernetesPodTemplateFilterRejectsUnboundedScope.
func TestKubernetesPodTemplateFilterRejectsUnboundedDeclaredObjectScope(t *testing.T) {
	t.Parallel()

	store := deployment.PostgresKubernetesPodTemplateStore{DB: failingKubernetesPodTemplateQueryer{t: t}}
	_, err := store.HasLiveIdentityMatch(context.Background(), deployment.KubernetesPodTemplateFilter{
		AnchorKind: deployment.LiveIdentityAnchorDeclaredObject,
		AllScopes:  true,
	})
	if err == nil {
		t.Fatal("HasLiveIdentityMatch() error = nil, want non-nil for unbounded declared-object scope")
	}
	if want := "required"; !strings.Contains(err.Error(), want) {
		t.Fatalf("HasLiveIdentityMatch() error = %q, want it to contain %q", err.Error(), want)
	}
}

// TestKubernetesPodTemplateDeclaredObjectScopedEmptyGrantReturnsNoMatchWithoutQuery
// mirrors the #5167 defense-in-depth short-circuit for the declared-object
// anchor.
func TestKubernetesPodTemplateDeclaredObjectScopedEmptyGrantReturnsNoMatchWithoutQuery(t *testing.T) {
	t.Parallel()

	store := deployment.PostgresKubernetesPodTemplateStore{DB: failingKubernetesPodTemplateQueryer{t: t}}
	matched, err := store.HasLiveIdentityMatch(context.Background(), deployment.KubernetesPodTemplateFilter{
		AnchorKind:           deployment.LiveIdentityAnchorDeclaredObject,
		GroupVersionResource: "apps/v1/deployments",
		Namespace:            "ns",
		Name:                 "workload-a",
		AllScopes:            false, // scoped, but no grants below
	})
	if err != nil {
		t.Fatalf("HasLiveIdentityMatch() error = %v, want nil", err)
	}
	if matched {
		t.Fatal("HasLiveIdentityMatch() = true, want false for scoped caller with no grants")
	}
}

// TestKubernetesPodTemplateHasLiveIdentityMatchDeclaredObjectScopedGrantHitsRealStore
// proves the declared-object anchor dispatches to a real *sql.DB with the
// declared-object predicate and access-scoping args bound.
func TestKubernetesPodTemplateHasLiveIdentityMatchDeclaredObjectScopedGrantHitsRealStore(t *testing.T) {
	t.Parallel()

	db, recorder := testutil.OpenScopeQueryerTestDB(t, []string{"?column?"}, [][]driver.Value{{int64(1)}})
	store := NewPostgresKubernetesPodTemplateStore(db)

	matched, err := store.HasLiveIdentityMatch(context.Background(), deployment.KubernetesPodTemplateFilter{
		AnchorKind:           deployment.LiveIdentityAnchorDeclaredObject,
		GroupVersionResource: "apps/v1/deployments",
		Namespace:            "production",
		Name:                 "deployable-source",
		ImageRefs:            []string{"ghcr.io/eshu-hq/supply-chain-demo@sha256:shared"},
		AllScopes:            false,
		AllowedRepositoryIDs: []string{"repo-tenant-a"},
		AllowedScopeIDs:      []string{"cluster-scope:tenant-a"},
	})
	if err != nil {
		t.Fatalf("HasLiveIdentityMatch() error = %v, want nil", err)
	}
	if !matched {
		t.Fatal("HasLiveIdentityMatch() = false, want true (fake driver returned one row)")
	}
	if got, want := recorder.Calls(), 1; got != want {
		t.Fatalf("queryer received %d queries, want exactly %d", got, want)
	}
	if !strings.Contains(recorder.Queries()[0], "obj.group_version_resource = $1") {
		t.Fatalf("dispatched query missing declared-object predicate:\n%s", recorder.Queries()[0])
	}
	if !strings.Contains(recorder.Queries()[0], "obj.scope_id = ANY($6) OR obj.scope_id = ANY($7)") {
		t.Fatalf("dispatched query missing #5167 access-scoping predicate:\n%s", recorder.Queries()[0])
	}
}

// TestKubernetesPodTemplateHasLiveIdentityMatchDeclaredObjectNoMatch proves
// the negative case for the declared-object anchor.
func TestKubernetesPodTemplateHasLiveIdentityMatchDeclaredObjectNoMatch(t *testing.T) {
	t.Parallel()

	db, _ := testutil.OpenScopeQueryerTestDB(t, []string{"?column?"}, nil)
	store := NewPostgresKubernetesPodTemplateStore(db)

	matched, err := store.HasLiveIdentityMatch(context.Background(), deployment.KubernetesPodTemplateFilter{
		AnchorKind:           deployment.LiveIdentityAnchorDeclaredObject,
		GroupVersionResource: "apps/v1/deployments",
		Namespace:            "production",
		Name:                 "deployable-source",
		AllScopes:            true,
	})
	if err != nil {
		t.Fatalf("HasLiveIdentityMatch() error = %v, want nil", err)
	}
	if matched {
		t.Fatal("HasLiveIdentityMatch() = true, want false when the driver returns no rows")
	}
}

// TestListLiveIdentityMatchesDeclaredObjectRejectsUnboundedScope mirrors the
// ArgoCD sibling for ListLiveIdentityMatches.
func TestListLiveIdentityMatchesDeclaredObjectRejectsUnboundedScope(t *testing.T) {
	t.Parallel()

	store := deployment.PostgresKubernetesPodTemplateStore{DB: failingKubernetesPodTemplateQueryer{t: t}}
	_, err := store.ListLiveIdentityMatches(context.Background(), deployment.KubernetesPodTemplateFilter{
		AnchorKind: deployment.LiveIdentityAnchorDeclaredObject,
		AllScopes:  true,
	})
	if err == nil {
		t.Fatal("ListLiveIdentityMatches() error = nil, want non-nil for unbounded declared-object scope")
	}
	if want := "required"; !strings.Contains(err.Error(), want) {
		t.Fatalf("ListLiveIdentityMatches() error = %q, want it to contain %q", err.Error(), want)
	}
}

// TestListLiveIdentityMatchesDeclaredObjectReturnsRows proves the positive
// case for the row-returning declared-object variant.
func TestListLiveIdentityMatchesDeclaredObjectReturnsRows(t *testing.T) {
	t.Parallel()

	db, recorder := testutil.OpenScopeQueryerTestDB(t, listLiveIdentityMatchesColumns, [][]driver.Value{
		{"supply-chain-demo", "kubernetes_live:supply-chain-demo:apps/v1/deployments:production:deployable-source", "apps/v1/deployments", int64(3)},
	})
	store := NewPostgresKubernetesPodTemplateStore(db)

	matches, err := store.ListLiveIdentityMatches(context.Background(), deployment.KubernetesPodTemplateFilter{
		AnchorKind:           deployment.LiveIdentityAnchorDeclaredObject,
		GroupVersionResource: "apps/v1/deployments",
		Namespace:            "production",
		Name:                 "deployable-source",
		ImageRefs:            []string{"ghcr.io/eshu-hq/supply-chain-demo@sha256:shared"},
		AllScopes:            true,
	})
	if err != nil {
		t.Fatalf("ListLiveIdentityMatches() error = %v, want nil", err)
	}
	if len(matches) != 1 {
		t.Fatalf("ListLiveIdentityMatches() = %d matches, want 1", len(matches))
	}
	if matches[0].ReadyReplicas == nil || *matches[0].ReadyReplicas != 3 {
		t.Fatalf("matches[0].ReadyReplicas = %v, want *3", matches[0].ReadyReplicas)
	}
	if got, want := recorder.Calls(), 1; got != want {
		t.Fatalf("queryer received %d queries, want exactly %d", got, want)
	}
}

// declaredObjectQueryerSpy fails the test if the query text is not the
// declared-object variant -- proves HasLiveIdentityMatch/ListLiveIdentityMatches
// actually dispatch on filter.AnchorKind rather than always issuing the
// ArgoCD tracking-id query text.
type declaredObjectQueryerSpy struct {
	t       *testing.T
	columns []string
	rows    [][]driver.Value
}

func (q declaredObjectQueryerSpy) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	q.t.Helper()
	if strings.Contains(query, "annotations") {
		q.t.Fatalf("declared-object filter dispatched the ArgoCD annotation query instead:\n%s", query)
	}
	db, _ := testutil.OpenScopeQueryerTestDB(q.t, q.columns, q.rows)
	return db.QueryContext(ctx, query, args...)
}

func TestKubernetesPodTemplateHasLiveIdentityMatchDispatchesOnAnchorKind(t *testing.T) {
	t.Parallel()

	store := deployment.PostgresKubernetesPodTemplateStore{DB: declaredObjectQueryerSpy{t: t, columns: []string{"?column?"}, rows: [][]driver.Value{{int64(1)}}}}
	matched, err := store.HasLiveIdentityMatch(context.Background(), deployment.KubernetesPodTemplateFilter{
		AnchorKind:           deployment.LiveIdentityAnchorDeclaredObject,
		GroupVersionResource: "apps/v1/deployments",
		Namespace:            "production",
		Name:                 "deployable-source",
		AllScopes:            true,
	})
	if err != nil {
		t.Fatalf("HasLiveIdentityMatch() error = %v, want nil", err)
	}
	if !matched {
		t.Fatal("HasLiveIdentityMatch() = false, want true")
	}
}
