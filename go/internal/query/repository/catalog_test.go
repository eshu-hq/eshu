// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/repository"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

// catalogGraphRows routes the catalog handler's bounded graph queries to fake
// result sets. Each query is anchored on a distinct fragment so the fake can
// return per-query scalar rows, mirroring the backend-portable assembly the
// handler performs.
type catalogGraphRows struct {
	repositories []map[string]any
	base         []map[string]any
	repo         []map[string]any
	instance     []map[string]any
	evidence     []map[string]any
	siblings     []map[string]any
}

func (rows catalogGraphRows) reader(t *testing.T, wantLimit int) graph.FakeRepoGraphReader {
	t.Helper()
	return graph.FakeRepoGraphReader{
		RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "MATCH (r:Repository)"):
				return rows.repositories, nil
			case strings.Contains(cypher, "EVIDENCES_REPOSITORY_RELATIONSHIP"):
				return rows.evidence, nil
			case strings.Contains(cypher, "SAME_NAME"):
				return rows.siblings, nil
			case strings.Contains(cypher, "MATCH (inst:WorkloadInstance)"):
				return rows.instance, nil
			case strings.Contains(cypher, "(w:Workload)<-[:DEFINES]-(repo:Repository)"):
				return rows.repo, nil
			case strings.Contains(cypher, "MATCH (w:Workload)"),
				strings.Contains(cypher, "MATCH (repo:Repository)-[:DEFINES]->(w:Workload)"):
				if wantLimit > 0 {
					if got, want := params["limit"], wantLimit; got != want {
						t.Fatalf("workload limit param = %#v, want %#v", got, want)
					}
				}
				return rows.base, nil
			default:
				return nil, nil
			}
		},
	}
}

func TestListCatalogReturnsRepositoriesWorkloadsAndServices(t *testing.T) {
	t.Parallel()

	rows := catalogGraphRows{
		repositories: []map[string]any{
			{"id": "repository:r_api", "name": "svc-catalog", "local_path": "/repos/svc-catalog"},
		},
		base: []map[string]any{
			{"id": "workload:repository:r_api:svc-catalog", "name": "svc-catalog", "kind": "service"},
			{"id": "workload:repository:r_api:nightly-sync", "name": "nightly-sync", "kind": "cronjob"},
		},
		repo: []map[string]any{
			{"id": "workload:repository:r_api:svc-catalog", "repo_id": "repository:r_api", "repo_name": "svc-catalog"},
			{"id": "workload:repository:r_api:nightly-sync", "repo_id": "repository:r_api", "repo_name": "svc-catalog"},
		},
		instance: []map[string]any{
			{"id": "workload:repository:r_api:svc-catalog", "instance_count": int64(2), "environments": []any{"prod", "qa"}},
			{"id": "workload:repository:r_api:nightly-sync", "instance_count": int64(1), "environments": []any{"prod"}},
		},
	}

	handler := &Handler{
		Neo4j:   rows.reader(t, 3),
		Profile: querycontract.ProfileLocalAuthoritative,
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v0/catalog?limit=2", nil)
	rec := httptest.NewRecorder()

	handler.listCatalog(rec, req)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}

	if got, want := body["count"], float64(3); got != want {
		t.Fatalf("count = %#v, want %#v", got, want)
	}
	if got, want := body["truncated"], false; got != want {
		t.Fatalf("truncated = %#v, want %#v", got, want)
	}

	assertCatalogCollectionLength(t, body, "repositories", 1)
	assertCatalogCollectionLength(t, body, "workloads", 2)
	assertCatalogCollectionLength(t, body, "services", 1)

	services := body["services"].([]any)
	service := services[0].(map[string]any)
	assertEnvironmentSet(t, "svc-catalog", catalogEnvironments(service), []string{"prod", "qa"})
	if got, want := service["repo_name"], "svc-catalog"; got != want {
		t.Fatalf("service repo_name = %#v, want %#v", got, want)
	}
}

func TestListCatalogMergesInstanceAndDeploymentEvidenceEnvironments(t *testing.T) {
	t.Parallel()

	rows := catalogGraphRows{
		base: []map[string]any{
			{"id": "workload:repository:r_api:svc-catalog", "name": "svc-catalog", "kind": "service"},
			{"id": "workload:repository:r_pricing:svc-pricing", "name": "svc-pricing", "kind": "service"},
			{"id": "workload:repository:r_empty:svc-empty", "name": "svc-empty", "kind": "service"},
		},
		repo: []map[string]any{
			{"id": "workload:repository:r_api:svc-catalog", "repo_id": "repository:r_api", "repo_name": "svc-catalog"},
			{"id": "workload:repository:r_pricing:svc-pricing", "repo_id": "repository:r_pricing", "repo_name": "svc-pricing"},
			{"id": "workload:repository:r_empty:svc-empty", "repo_id": "repository:r_empty", "repo_name": "svc-empty"},
		},
		instance: []map[string]any{
			// Instance-backed service: environments only from WorkloadInstance.
			{"id": "workload:repository:r_api:svc-catalog", "instance_count": int64(2), "environments": []any{"prod", "qa"}},
		},
		evidence: []map[string]any{
			// Instance-less service: environments only from TARGETS_ENVIRONMENT
			// deployment evidence, emitted as scalar per-edge rows.
			{"id": "workload:repository:r_pricing:svc-pricing", "environment": "example-qa"},
			{"id": "workload:repository:r_pricing:svc-pricing", "environment": "example-prod"},
			{"id": "workload:repository:r_pricing:svc-pricing", "environment": "example-qa"},
		},
	}

	handler := &Handler{
		Neo4j:   rows.reader(t, 0),
		Profile: querycontract.ProfileLocalAuthoritative,
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v0/catalog?limit=10", nil)
	rec := httptest.NewRecorder()

	handler.listCatalog(rec, req)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}

	byName := map[string][]string{}
	for _, raw := range body["services"].([]any) {
		service := raw.(map[string]any)
		byName[service["name"].(string)] = catalogEnvironments(service)
	}

	assertEnvironmentSet(t, "svc-catalog", byName["svc-catalog"], []string{"prod", "qa"})
	assertEnvironmentSet(t, "svc-pricing", byName["svc-pricing"], []string{"example-prod", "example-qa"})
	if envs, ok := byName["svc-empty"]; !ok {
		t.Fatalf("svc-empty service missing from response")
	} else if len(envs) != 0 {
		t.Fatalf("svc-empty environments = %#v, want empty", envs)
	}
}

