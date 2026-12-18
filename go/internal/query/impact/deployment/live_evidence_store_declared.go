// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deployment

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// hasLiveKubernetesPodTemplateDeclaredObjectIdentityQuery is the
// declared-object anchor sibling of hasLiveKubernetesPodTemplateIdentityQuery
// (#5639, #12920): it reads projected kubernetes_live.pod_template rows from
// the indexed kubernetes_live_objects_current read model (migration 466)
// instead of raw fact_records, preserving the same ACTIVE-generation join on
// ingestion_scopes and scope_generations. buildPodTemplate is the only
// kubernetes/objects builder that sets workload_id (to object_id), so
// obj.workload_id <> ” restricts matches exclusively to pod_template rows.
// $1/$2/$3 anchor on group_version_resource, namespace, and name; $4/$5 apply
// the optional image-ref intersection via text[] overlap (&&).
const hasLiveKubernetesPodTemplateDeclaredObjectIdentityQuery = HasLiveKubernetesPodTemplateDeclaredObjectIdentityQuery

// HasLiveKubernetesPodTemplateDeclaredObjectIdentityQuery is the same query string, exported because staying query tests and
// the impact/ declared-evidence tests pin the SQL text; the home stays this
// package. See #6060.
const HasLiveKubernetesPodTemplateDeclaredObjectIdentityQuery = `
SELECT 1
FROM kubernetes_live_objects_current AS obj
JOIN ingestion_scopes AS scope
  ON scope.scope_id = obj.scope_id
 AND scope.active_generation_id = obj.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = obj.scope_id
 AND generation.generation_id = obj.generation_id
WHERE generation.status = 'active'
  AND obj.workload_id <> ''
  AND obj.group_version_resource = $1
  AND obj.namespace = $2
  AND obj.name = $3
  AND ($4 OR obj.image_refs && $5::text[])
LIMIT 1
`

// hasLiveKubernetesPodTemplateDeclaredObjectIdentityScopedQuery is
// hasLiveKubernetesPodTemplateDeclaredObjectIdentityQuery with the additional
// #5167 access-scoping predicate, mirroring
// hasLiveKubernetesPodTemplateIdentityScopedQuery. Bound only when
// filter.AllScopes is false.
const hasLiveKubernetesPodTemplateDeclaredObjectIdentityScopedQuery = HasLiveKubernetesPodTemplateDeclaredObjectIdentityScopedQuery

// HasLiveKubernetesPodTemplateDeclaredObjectIdentityScopedQuery is the same query string, exported because staying query tests and
// the impact/ declared-evidence tests pin the SQL text; the home stays this
// package. See #6060.
const HasLiveKubernetesPodTemplateDeclaredObjectIdentityScopedQuery = `
SELECT 1
FROM kubernetes_live_objects_current AS obj
JOIN ingestion_scopes AS scope
  ON scope.scope_id = obj.scope_id
 AND scope.active_generation_id = obj.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = obj.scope_id
 AND generation.generation_id = obj.generation_id
WHERE generation.status = 'active'
  AND obj.workload_id <> ''
  AND obj.group_version_resource = $1
  AND obj.namespace = $2
  AND obj.name = $3
  AND ($4 OR obj.image_refs && $5::text[])
  AND (obj.scope_id = ANY($6) OR obj.scope_id = ANY($7))
LIMIT 1
`

// listLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesQuery is the
// SELECT-columns declared-object sibling of
// listLiveKubernetesPodTemplateIdentityMatchesQuery (#5639, #12920): the
// identical ACTIVE-generation join, workload_id <> ” pod_template filter,
// declared-object equality, and image-refs overlap against
// kubernetes_live_objects_current, selecting the same four columns
// scanLiveIdentityMatchRows decodes (ready_replicas stays nullable INTEGER so
// NULL is preserved as nil). LIMIT is bound as a parameter ($6) rather than a
// literal, matching the ArgoCD variant's convention.
const listLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesQuery = ListLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesQuery

// ListLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesQuery is the same query string, exported because staying query tests and
// the impact/ declared-evidence tests pin the SQL text; the home stays this
// package. See #6060.
const ListLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesQuery = `
SELECT
  obj.cluster_id AS cluster_id,
  obj.object_id AS object_id,
  obj.group_version_resource AS group_version_resource,
  obj.ready_replicas AS ready_replicas
FROM kubernetes_live_objects_current AS obj
JOIN ingestion_scopes AS scope
  ON scope.scope_id = obj.scope_id
 AND scope.active_generation_id = obj.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = obj.scope_id
 AND generation.generation_id = obj.generation_id
WHERE generation.status = 'active'
  AND obj.workload_id <> ''
  AND obj.group_version_resource = $1
  AND obj.namespace = $2
  AND obj.name = $3
  AND ($4 OR obj.image_refs && $5::text[])
ORDER BY obj.object_id
LIMIT $6
`

// listLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesScopedQuery is
// listLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesQuery with the
// additional #5167 access-scoping predicate. Bound only when
// filter.AllScopes is false; the LIMIT parameter shifts to $8 to make room
// for the two scope-id array parameters ($6, $7).
const listLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesScopedQuery = ListLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesScopedQuery

// ListLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesScopedQuery is the same query string, exported because staying query tests and
// the impact/ declared-evidence tests pin the SQL text; the home stays this
// package. See #6060.
const ListLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesScopedQuery = `
SELECT
  obj.cluster_id AS cluster_id,
  obj.object_id AS object_id,
  obj.group_version_resource AS group_version_resource,
  obj.ready_replicas AS ready_replicas
FROM kubernetes_live_objects_current AS obj
JOIN ingestion_scopes AS scope
  ON scope.scope_id = obj.scope_id
 AND scope.active_generation_id = obj.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = obj.scope_id
 AND generation.generation_id = obj.generation_id
WHERE generation.status = 'active'
  AND obj.workload_id <> ''
  AND obj.group_version_resource = $1
  AND obj.namespace = $2
  AND obj.name = $3
  AND ($4 OR obj.image_refs && $5::text[])
  AND (obj.scope_id = ANY($6) OR obj.scope_id = ANY($7))
ORDER BY obj.object_id
LIMIT $8
`

// hasLiveDeclaredObjectIdentityMatch is the declared-object anchor half of
// HasLiveIdentityMatch (#5639). The caller (HasLiveIdentityMatch) has already
// validated filter.hasScope() and the #5167 scoped-empty-grant short-circuit,
// so this method only builds and dispatches the declared-object query.
func (s PostgresKubernetesPodTemplateStore) hasLiveDeclaredObjectIdentityMatch(
	ctx context.Context,
	filter KubernetesPodTemplateFilter,
) (bool, error) {
	query := hasLiveKubernetesPodTemplateDeclaredObjectIdentityQuery
	args := []any{
		filter.GroupVersionResource,
		filter.Namespace,
		filter.Name,
		len(filter.ImageRefs) == 0,
		array.Of(filter.ImageRefs),
	}
	if !filter.AllScopes {
		query = hasLiveKubernetesPodTemplateDeclaredObjectIdentityScopedQuery
		args = append(args, array.Of(filter.AllowedRepositoryIDs), array.Of(filter.AllowedScopeIDs))
	}
	return queryLiveIdentityMatchExists(ctx, s.queryer(), query, args)
}

// listLiveDeclaredObjectIdentityMatches is the declared-object anchor half of
// ListLiveIdentityMatches (#5639). The caller has already validated
// filter.hasScope() and the #5167 scoped-empty-grant short-circuit.
func (s PostgresKubernetesPodTemplateStore) listLiveDeclaredObjectIdentityMatches(
	ctx context.Context,
	filter KubernetesPodTemplateFilter,
) ([]LiveIdentityMatch, error) {
	query := listLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesQuery
	args := []any{
		filter.GroupVersionResource,
		filter.Namespace,
		filter.Name,
		len(filter.ImageRefs) == 0,
		array.Of(filter.ImageRefs),
	}
	if !filter.AllScopes {
		query = listLiveKubernetesPodTemplateDeclaredObjectIdentityMatchesScopedQuery
		args = append(args, array.Of(filter.AllowedRepositoryIDs), array.Of(filter.AllowedScopeIDs))
	}
	args = append(args, querycontract.ServiceStoryItemLimit)

	rows, err := s.queryer().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list live kubernetes pod template identity matches: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanLiveIdentityMatchRows(rows)
}

// legacyKubernetesPodTemplateReader keeps database/sql constructor callers
// compatible with the narrow cursor contract.
type legacyKubernetesPodTemplateReader struct{ inner kubernetesPodTemplateQueryer }

func (r legacyKubernetesPodTemplateReader) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return r.inner.QueryContext(ctx, query, args...)
}

func (s PostgresKubernetesPodTemplateStore) queryer() db.Queryer {
	if s.reader != nil {
		return s.reader
	}
	return legacyKubernetesPodTemplateReader{inner: s.DB}
}