func TestListCatalogTruncatesEachCollectionByLimit(t *testing.T) {
	t.Parallel()

	rows := catalogGraphRows{
		repositories: []map[string]any{
			{"id": "repository:r_1", "name": "one"},
			{"id": "repository:r_2", "name": "two"},
		},
		base: []map[string]any{
			{"id": "workload:repository:r_1:one", "name": "one", "kind": "service"},
			{"id": "workload:repository:r_2:two", "name": "two", "kind": "service"},
		},
		repo: []map[string]any{
			{"id": "workload:repository:r_1:one", "repo_id": "repository:r_1", "repo_name": "one"},
			{"id": "workload:repository:r_2:two", "repo_id": "repository:r_2", "repo_name": "two"},
		},
	}

	handler := &Handler{
		Neo4j:   rows.reader(t, 0),
		Profile: querycontract.ProfileLocalAuthoritative,
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v0/catalog?limit=1", nil)
	rec := httptest.NewRecorder()

	handler.listCatalog(rec, req)

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}
	if got, want := body["truncated"], true; got != want {
		t.Fatalf("truncated = %#v, want %#v", got, want)
	}
	if got, want := body["workloads_truncated"], true; got != want {
		t.Fatalf("workloads_truncated = %#v, want %#v", got, want)
	}
	assertCatalogCollectionLength(t, body, "repositories", 1)
	assertCatalogCollectionLength(t, body, "workloads", 1)
	assertCatalogCollectionLength(t, body, "services", 1)
}

func TestListCatalogDistinguishesRepositoryOnlyTruncation(t *testing.T) {
	t.Parallel()

	rows := catalogGraphRows{
		repositories: []map[string]any{
			{"id": "repository:r_1", "name": "one"},
			{"id": "repository:r_2", "name": "two"},
		},
		base: []map[string]any{
			{"id": "workload:repository:r_1:one", "name": "one", "kind": "service"},
		},
		repo: []map[string]any{
			{"id": "workload:repository:r_1:one", "repo_id": "repository:r_1", "repo_name": "one"},
		},
	}
	handler := &Handler{Neo4j: rows.reader(t, 0), Profile: querycontract.ProfileLocalAuthoritative}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/catalog?limit=1", nil)
	rec := httptest.NewRecorder()

	handler.listCatalog(rec, req)

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}
	if got, want := body["truncated"], true; got != want {
		t.Fatalf("truncated = %#v, want %#v", got, want)
	}
	if got, want := body["workloads_truncated"], false; got != want {
		t.Fatalf("workloads_truncated = %#v, want %#v", got, want)
	}
}

func TestListCatalogIncludesIdentityOnlyServicesFromReadModel(t *testing.T) {
	t.Parallel()

	handler := &Handler{
		Content: content.FakePortContentStore{
			WorkloadIdentities: []repository.CatalogWorkloadIdentityEntry{
				{
					Name:     "svc-catalog",
					RepoID:   "repository:r_api",
					RepoName: "svc-catalog",
				},
			},
		},
		Neo4j: graph.FakeRepoGraphReader{
			RunByMatch: map[string][]map[string]any{
				"MATCH (r:Repository)": {},
				"MATCH (w:Workload)":   {},
			},
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v0/catalog?limit=10", nil)
	rec := httptest.NewRecorder()

	handler.listCatalog(rec, req)

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}

	assertCatalogCollectionLength(t, body, "services", 1)
	services := body["services"].([]any)
	service := services[0].(map[string]any)
	if got, want := service["name"], "svc-catalog"; got != want {
		t.Fatalf("service name = %#v, want %#v", got, want)
	}
	if got, want := service["materialization_status"], "identity_only"; got != want {
		t.Fatalf("materialization_status = %#v, want %#v", got, want)
	}
}

// A colon-bearing identity name mints no repository-scoped id, so the row
// must be skipped rather than served with an empty "id" (#5385): the catalog
// is a read surface, but an empty id matches no node and no client can use
// it.
func TestListCatalogSkipsIdentityWithUnmintableID(t *testing.T) {
	t.Parallel()

	handler := &Handler{
		Content: content.FakePortContentStore{
			WorkloadIdentities: []repository.CatalogWorkloadIdentityEntry{
				{
					Name:     "api:v2",
					RepoID:   "repository:r_api",
					RepoName: "api",
				},
			},
		},
		Neo4j: graph.FakeRepoGraphReader{
			RunByMatch: map[string][]map[string]any{
				"MATCH (r:Repository)": {},
				"MATCH (w:Workload)":   {},
			},
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v0/catalog?limit=10", nil)
	rec := httptest.NewRecorder()

	handler.listCatalog(rec, req)

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}

	assertCatalogCollectionLength(t, body, "services", 0)
}

// TestCatalogEvidenceEnvironmentCypherIsSingleChain guards the cold-plan fix
// for issue #1731. The deployment-evidence environment query MUST express its
// (workload)<-(repo)<-(artifact)->(env) relationship as a single connected
// path, not two MATCH clauses that both anchor on `repo`. On NornicDB the
// double-MATCH re-anchor cold-plans as a per-repo fanout and takes ~21s at the
// console's limit, while the single-chain shape returns the identical rows in
// single-digit milliseconds. Regressing to the double-MATCH form reintroduces
// the cold catalog timeout, so the shape is pinned here.
func TestCatalogEvidenceEnvironmentCypherIsSingleChain(t *testing.T) {
	t.Parallel()

	if strings.Contains(catalogWorkloadEvidenceEnvironmentCypher, "MATCH (repo") &&
		strings.Count(catalogWorkloadEvidenceEnvironmentCypher, "MATCH ") > 1 {
		t.Fatalf("evidence environment query must be a single connected path, got two MATCH clauses re-anchoring on repo:\n%s", catalogWorkloadEvidenceEnvironmentCypher)
	}
	if !strings.Contains(catalogWorkloadEvidenceEnvironmentCypher, "(w:Workload)<-[:DEFINES]-(repo:Repository)<-[:EVIDENCES_REPOSITORY_RELATIONSHIP]-") {
		t.Fatalf("evidence environment query must traverse workload->repo->artifact->environment as one chain, got:\n%s", catalogWorkloadEvidenceEnvironmentCypher)
	}
}

// TestCatalogWorkloadRepoCypherIsSingleChain guards the cold-plan fix for issue
// #3466. The workload->repository enrichment MUST express its
// (workload)<-[:DEFINES]-(repository) relationship as a single connected path
// anchored on the bounded workload id set, not two MATCH clauses that anchor the
// workload and then re-match (repo:Repository)-[:DEFINES]->(w). On NornicDB the
// double-MATCH re-anchor cold-plans as a full Repository label scan with per-repo
// DEFINES fanout and takes ~36s at the console's catalog limit, while the
// single-chain shape returns the identical rows in single-digit milliseconds.
// Regressing to the double-MATCH form reintroduces the catalog timeout, so the
// shape is pinned here alongside the evidence-environment guard above.
func TestCatalogWorkloadRepoCypherIsSingleChain(t *testing.T) {
	t.Parallel()

	if strings.Count(catalogWorkloadRepoCypher, "MATCH ") > 1 {
		t.Fatalf("workload repository query must be a single connected path, got multiple MATCH clauses re-anchoring on repo:\n%s", catalogWorkloadRepoCypher)
	}
	if !strings.Contains(catalogWorkloadRepoCypher, "(w:Workload)<-[:DEFINES]-(repo:Repository)") {
		t.Fatalf("workload repository query must traverse workload<-repo as one chain, got:\n%s", catalogWorkloadRepoCypher)
	}
	if !strings.Contains(catalogWorkloadRepoCypher, "WHERE w.id IN $ids") {
		t.Fatalf("workload repository query must stay bounded to the workload id set, got:\n%s", catalogWorkloadRepoCypher)
	}
}

// TestListCatalogBoundsEnrichmentQueriesToWorkloadIDs guards issue #3389. The
// workload enrichment queries (repository, instance environments,
// deployment-evidence environments, and — since #5385 — SAME_NAME siblings)
// must all stay bounded: the first three previously scanned the entire Workload,
// WorkloadInstance, and Environment populations regardless of the catalog
// limit. At ~500k-node scale that whole-graph aggregation timed the catalog
// endpoint out even at limit=5. Each enrichment MUST be bounded to the limited
// workload id set returned by the base query and MUST anchor on the Workload
// label with `WHERE w.id IN $ids`, mirroring the bounded-id lookups used
// elsewhere (readmodel/name_lookup.go, entity/workload_context.go).
func TestListCatalogBoundsEnrichmentQueriesToWorkloadIDs(t *testing.T) {
	t.Parallel()

	type capture struct {
		anchored bool
		ids      []string
	}
	captured := map[string]*capture{}
	recordIDs := func(key, cypher string, params map[string]any) {
		entry := &capture{anchored: strings.Contains(cypher, "WHERE w.id IN $ids")}
		if raw, ok := params["ids"].([]string); ok {
			entry.ids = raw
		}
		captured[key] = entry
	}

	reader := graph.FakeRepoGraphReader{
		RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "EVIDENCES_REPOSITORY_RELATIONSHIP"):
				recordIDs("evidence", cypher, params)
				return nil, nil
			case strings.Contains(cypher, "SAME_NAME"):
				recordIDs("siblings", cypher, params)
				return nil, nil
			case strings.Contains(cypher, "MATCH (inst:WorkloadInstance)"):
				recordIDs("instance", cypher, params)
				return nil, nil
			case strings.Contains(cypher, "(w:Workload)<-[:DEFINES]-(repo:Repository)"):
				recordIDs("repo", cypher, params)
				return nil, nil
			case strings.Contains(cypher, "MATCH (w:Workload)"):
				return []map[string]any{
					{"id": "workload:repository:r_keep:keep-a", "name": "keep-a", "kind": "service"},
					{"id": "workload:repository:r_keep:keep-b", "name": "keep-b", "kind": "service"},
				}, nil
			default:
				return nil, nil
			}
		},
	}

	handler := &Handler{Neo4j: reader, Profile: querycontract.ProfileLocalAuthoritative}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/catalog?limit=10", nil)
	rec := httptest.NewRecorder()
	handler.listCatalog(rec, req)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}

	wantIDs := []string{"workload:repository:r_keep:keep-a", "workload:repository:r_keep:keep-b"}
	for _, key := range []string{"repo", "instance", "evidence", "siblings"} {
		entry, ok := captured[key]
		if !ok {
			t.Fatalf("enrichment query %q was not executed", key)
		}
		if !entry.anchored {
			t.Fatalf("enrichment query %q must anchor on (w:Workload) WHERE w.id IN $ids", key)
		}
		if !equalStringSets(entry.ids, wantIDs) {
			t.Fatalf("enrichment query %q ids = %#v, want bounded set %#v", key, entry.ids, wantIDs)
		}
	}
}

// TestListCatalogSkipsEnrichmentWhenNoWorkloads guards that the bounded
// enrichment queries are not issued at all when the base query returns no
// workloads, so an empty catalog never pays for a graph round trip.
func TestListCatalogSkipsEnrichmentWhenNoWorkloads(t *testing.T) {
	t.Parallel()

	enrichmentRan := false
	reader := graph.FakeRepoGraphReader{
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "EVIDENCES_REPOSITORY_RELATIONSHIP"),
				strings.Contains(cypher, "MATCH (inst:WorkloadInstance)"),
				strings.Contains(cypher, "SAME_NAME"),
				strings.Contains(cypher, "(w:Workload)<-[:DEFINES]-(repo:Repository)"):
				enrichmentRan = true
				return nil, nil
			default:
				return nil, nil
			}
		},
	}

	handler := &Handler{Neo4j: reader, Profile: querycontract.ProfileLocalAuthoritative}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/catalog?limit=10", nil)
	rec := httptest.NewRecorder()
	handler.listCatalog(rec, req)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}
	if enrichmentRan {
		t.Fatalf("enrichment queries must not run when there are no workloads")
	}
}

func equalStringSets(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	set := map[string]struct{}{}
	for _, v := range got {
		set[v] = struct{}{}
	}
	for _, v := range want {
		if _, ok := set[v]; !ok {
			return false
		}
	}
	return true
}

func catalogEnvironments(service map[string]any) []string {
	envs := []string{}
	rawEnvs, ok := service["environments"].([]any)
	if !ok {
		return envs
	}
	for _, env := range rawEnvs {
		envs = append(envs, env.(string))
	}
	return envs
}

func assertEnvironmentSet(t *testing.T, name string, got, want []string) {
	t.Helper()
	gotSet := map[string]struct{}{}
	for _, env := range got {
		gotSet[env] = struct{}{}
	}
	if len(gotSet) != len(want) {
		t.Fatalf("%s environments = %#v, want set %#v", name, got, want)
	}
	for _, env := range want {
		if _, ok := gotSet[env]; !ok {
			t.Fatalf("%s environments = %#v, missing %q", name, got, env)
		}
	}
}

func assertCatalogCollectionLength(t *testing.T, body map[string]any, key string, want int) {
	t.Helper()
	rows, ok := body[key].([]any)
	if !ok {
		t.Fatalf("%s = %#v, want array", key, body[key])
	}
	if len(rows) != want {
		t.Fatalf("len(%s) = %d, want %d", key, len(rows), want)
	}
}

func TestListCatalogFiltersGhostAndShadowedLegacyWorkloads(t *testing.T) {
	t.Parallel()

	rows := catalogGraphRows{
		base: []map[string]any{
			{"id": "workload:ghost-svc", "name": "ghost-svc", "kind": "service"},
			{"id": "workload:orders", "name": "Orders", "kind": "service"},
			{"id": "workload:repository:r_1:orders", "name": "orders", "kind": "service"},
			{"id": "workload:orphan-svc", "name": "orphan-svc", "kind": "service"},
			{"id": "workload:env-only-svc", "name": "env-only-svc", "kind": "service"},
		},
		repo: []map[string]any{
			{"id": "workload:repository:r_1:orders", "repo_id": "repository:r_1", "repo_name": "orders-repo"},
		},
		instance: []map[string]any{
			{"id": "workload:orders", "instance_count": int64(1), "environments": []any{"prod"}},
			{"id": "workload:repository:r_1:orders", "instance_count": int64(1), "environments": []any{"prod"}},
			{"id": "workload:orphan-svc", "instance_count": int64(2), "environments": []any{"prod"}},
			{"id": "workload:env-only-svc", "instance_count": int64(0), "environments": []any{"qa"}},
		},
	}
	handler := &Handler{Neo4j: rows.reader(t, 0), Profile: querycontract.ProfileLocalAuthoritative}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/catalog?limit=10", nil)
	rec := httptest.NewRecorder()
	handler.listCatalog(rec, req)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}
	assertCatalogCollectionLength(t, body, "workloads", 3)
	assertCatalogCollectionLength(t, body, "services", 3)
	if got, want := body["count"], float64(3); got != want {
		t.Fatalf("count = %#v, want %#v", got, want)
	}
	counts := body["counts"].(map[string]any)
	if got, want := counts["workloads"], float64(3); got != want {
		t.Fatalf("counts.workloads = %#v, want %#v", got, want)
	}
	if got, want := counts["services"], float64(3); got != want {
		t.Fatalf("counts.services = %#v, want %#v", got, want)
	}
	byID := map[string]map[string]any{}
	for _, raw := range body["workloads"].([]any) {
		row := raw.(map[string]any)
		byID[row["id"].(string)] = row
	}
	if _, ok := byID["workload:ghost-svc"]; ok {
		t.Fatalf("ghost shell was not filtered: %#v", byID)
	}
	if _, ok := byID["workload:orders"]; ok {
		t.Fatalf("shadowed legacy workload was not filtered: %#v", byID)
	}
	if got, want := byID["workload:repository:r_1:orders"]["ownership_status"], "owned"; got != want {
		t.Fatalf("owned ownership_status = %#v, want %#v", got, want)
	}
	if got, want := byID["workload:orphan-svc"]["ownership_status"], "unlinked"; got != want {
		t.Fatalf("orphan ownership_status = %#v, want %#v", got, want)
	}
	if got, want := byID["workload:env-only-svc"]["ownership_status"], "unlinked"; got != want {
		t.Fatalf("env-only ownership_status = %#v, want %#v", got, want)
	}
	for _, raw := range body["services"].([]any) {
		row := raw.(map[string]any)
		if _, ok := byID[row["id"].(string)]; !ok {
			t.Fatalf("services contains %q absent from workloads", row["id"])
		}
	}
}

func TestListCatalogScopedCallerDropsUnlinkedAndTagsOwned(t *testing.T) {
	t.Parallel()

	rows := catalogGraphRows{
		base: []map[string]any{
			{"id": "workload:repository:r_alpha:orders", "name": "orders", "kind": "service"},
			{"id": "workload:orphan-svc", "name": "orphan-svc", "kind": "service"},
		},
		repo: []map[string]any{
			{"id": "workload:repository:r_alpha:orders", "repo_id": "repository:r_alpha", "repo_name": "alpha"},
		},
		instance: []map[string]any{
			{"id": "workload:repository:r_alpha:orders", "instance_count": int64(1), "environments": []any{"prod"}},
			{"id": "workload:orphan-svc", "instance_count": int64(2), "environments": []any{"prod"}},
		},
	}
	handler := &Handler{Neo4j: rows.reader(t, 0), Profile: querycontract.ProfileLocalAuthoritative}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/catalog?limit=10", nil)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-alpha",
		WorkspaceID:          "workspace-a",
		SubjectClass:         "team",
		SubjectIDHash:        "sha256:team-alpha",
		PolicyRevisionHash:   "sha256:policy",
		AllowedRepositoryIDs: []string{"repository:r_alpha"},
	}))
	rec := httptest.NewRecorder()
	handler.listCatalog(rec, req)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}
	assertCatalogCollectionLength(t, body, "workloads", 1)
	assertCatalogCollectionLength(t, body, "services", 1)
	row := body["workloads"].([]any)[0].(map[string]any)
	if got, want := row["ownership_status"], "owned"; got != want {
		t.Fatalf("scoped ownership_status = %#v, want %#v", got, want)
	}
}

// TestListCatalogNilHandlerServesEmptyCatalog pins the graceful-degradation
// path: a nil handler still answers 200 with empty collections, mirroring
// the nil-handler form of listRepositories.
func TestListCatalogNilHandlerServesEmptyCatalog(t *testing.T) {
	t.Parallel()

	var handler *Handler
	req := httptest.NewRequest(http.MethodGet, "/api/v0/catalog", nil)
	rec := httptest.NewRecorder()

	handler.listCatalog(rec, req)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}
	assertCatalogCollectionLength(t, body, "repositories", 0)
	assertCatalogCollectionLength(t, body, "workloads", 0)
	assertCatalogCollectionLength(t, body, "services", 0)
}

// TestListCatalogWithoutGraphBackendServesContentRepositories pins the
// content-index fallback: without a graph backend the catalog still answers
// 200 from the content store (empty here), flagged for the content index.
func TestListCatalogWithoutGraphBackendServesContentRepositories(t *testing.T) {
	t.Parallel()

	handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/catalog", nil)
	rec := httptest.NewRecorder()

	handler.listCatalog(rec, req)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}
	assertCatalogCollectionLength(t, body, "repositories", 0)
	if got, want := body["truncated"], false; got != want {
		t.Fatalf("truncated = %#v, want %#v", got, want)
	}
}

func TestListCatalogOffsetPaginationAndEnvironmentCap(t *testing.T) {
	t.Parallel()

	manyEnvs := make([]any, 0, catalogWorkloadMaxEnvironments+10)
	for i := 0; i < catalogWorkloadMaxEnvironments+10; i++ {
		manyEnvs = append(manyEnvs, "env-"+string(rune('a'+(i/26)))+string(rune('a'+(i%26))))
	}

	var seenRepoOffset, seenWorkloadLimit any
	reader := graph.FakeRepoGraphReader{
		RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "MATCH (r:Repository)"):
				seenRepoOffset = params["offset"]
				return []map[string]any{
					{"id": "repository:r1", "name": "r1"},
					{"id": "repository:r2", "name": "r2"},
					{"id": "repository:r3", "name": "r3"},
				}, nil
			case strings.Contains(cypher, "MATCH (inst:WorkloadInstance)"):
				return []map[string]any{
					{"id": "workload:repository:r1:svc5", "instance_count": int64(2), "environments": manyEnvs},
				}, nil
			case strings.Contains(cypher, "(w:Workload)<-[:DEFINES]-(repo:Repository)"):
				return []map[string]any{
					{"id": "workload:repository:r1:svc1", "repo_id": "repository:r1", "repo_name": "r1"},
					{"id": "workload:repository:r1:svc2", "repo_id": "repository:r1", "repo_name": "r1"},
					{"id": "workload:repository:r1:svc3", "repo_id": "repository:r1", "repo_name": "r1"},
					{"id": "workload:repository:r1:svc4", "repo_id": "repository:r1", "repo_name": "r1"},
					{"id": "workload:repository:r1:svc5", "repo_id": "repository:r1", "repo_name": "r1"},
				}, nil
			case strings.Contains(cypher, "EVIDENCES_REPOSITORY_RELATIONSHIP"),
				strings.Contains(cypher, "SAME_NAME"):
				return nil, nil
			case strings.Contains(cypher, "MATCH (w:Workload)"):
				seenWorkloadLimit = params["limit"]
				return []map[string]any{
					{"id": "workload:repository:r1:svc1", "name": "svc1", "kind": "service"},
					{"id": "workload:repository:r1:svc2", "name": "svc2", "kind": "service"},
					{"id": "workload:repository:r1:svc3", "name": "svc3", "kind": "service"},
					{"id": "workload:repository:r1:svc4", "name": "svc4", "kind": "service"},
					{"id": "workload:repository:r1:svc5", "name": "svc5", "kind": "service"},
				}, nil
			default:
				return nil, nil
			}
		},
	}

	handler := &Handler{Neo4j: reader, Profile: querycontract.ProfileLocalAuthoritative}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/catalog?limit=2&offset=4", nil)
	rec := httptest.NewRecorder()
	handler.listCatalog(rec, req)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}
	if seenRepoOffset != 4 || seenWorkloadLimit != 7 {
		t.Fatalf("repoOffset=%#v workloadLimit=%#v, want (4, 7)", seenRepoOffset, seenWorkloadLimit)
	}

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if got, want := body["offset"], float64(4); got != want {
		t.Fatalf("offset = %#v, want %#v", got, want)
	}
	if got, want := body["next_offset"], float64(6); got != want {
		t.Fatalf("next_offset = %#v, want %#v", got, want)
	}
	pg, ok := body["pagination"].(map[string]any)
	if !ok {
		t.Fatalf("pagination = %#v, want object", body["pagination"])
	}
	if got, want := pg["mode"], "offset"; got != want {
		t.Fatalf("pagination.mode = %#v, want %#v", got, want)
	}
	if got, want := pg["has_more"], true; got != want {
		t.Fatalf("pagination.has_more = %#v, want %#v", got, want)
	}

	workloads := body["workloads"].([]any)
	w0 := workloads[0].(map[string]any)
	envs := w0["environments"].([]any)
	if got, want := len(envs), catalogWorkloadMaxEnvironments; got != want {
		t.Fatalf("len(environments) = %d, want %d", got, want)
	}
	if got, want := w0["environments_truncated"], true; got != want {
		t.Fatalf("environments_truncated = %#v, want %#v", got, want)
	}
}

func TestListCatalogRejectsOffsetAboveMax(t *testing.T) {
	t.Parallel()

	handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/catalog?offset=10001", nil)
	rec := httptest.NewRecorder()
	handler.listCatalog(rec, req)

	if got, want := rec.Code, http.StatusBadRequest; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}
}

type pagedIdentityContentStore struct {
	content.FakePortContentStore
}

func (s pagedIdentityContentStore) ListWorkloadIdentities(
	ctx context.Context,
	limit int,
) ([]repository.CatalogWorkloadIdentityEntry, bool, error) {
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	filtered := make([]repository.CatalogWorkloadIdentityEntry, 0, len(s.WorkloadIdentities))
	for _, entry := range s.WorkloadIdentities {
		if access.Scoped() && !access.AllowsRepositoryID(entry.RepoID) {
			continue
		}
		entry.Name = strings.TrimPrefix(entry.Name, "workload:")
		filtered = append(filtered, entry)
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		if filtered[i].Name != filtered[j].Name {
			return filtered[i].Name < filtered[j].Name
		}
		return filtered[i].RepoID < filtered[j].RepoID
	})
	if limit <= 0 || len(filtered) <= limit {
		return filtered, false, nil
	}
	return filtered[:limit], true, nil
}

func sliceFakeGraphRows(rows []map[string]any, params map[string]any) []map[string]any {
	offset, _ := params["offset"].(int)
	limit, _ := params["limit"].(int)
	if offset < 0 {
		offset = 0
	}
	if offset >= len(rows) {
		return nil
	}
	sliced := rows[offset:]
	if limit > 0 && limit < len(sliced) {
		sliced = sliced[:limit]
	}
	return sliced
}

func TestListCatalogDualStreamPagingPartitionsWithoutSkipsOrDuplicates(t *testing.T) {
	t.Parallel()

	graphBase := []map[string]any{
		{"id": "workload:repository:r1:alpha", "name": "alpha", "kind": "service"},
		{"id": "workload:repository:r3:charlie", "name": "charlie", "kind": "service"},
	}
	graphRepo := []map[string]any{
		{"id": "workload:repository:r1:alpha", "repo_id": "repository:r1", "repo_name": "r1"},
		{"id": "workload:repository:r3:charlie", "repo_id": "repository:r3", "repo_name": "r3"},
	}

	reader := graph.FakeRepoGraphReader{
		RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "MATCH (r:Repository)"):
				return nil, nil
			case strings.Contains(cypher, "(w:Workload)<-[:DEFINES]-(repo:Repository)"):
				return graphRepo, nil
			case strings.Contains(cypher, "MATCH (inst:WorkloadInstance)"),
				strings.Contains(cypher, "EVIDENCES_REPOSITORY_RELATIONSHIP"),
				strings.Contains(cypher, "SAME_NAME"):
				return nil, nil
			case strings.Contains(cypher, "MATCH (w:Workload)"):
				return sliceFakeGraphRows(graphBase, params), nil
			default:
				return nil, nil
			}
		},
	}

	store := pagedIdentityContentStore{
		FakePortContentStore: content.FakePortContentStore{
			WorkloadIdentities: []repository.CatalogWorkloadIdentityEntry{
				{Name: "alpha", RepoID: "repository:r1", RepoName: "r1"},
				{Name: "bravo", RepoID: "repository:r2", RepoName: "r2"},
				{Name: "delta", RepoID: "repository:r4", RepoName: "r4"},
			},
		},
	}

	handler := &Handler{Neo4j: reader, Content: store, Profile: querycontract.ProfileLocalAuthoritative}

	// Page 1: limit=2, offset=0
	rec1 := httptest.NewRecorder()
	handler.listCatalog(rec1, httptest.NewRequest(http.MethodGet, "/api/v0/catalog?limit=2&offset=0", nil))
	if rec1.Code != http.StatusOK {
		t.Fatalf("page1 status = %d, want 200; body = %s", rec1.Code, rec1.Body.String())
	}
	var page1 map[string]any
	if err := json.Unmarshal(rec1.Body.Bytes(), &page1); err != nil {
		t.Fatalf("unmarshal page1: %v", err)
	}
	if page1["workloads_truncated"] != true {
		t.Fatalf("page1 workloads_truncated = %#v, want true", page1["workloads_truncated"])
	}
	if page1["next_offset"] != float64(2) {
		t.Fatalf("page1 next_offset = %#v, want 2", page1["next_offset"])
	}

	// Page 2: limit=2, offset=2
	rec2 := httptest.NewRecorder()
	handler.listCatalog(rec2, httptest.NewRequest(http.MethodGet, "/api/v0/catalog?limit=2&offset=2", nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("page2 status = %d, want 200; body = %s", rec2.Code, rec2.Body.String())
	}
	var page2 map[string]any
	if err := json.Unmarshal(rec2.Body.Bytes(), &page2); err != nil {
		t.Fatalf("unmarshal page2: %v", err)
	}
	if page2["workloads_truncated"] != false {
		t.Fatalf("page2 workloads_truncated = %#v, want false", page2["workloads_truncated"])
	}
	if _, hasNext := page2["next_offset"]; hasNext {
		t.Fatalf("page2 unexpectedly carried next_offset = %#v", page2["next_offset"])
	}

	var gotNames []string
	seen := map[string]bool{}
	for _, page := range []map[string]any{page1, page2} {
		for _, raw := range page["workloads"].([]any) {
			row := raw.(map[string]any)
			name := row["name"].(string)
			if seen[name] {
				t.Fatalf("duplicate workload %q across pages", name)
			}
			seen[name] = true
			gotNames = append(gotNames, name)
		}
	}
	wantNames := []string{"alpha", "bravo", "charlie", "delta"}
	if strings.Join(gotNames, ",") != strings.Join(wantNames, ",") {
		t.Fatalf("paged workloads = %v, want %v", gotNames, wantNames)
	}
}

func TestListCatalogScopedTenantAndGhostFilteringPaginateCleanly(t *testing.T) {
	t.Parallel()

	allRepos := []map[string]any{
		{"id": "repository:a1", "name": "a1"},
		{"id": "repository:a2", "name": "a2"},
		{"id": "repository:a3", "name": "a3"},
		{"id": "repository:z1", "name": "z1"},
		{"id": "repository:z2", "name": "z2"},
		{"id": "repository:z3", "name": "z3"},
	}
	allWorkloads := []map[string]any{
		{"id": "workload:a-ghost-1", "name": "a-ghost-1", "kind": "service", "repo_id": ""},
		{"id": "workload:a-ghost-2", "name": "a-ghost-2", "kind": "service", "repo_id": ""},
		{"id": "workload:repository:a1:a-svc-1", "name": "a-svc-1", "kind": "service", "repo_id": "repository:a1"},
		{"id": "workload:repository:a2:a-svc-2", "name": "a-svc-2", "kind": "service", "repo_id": "repository:a2"},
		{"id": "workload:repository:z1:z-svc-1", "name": "z-svc-1", "kind": "service", "repo_id": "repository:z1"},
		{"id": "workload:repository:z2:z-svc-2", "name": "z-svc-2", "kind": "service", "repo_id": "repository:z2"},
		{"id": "workload:repository:z3:z-svc-3", "name": "z-svc-3", "kind": "service", "repo_id": "repository:z3"},
	}
	workloadRepoRows := []map[string]any{
		{"id": "workload:repository:a1:a-svc-1", "repo_id": "repository:a1", "repo_name": "a1"},
		{"id": "workload:repository:a2:a-svc-2", "repo_id": "repository:a2", "repo_name": "a2"},
		{"id": "workload:repository:z1:z-svc-1", "repo_id": "repository:z1", "repo_name": "z1"},
		{"id": "workload:repository:z2:z-svc-2", "repo_id": "repository:z2", "repo_name": "z2"},
		{"id": "workload:repository:z3:z-svc-3", "repo_id": "repository:z3", "repo_name": "z3"},
	}

	filterByAllowed := func(rows []map[string]any, idKey string, params map[string]any) []map[string]any {
		allowed, ok := params["allowed_repository_ids"].([]string)
		if !ok {
			return rows
		}
		allowSet := map[string]bool{}
		for _, id := range allowed {
			allowSet[id] = true
		}
		kept := make([]map[string]any, 0, len(rows))
		for _, r := range rows {
			if allowSet[querycontract.StringVal(r, idKey)] {
				kept = append(kept, r)
			}
		}
		return kept
	}

	reader := graph.FakeRepoGraphReader{
		RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "MATCH (r:Repository)"):
				candidates := allRepos
				if strings.Contains(cypher, "$allowed_repository_ids") {
					candidates = filterByAllowed(allRepos, "id", params)
				}
				return sliceFakeGraphRows(candidates, params), nil
			case strings.Contains(cypher, "(w:Workload)<-[:DEFINES]-(repo:Repository)"):
				return workloadRepoRows, nil
			case strings.Contains(cypher, "MATCH (repo:Repository)-[:DEFINES]->(w:Workload)"):
				candidates := allWorkloads
				if strings.Contains(cypher, "$allowed_repository_ids") {
					candidates = filterByAllowed(allWorkloads, "repo_id", params)
				}
				return sliceFakeGraphRows(candidates, params), nil
			case strings.Contains(cypher, "MATCH (inst:WorkloadInstance)"),
				strings.Contains(cypher, "EVIDENCES_REPOSITORY_RELATIONSHIP"),
				strings.Contains(cypher, "SAME_NAME"):
				return nil, nil
			case strings.Contains(cypher, "MATCH (w:Workload)"):
				return sliceFakeGraphRows(allWorkloads, params), nil
			default:
				return nil, nil
			}
		},
	}

	handler := &Handler{Neo4j: reader, Profile: querycontract.ProfileLocalAuthoritative}
	scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-z",
		WorkspaceID:          "ws-z",
		SubjectClass:         "team",
		SubjectIDHash:        "sha256:team-z",
		PolicyRevisionHash:   "sha256:policy",
		AllowedRepositoryIDs: []string{"repository:z1", "repository:z2", "repository:z3"},
	})

	// Scoped page 1: limit=2, offset=0 must see [z1, z2] and [z-svc-1, z-svc-2] with next_offset=2.
	req1 := httptest.NewRequest(http.MethodGet, "/api/v0/catalog?limit=2&offset=0", nil).WithContext(scopedCtx)
	rec1 := httptest.NewRecorder()
	handler.listCatalog(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("scoped page1 status = %d, want 200; body = %s", rec1.Code, rec1.Body.String())
	}
	if strings.Contains(rec1.Body.String(), "repository:a") {
		t.Fatalf("scoped page1 leaked ungranted tenant: %s", rec1.Body.String())
	}
	var p1 map[string]any
	if err := json.Unmarshal(rec1.Body.Bytes(), &p1); err != nil {
		t.Fatalf("unmarshal p1: %v", err)
	}
	assertCatalogCollectionLength(t, p1, "repositories", 2)
	assertCatalogCollectionLength(t, p1, "workloads", 2)
	if p1["truncated"] != true || p1["next_offset"] != float64(2) {
		t.Fatalf("scoped page1 truncated=%#v next_offset=%#v, want true / 2", p1["truncated"], p1["next_offset"])
	}

	// Scoped page 2: limit=2, offset=2 must see [z3] and [z-svc-3] with truncated=false.
	req2 := httptest.NewRequest(http.MethodGet, "/api/v0/catalog?limit=2&offset=2", nil).WithContext(scopedCtx)
	rec2 := httptest.NewRecorder()
	handler.listCatalog(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("scoped page2 status = %d, want 200; body = %s", rec2.Code, rec2.Body.String())
	}
	var p2 map[string]any
	if err := json.Unmarshal(rec2.Body.Bytes(), &p2); err != nil {
		t.Fatalf("unmarshal p2: %v", err)
	}
	assertCatalogCollectionLength(t, p2, "repositories", 1)
	assertCatalogCollectionLength(t, p2, "workloads", 1)
	if p2["truncated"] != false {
		t.Fatalf("scoped page2 truncated = %#v, want false", p2["truncated"])
	}
	if _, hasNext := p2["next_offset"]; hasNext {
		t.Fatalf("scoped page2 unexpectedly set next_offset = %#v", p2["next_offset"])
	}

	// Unscoped caller with leading ghost shells: limit=2, offset=0 must skip ghosts and return 2 real workloads.
	recUnscoped := httptest.NewRecorder()
	handler.listCatalog(recUnscoped, httptest.NewRequest(http.MethodGet, "/api/v0/catalog?limit=2&offset=0", nil))
	if recUnscoped.Code != http.StatusOK {
		t.Fatalf("unscoped status = %d, want 200; body = %s", recUnscoped.Code, recUnscoped.Body.String())
	}
	var u1 map[string]any
	if err := json.Unmarshal(recUnscoped.Body.Bytes(), &u1); err != nil {
		t.Fatalf("unmarshal u1: %v", err)
	}
	assertCatalogCollectionLength(t, u1, "workloads", 2)
	if u1["workloads_truncated"] != true || u1["next_offset"] != float64(2) {
		t.Fatalf("unscoped page1 workloads_truncated=%#v next_offset=%#v, want true / 2", u1["workloads_truncated"], u1["next_offset"])
	}
}

func TestListCatalogIdentitySortMatchesGoByteOrder(t *testing.T) {
	t.Parallel()

	reader := graph.FakeRepoGraphReader{
		RunFn: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
			return nil, nil
		},
	}
	store := pagedIdentityContentStore{
		FakePortContentStore: content.FakePortContentStore{
			WorkloadIdentities: []repository.CatalogWorkloadIdentityEntry{
				{Name: "api", RepoID: "repository:r2", RepoName: "a"},
				{Name: "workload:api", RepoID: "repository:r1", RepoName: "b"},
			},
		},
	}
	handler := &Handler{Neo4j: reader, Content: store, Profile: querycontract.ProfileLocalAuthoritative}

	rec1 := httptest.NewRecorder()
	handler.listCatalog(rec1, httptest.NewRequest(http.MethodGet, "/api/v0/catalog?limit=1&offset=0", nil))
	if rec1.Code != http.StatusOK {
		t.Fatalf("page1 status = %d, want 200; body = %s", rec1.Code, rec1.Body.String())
	}
	var page1 map[string]any
	if err := json.Unmarshal(rec1.Body.Bytes(), &page1); err != nil {
		t.Fatalf("unmarshal page1: %v", err)
	}
	w1 := page1["workloads"].([]any)
	if len(w1) != 1 || w1[0].(map[string]any)["repo_id"] != "repository:r1" {
		t.Fatalf("page1 workloads = %#v, want single row for repository:r1", w1)
	}
	if page1["workloads_truncated"] != true {
		t.Fatalf("page1 workloads_truncated = %#v, want true", page1["workloads_truncated"])
	}

	rec2 := httptest.NewRecorder()
	handler.listCatalog(rec2, httptest.NewRequest(http.MethodGet, "/api/v0/catalog?limit=1&offset=1", nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("page2 status = %d, want 200; body = %s", rec2.Code, rec2.Body.String())
	}
	var page2 map[string]any
	if err := json.Unmarshal(rec2.Body.Bytes(), &page2); err != nil {
		t.Fatalf("unmarshal page2: %v", err)
	}
	w2 := page2["workloads"].([]any)
	if len(w2) != 1 || w2[0].(map[string]any)["repo_id"] != "repository:r2" {
		t.Fatalf("page2 workloads = %#v, want single row for repository:r2", w2)
	}
	if page2["workloads_truncated"] != false {
		t.Fatalf("page2 workloads_truncated = %#v, want false", page2["workloads_truncated"])
	}
}

func TestListCatalogGhostChunkCapPreservesTruncated(t *testing.T) {
	t.Parallel()

	ghosts := make([]map[string]any, 0, 12)
	for i := 0; i < 12; i++ {
		ghosts = append(ghosts, map[string]any{
			"id":   "workload:ghost-" + string(rune('a'+i)),
			"name": "ghost-" + string(rune('a'+i)),
			"kind": "service",
		})
	}
	reader := graph.FakeRepoGraphReader{
		RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "MATCH (w:Workload)") {
				return sliceFakeGraphRows(ghosts, params), nil
			}
			return nil, nil
		},
	}
	handler := &Handler{Neo4j: reader, Profile: querycontract.ProfileLocalAuthoritative}

	rec := httptest.NewRecorder()
	handler.listCatalog(rec, httptest.NewRequest(http.MethodGet, "/api/v0/catalog?limit=1&offset=0", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	assertCatalogCollectionLength(t, body, "workloads", 0)
	if body["workloads_truncated"] != true || body["truncated"] != true {
		t.Fatalf("workloads_truncated=%#v truncated=%#v, want true/true after >4 chunks of ghost rows", body["workloads_truncated"], body["truncated"])
	}
}
