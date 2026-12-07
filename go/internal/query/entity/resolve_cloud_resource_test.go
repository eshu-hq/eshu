// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package entity

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

func doCloudResourceResolve(handler *Handler, body string, ctx context.Context) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v0/entities/resolve", bytes.NewBufferString(body))
	if ctx != nil {
		req = req.WithContext(ctx)
	}
	handler.ResolveEntity(rec, req)
	return rec
}

func assertNoCypherCallToken(t *testing.T, queries []string) {
	t.Helper()
	for _, q := range queries {
		if strings.Contains(strings.ToUpper(q), "CALL") {
			t.Fatalf("default ResolveEntity Cypher must not contain CALL token:\n%s", q)
		}
	}
}

func TestResolveEntityCloudResourceExplicitTypeSucceedsAndShapesRow(t *testing.T) {
	t.Parallel()

	var seen []string
	handler := &Handler{
		GraphBackend: querycontract.GraphBackendNeo4j,
		Neo4j: graph.FakeGraphReader{RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
			seen = append(seen, cypher)
			switch {
			case strings.Contains(cypher, "MATCH (repo:Repository) WHERE repo.id IN $repo_ids"):
				return []map[string]any{{"repo_id": "repo-orders", "repo_name": "orders-service"}}, nil
			case strings.Contains(cypher, "MATCH (n:CloudResource)") && strings.Contains(cypher, "n.name = $name"):
				if got, want := params["name"], "orders-db"; got != want {
					t.Fatalf("params[name] = %#v, want %#v", got, want)
				}
				return []map[string]any{{
					"id":            "cloud:aws:123456789012:us-east-1:aws_rds_instance:orders-db",
					"labels":        []any{"CloudResource"},
					"name":          "orders-db",
					"resource_id":   "orders-db",
					"arn":           "arn:aws:rds:us-east-1:123456789012:db:orders-db",
					"resource_type": "aws_rds_instance",
					"provider":      "aws",
					"account_id":    "123456789012",
					"region":        "us-east-1",
					"environment":   "prod",
					"repo_id":       "repo-orders",
				}}, nil
			case strings.Contains(cypher, "MATCH (n:CloudResource)"):
				return nil, nil
			default:
				t.Fatalf("unexpected query:\n%s", cypher)
				return nil, nil
			}
		}},
		Profile: querycontract.ProfileLocalAuthoritative,
	}

	rec := doCloudResourceResolve(handler, `{"name":"orders-db","type":"cloud_resource","limit":5}`, allScopesContext(context.Background()))
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
	}
	assertNoCypherCallToken(t, seen)

	body := testutil.DecodeResponseBody(t, rec)
	entities, ok := body["entities"].([]any)
	if !ok || len(entities) != 1 {
		t.Fatalf("entities = %#v, want 1 cloud_resource row", body["entities"])
	}
	row := entities[0].(map[string]any)
	wantID := "cloud:aws:123456789012:us-east-1:aws_rds_instance:orders-db"
	if got := row["id"]; got != wantID {
		t.Fatalf("id = %#v, want %q", got, wantID)
	}
	if got := row["kind"]; got != "cloud_resource" {
		t.Fatalf("kind = %#v, want cloud_resource", got)
	}
	if got := row["name"]; got != "orders-db" {
		t.Fatalf("name = %#v, want orders-db", got)
	}
	if got := row["arn"]; got != "arn:aws:rds:us-east-1:123456789012:db:orders-db" {
		t.Fatalf("arn = %#v, want expected ARN", got)
	}
	if got := row["resource_type"]; got != "aws_rds_instance" {
		t.Fatalf("resource_type = %#v, want aws_rds_instance", got)
	}
	if got := row["provider"]; got != "aws" {
		t.Fatalf("provider = %#v, want aws", got)
	}
	if got := row["account_id"]; got != "123456789012" {
		t.Fatalf("account_id = %#v, want 123456789012", got)
	}
	if got := row["region"]; got != "us-east-1" {
		t.Fatalf("region = %#v, want us-east-1", got)
	}
	if got := row["environment"]; got != "prod" {
		t.Fatalf("environment = %#v, want prod", got)
	}
	if got := row["repo_id"]; got != "repo-orders" {
		t.Fatalf("repo_id = %#v, want repo-orders", got)
	}
	if got := row["repo_name"]; got != "orders-service" {
		t.Fatalf("repo_name = %#v, want orders-service", got)
	}
	next, ok := row["next_selector"].(map[string]any)
	if !ok || next["argument"] != "resource_id" || next["value"] != wantID {
		t.Fatalf("next_selector = %#v, want {argument: resource_id, value: %q}", row["next_selector"], wantID)
	}
	if _, leaked := row["_match_tier"]; leaked {
		t.Fatalf("internal _match_tier leaked into response row: %#v", row)
	}
}

func TestResolveEntityCloudResourceExactRanksBeforePrefixAndTieBreaks(t *testing.T) {
	t.Parallel()

	var seen []string
	handler := &Handler{
		GraphBackend: querycontract.GraphBackendNeo4j,
		Neo4j: graph.FakeGraphReader{RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			seen = append(seen, cypher)
			switch {
			case strings.Contains(cypher, "n.uid = $name"):
				// Exact-match rows carry name="orders-z" so they sort AFTER prefix
				// rows ("orders-a", "orders-b") alphabetically and by ID; only the
				// exact-before-prefix tier rank keeps them ahead of prefix rows.
				return []map[string]any{
					{"id": "cloud:z-exact", "labels": []any{"CloudResource"}, "name": "orders-z", "uid": "orders"},
				}, nil
			case strings.Contains(cypher, "n.resource_id = $name"):
				return []map[string]any{
					{"id": "cloud:a-exact", "labels": []any{"CloudResource"}, "name": "orders-z", "resource_id": "orders"},
				}, nil
			case strings.Contains(cypher, "n.name STARTS WITH $name"):
				return []map[string]any{
					{"id": "cloud:prefix-b", "labels": []any{"CloudResource"}, "name": "orders-b", "repo_id": "repo-1"},
					{"id": "cloud:prefix-a", "labels": []any{"CloudResource"}, "name": "orders-a", "repo_id": "repo-1"},
					// Duplicate of exact match must stay in exact tier and not repeat.
					{"id": "cloud:z-exact", "labels": []any{"CloudResource"}, "name": "orders-z", "uid": "orders"},
				}, nil
			case strings.Contains(cypher, "MATCH (repo:Repository) WHERE repo.id IN $repo_ids"):
				return []map[string]any{{"repo_id": "repo-1", "repo_name": "repo-one"}}, nil
			default:
				return nil, nil
			}
		}},
		Profile: querycontract.ProfileLocalAuthoritative,
	}

	rec := doCloudResourceResolve(handler, `{"name":"orders","type":"cloud_resource","limit":10}`, allScopesContext(context.Background()))
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
	}
	assertNoCypherCallToken(t, seen)

	body := testutil.DecodeResponseBody(t, rec)
	entities := body["entities"].([]any)
	wantOrder := []string{"cloud:a-exact", "cloud:z-exact", "cloud:prefix-a", "cloud:prefix-b"}
	if len(entities) != len(wantOrder) {
		t.Fatalf("len(entities) = %d, want %d (%#v)", len(entities), len(wantOrder), entities)
	}
	for i, wantID := range wantOrder {
		gotID := entities[i].(map[string]any)["id"]
		if gotID != wantID {
			t.Fatalf("entities[%d].id = %#v, want %q (full order=%#v)", i, gotID, wantID, entities)
		}
	}
}

func TestResolveEntityCloudResourceScopedAuthAndLegacyKeyExclusion(t *testing.T) {
	t.Parallel()

	t.Run("empty_access_fails_closed_without_graph_query", func(t *testing.T) {
		t.Parallel()
		called := false
		handler := &Handler{
			GraphBackend: querycontract.GraphBackendNeo4j,
			Neo4j: graph.FakeGraphReader{RunFn: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
				called = true
				return []map[string]any{{"id": "cloud:secret", "name": "orders-db"}}, nil
			}},
			Profile: querycontract.ProfileLocalAuthoritative,
		}
		grantless := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{Mode: auth.AuthModeScoped})
		rec := doCloudResourceResolve(handler, `{"name":"orders-db","type":"cloud_resource"}`, grantless)
		if got, want := rec.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
		}
		if called {
			t.Fatal("grantless caller reached Neo4j; must fail closed before querying")
		}
		body := testutil.DecodeResponseBody(t, rec)
		if entities := body["entities"].([]any); len(entities) != 0 {
			t.Fatalf("entities = %#v, want empty", entities)
		}
	})

	t.Run("scoped_neo4j_uses_list_exists_and_excludes_appsync_key", func(t *testing.T) {
		t.Parallel()
		var queries []string
		handler := &Handler{
			GraphBackend: querycontract.GraphBackendNeo4j,
			Neo4j: graph.FakeGraphReader{RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
				queries = append(queries, cypher)
				if !strings.Contains(cypher, "coalesce(n.resource_type, '') <> 'aws_appsync_api_key'") ||
					!strings.Contains(cypher, "coalesce(n.data_type, '') <> 'aws_appsync_api_key'") {
					t.Fatalf("missing legacy aws_appsync_api_key exclusion:\n%s", cypher)
				}
				if !strings.Contains(cypher, "EXISTS { MATCH (n)<-[:USES]-(scopeUsesInstance:WorkloadInstance) WHERE scopeUsesInstance.repo_id IN $scope_grants }") {
					t.Fatalf("Neo4j scoped query missing USES list-EXISTS scope predicate:\n%s", cypher)
				}
				if grants, ok := params["scope_grants"].([]string); !ok || len(grants) != 1 || grants[0] != "repo-team-a" {
					t.Fatalf("params[scope_grants] = %#v, want [repo-team-a]", params["scope_grants"])
				}
				return nil, nil
			}},
			Profile: querycontract.ProfileLocalAuthoritative,
		}
		scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
			Mode:                 auth.AuthModeScoped,
			AllowedRepositoryIDs: []string{"repo-team-a"},
		})
		rec := doCloudResourceResolve(handler, `{"name":"orders-db","type":"cloud_resource"}`, scopedCtx)
		if got, want := rec.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
		}
		if len(queries) == 0 {
			t.Fatal("expected Neo4j queries to run for scoped caller")
		}
		assertNoCypherCallToken(t, queries)
	})

	t.Run("scoped_nornicdb_uses_inline_map_disjunction", func(t *testing.T) {
		t.Parallel()
		var queries []string
		handler := &Handler{
			GraphBackend: querycontract.GraphBackendNornicDB,
			Neo4j: graph.FakeGraphReader{RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
				queries = append(queries, cypher)
				if strings.Contains(cypher, "EXISTS { MATCH (n)<-[:USES]") {
					t.Fatalf("NornicDB query must not use backward list-EXISTS:\n%s", cypher)
				}
				if !strings.Contains(cypher, "(n)<-[:USES]-(:WorkloadInstance {repo_id:$scope_grant_0})") {
					t.Fatalf("NornicDB scoped query missing inline-map USES disjunction:\n%s", cypher)
				}
				if got, want := params["scope_grant_0"], "repo-team-a"; got != want {
					t.Fatalf("params[scope_grant_0] = %#v, want %q", got, want)
				}
				return nil, nil
			}},
			Profile: querycontract.ProfileLocalAuthoritative,
		}
		scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
			Mode:                 auth.AuthModeScoped,
			AllowedRepositoryIDs: []string{"repo-team-a"},
		})
		rec := doCloudResourceResolve(handler, `{"name":"orders-db","type":"cloud_resource"}`, scopedCtx)
		if got, want := rec.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
		}
		if len(queries) == 0 {
			t.Fatal("expected NornicDB queries to run for scoped caller")
		}
		assertNoCypherCallToken(t, queries)
	})
}

func TestResolveEntityCloudResourceWithRepoIDFiltersToRepository(t *testing.T) {
	t.Parallel()

	var seen []string
	handler := &Handler{
		GraphBackend: querycontract.GraphBackendNeo4j,
		Neo4j: graph.FakeGraphReader{RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
			seen = append(seen, cypher)
			if strings.Contains(cypher, "MATCH (n:CloudResource)") {
				if got, want := params["repo_id"], "repository:r_orders"; got != want {
					t.Fatalf("params[repo_id] = %#v, want %q", got, want)
				}
				if !strings.Contains(cypher, "scopeUsesInstance.repo_id = $repo_id") || !strings.Contains(cypher, "n.repo_id = $repo_id") {
					t.Fatalf("repo-scoped CloudResource query missing repo_id intersection:\n%s", cypher)
				}
			}
			return nil, nil
		}},
		Content: content.FakePortContentStore{
			Repositories: []querycontract.RepositoryCatalogEntry{
				{ID: "repository:r_orders", Name: "orders"},
			},
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}

	rec := doCloudResourceResolve(handler, `{"name":"orders-db","type":"cloud_resource","repo_id":"orders"}`, allScopesContext(context.Background()))
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
	}
	assertNoCypherCallToken(t, seen)
}

func TestResolveEntityCloudResourceGraphUnavailableReturns503(t *testing.T) {
	t.Parallel()

	handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative}
	rec := doCloudResourceResolve(handler, `{"name":"orders-db","type":"cloud_resource"}`, allScopesContext(context.Background()))
	if got, want := rec.Code, http.StatusServiceUnavailable; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
	}
}

func TestResolveEntityNameFirstIncludesCloudResourceWithDeterministicRanking(t *testing.T) {
	t.Parallel()

	var seen []string
	fake := graph.FakeGraphReader{RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
		seen = append(seen, cypher)
		switch {
		case strings.Contains(cypher, "MATCH (r:Repository)"):
			return []map[string]any{{"id": "repository:r_orders", "name": "orders"}}, nil
		case strings.Contains(cypher, "MATCH (w:Workload)"):
			return []map[string]any{{"id": "workload:orders", "labels": []any{"Workload"}, "name": "orders"}}, nil
		case strings.Contains(cypher, "MATCH (p:Package)"):
			return []map[string]any{{"package_id": "pkg:npm:orders", "ecosystem": "npm", "normalized_name": "orders"}}, nil
		case strings.Contains(cypher, "MATCH (n:CloudResource)") && strings.Contains(cypher, "n.name = $name"):
			return []map[string]any{{
				"id":            "cloud:aws:123:us-east-1:aws_rds_instance:orders",
				"labels":        []any{"CloudResource"},
				"name":          "orders",
				"resource_id":   "orders",
				"arn":           "arn:aws:rds:us-east-1:123:db:orders",
				"resource_type": "aws_rds_instance",
				"provider":      "aws",
			}}, nil
		case strings.Contains(cypher, "MATCH (n:CloudResource)") && strings.Contains(cypher, "n.resource_id = $name"):
			// Exact match without repo_id and name="orders-z" sorts AFTER the
			// repo-affiliated prefix match ("orders-a", repo_id="repo-1") under
			// both alphabetical ID tie-break and repo affinity; only the
			// resolveRank tier penalty keeps exact ahead of prefix.
			return []map[string]any{{
				"id":            "cloud:aws:123:us-east-1:aws_rds_instance:orders-z",
				"labels":        []any{"CloudResource"},
				"name":          "orders-z",
				"resource_id":   "orders",
				"resource_type": "aws_rds_instance",
				"provider":      "aws",
			}}, nil
		case strings.Contains(cypher, "MATCH (n:CloudResource)") && strings.Contains(cypher, "n.name STARTS WITH $name"):
			return []map[string]any{
				{
					"id":          "cloud:aws:123:us-east-1:aws_rds_instance:orders-a",
					"labels":      []any{"CloudResource"},
					"name":        "orders-a",
					"resource_id": "orders-a",
					"provider":    "aws",
					"repo_id":     "repo-1",
				},
				{
					"id":          "cloud:aws:123:us-east-1:aws_rds_instance:orders-replica",
					"labels":      []any{"CloudResource"},
					"name":        "orders-replica",
					"resource_id": "orders-replica",
					"provider":    "aws",
				},
			}, nil
		case strings.Contains(cypher, "MATCH (n:CloudResource)"):
			return nil, nil
		case strings.Contains(cypher, "MATCH (repo:Repository) WHERE repo.id IN $repo_ids"):
			return []map[string]any{{"repo_id": "repo-1", "repo_name": "repo-one"}}, nil
		default:
			t.Fatalf("unexpected name-first query:\n%s", cypher)
			return nil, nil
		}
	}}
	store := &nameFirstContentStore{rows: []querycontract.EntityContent{
		{EntityID: "content-entity:tf-orders", EntityName: "orders", EntityType: "TerraformBlock", RepoID: "repo-1", RelativePath: "main.tf"},
		{EntityID: "content-entity:fn-orders", EntityName: "orders", EntityType: "Function", RepoID: "repo-1", RelativePath: "orders.go"},
	}}
	handler := &Handler{
		GraphBackend: querycontract.GraphBackendNeo4j,
		Neo4j:        fake,
		Content:      store,
		Profile:      querycontract.ProfileLocalAuthoritative,
	}

	rec := doCloudResourceResolve(handler, `{"name":"orders","limit":10}`, allScopesContext(context.Background()))
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
	}
	assertNoCypherCallToken(t, seen)

	entities := decodeNameFirstEntities(t, rec)
	wantIDs := []string{
		"repository:r_orders",
		"workload:orders",
		"cloud:aws:123:us-east-1:aws_rds_instance:orders",
		"cloud:aws:123:us-east-1:aws_rds_instance:orders-z",
		"cloud:aws:123:us-east-1:aws_rds_instance:orders-a",
		"cloud:aws:123:us-east-1:aws_rds_instance:orders-replica",
		"content-entity:tf-orders",
	}
	if len(entities) < len(wantIDs) {
		t.Fatalf("len(entities) = %d, want >= %d (%#v)", len(entities), len(wantIDs), entities)
	}
	for i, wantID := range wantIDs {
		row := entities[i].(map[string]any)
		if got := row["id"]; got != wantID {
			t.Fatalf("entities[%d].id = %#v, want %q (all=%#v)", i, got, wantID, entities)
		}
		if _, leaked := row["_match_tier"]; leaked {
			t.Fatalf("entities[%d] leaked internal _match_tier: %#v", i, row)
		}
	}
	crExact := entities[2].(map[string]any)
	if got := crExact["kind"]; got != "cloud_resource" {
		t.Fatalf("crExact.kind = %#v, want cloud_resource", got)
	}
	next := crExact["next_selector"].(map[string]any)
	if next["argument"] != "resource_id" || next["value"] != "cloud:aws:123:us-east-1:aws_rds_instance:orders" {
		t.Fatalf("crExact.next_selector = %#v, want resource_id selector", next)
	}
}

func TestResolveEntityCloudResourceBlankNameOrderingAndNegativeLimitGuard(t *testing.T) {
	t.Parallel()

	var seenCyphers []string
	var seenLimits []any
	handler := &Handler{
		GraphBackend: querycontract.GraphBackendNeo4j,
		Neo4j: graph.FakeGraphReader{RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
			seenCyphers = append(seenCyphers, cypher)
			seenLimits = append(seenLimits, params["limit"])
			if strings.Contains(cypher, "n.resource_id STARTS WITH $name") {
				return []map[string]any{
					{"id": "cloud:z-blank", "name": "", "resource_id": "orders-zeta"},
					{"id": "cloud:m-arn", "name": "", "resource_id": "", "arn": "orders-mid"},
				}, nil
			}
			if strings.Contains(cypher, "n.name STARTS WITH $name") {
				return []map[string]any{
					{"id": "cloud:a-named", "name": "orders-alpha", "resource_id": "orders-alpha"},
				}, nil
			}
			return nil, nil
		}},
		Profile: querycontract.ProfileLocalAuthoritative,
	}

	entities, err := handler.ResolveCloudResourceEntities(allScopesContext(context.Background()), "orders", "", 10)
	if err != nil {
		t.Fatalf("ResolveCloudResourceEntities() error = %v", err)
	}
	wantOrder := []string{"cloud:a-named", "cloud:m-arn", "cloud:z-blank"}
	if len(entities) != len(wantOrder) {
		t.Fatalf("len(entities) = %d, want %d (%#v)", len(entities), len(wantOrder), entities)
	}
	for i, wantID := range wantOrder {
		if got := entities[i]["id"]; got != wantID {
			t.Fatalf("entities[%d].id = %#v, want %q", i, got, wantID)
		}
	}
	for _, cypher := range seenCyphers {
		if strings.Contains(cypher, "labels(n) AS labels") {
			t.Fatalf("cloudResourceReturnProjection should not project unused labels(n):\n%s", cypher)
		}
		if strings.Contains(cypher, "ORDER BY coalesce(n.name, n.resource_id") {
			t.Fatalf("ORDER BY coalesce(n.name, ...) defeats index ordering:\n%s", cypher)
		}
		if strings.Contains(cypher, "ORDER BY CASE") {
			t.Fatalf("ORDER BY CASE defeats RANGE index ordering and forces full prefix scan/sort:\n%s", cypher)
		}
		if !strings.Contains(cypher, "ORDER BY n.") || !strings.Contains(cypher, " ASC\nLIMIT $limit") {
			t.Fatalf("seek query must use index-backed ORDER BY n.<prop> ASC LIMIT $limit:\n%s", cypher)
		}
	}

	seenLimits = nil
	if _, err := handler.ResolveCloudResourceEntities(allScopesContext(context.Background()), "orders", "", -5); err != nil {
		t.Fatalf("ResolveCloudResourceEntities(limit=-5) error = %v", err)
	}
	for _, lim := range seenLimits {
		if v, ok := lim.(int); ok && v < 0 {
			t.Fatalf("negative limit %d leaked to Cypher params", v)
		}
	}
}

func TestResolveEntityCloudResourceShortNameSkipsPrefixAndFulltext(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name            string
		query           string
		withFulltext    bool
		directCall      bool
		exactHitID      string
		wantBroadSearch bool
	}{
		{name: "one_char_runs_exact_only", query: "a", exactHitID: "cloud:exact-a"},
		{name: "two_chars_with_ready_fulltext_runs_exact_only", query: "ab", withFulltext: true, exactHitID: "cloud:exact-ab"},
		{name: "padded_two_chars_direct_runs_exact_only", query: " ab ", withFulltext: true, directCall: true},
		{name: "two_multibyte_runes_runs_exact_only", query: "😀😀", withFulltext: true},
		{name: "three_chars_boundary_allows_prefix_and_fulltext", query: "abc", withFulltext: true, wantBroadSearch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var seen []string
			handler := &Handler{
				GraphBackend: querycontract.GraphBackendNeo4j,
				Neo4j: graph.FakeGraphReader{RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
					seen = append(seen, cypher)
					if tc.exactHitID != "" && strings.Contains(cypher, "n.name = $name") {
						return []map[string]any{{"id": tc.exactHitID, "name": tc.query}}, nil
					}
					return nil, nil
				}},
				Profile: querycontract.ProfileLocalAuthoritative,
			}
			if tc.withFulltext {
				handler.InfraSearchKey = newReadyCloudResourceFulltextReader(t, true)
			}

			var gotIDs []string
			if tc.directCall {
				entities, err := handler.ResolveCloudResourceEntities(allScopesContext(context.Background()), tc.query, "", 5)
				if err != nil {
					t.Fatalf("ResolveCloudResourceEntities() error = %v", err)
				}
				for _, e := range entities {
					gotIDs = append(gotIDs, e["id"].(string))
				}
			} else {
				rec := doCloudResourceResolve(handler, `{"name":"`+tc.query+`","type":"cloud_resource","limit":5}`, allScopesContext(context.Background()))
				if got, want := rec.Code, http.StatusOK; got != want {
					t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
				}
				body := testutil.DecodeResponseBody(t, rec)
				for _, raw := range body["entities"].([]any) {
					gotIDs = append(gotIDs, raw.(map[string]any)["id"].(string))
				}
			}

			if tc.exactHitID != "" {
				if len(gotIDs) != 1 || gotIDs[0] != tc.exactHitID {
					t.Fatalf("entities = %v, want [%s]", gotIDs, tc.exactHitID)
				}
			}

			var sawPrefix, sawUIDPrefix, sawFulltext bool
			var exactCount, prefixCount int
			for _, q := range seen {
				if strings.Contains(q, "STARTS WITH") {
					sawPrefix = true
				}
				if strings.Contains(q, "n.uid STARTS WITH $name") {
					sawUIDPrefix = true
				}
				if strings.Contains(q, "db.index.fulltext.queryNodes") {
					sawFulltext = true
				}
				for _, prop := range []string{"uid", "arn", "resource_id", "name"} {
					if strings.Contains(q, "n."+prop+" = $name") {
						exactCount++
					}
					if strings.Contains(q, "n."+prop+" STARTS WITH $name") {
						prefixCount++
					}
				}
			}
			if exactCount != 4 {
				t.Fatalf("exact seek count = %d, want 4", exactCount)
			}
			wantPrefixCount := 0
			if tc.wantBroadSearch {
				wantPrefixCount = 4
			}
			if prefixCount != wantPrefixCount {
				t.Fatalf("prefix seek count = %d, want %d (queries=%v)", prefixCount, wantPrefixCount, seen)
			}
			if sawPrefix != tc.wantBroadSearch {
				t.Fatalf("sawPrefix = %v, want %v (queries=%v)", sawPrefix, tc.wantBroadSearch, seen)
			}
			if sawUIDPrefix != tc.wantBroadSearch {
				t.Fatalf("sawUIDPrefix = %v, want %v (queries=%v)", sawUIDPrefix, tc.wantBroadSearch, seen)
			}
			if sawFulltext != tc.wantBroadSearch {
				t.Fatalf("sawFulltext = %v, want %v (queries=%v)", sawFulltext, tc.wantBroadSearch, seen)
			}
		})
	}
}

func TestResolveEntityCloudResourceEverySeekUsesIndexBackedOrder(t *testing.T) {
	t.Parallel()

	var seen []string
	handler := &Handler{
		GraphBackend: querycontract.GraphBackendNeo4j,
		Neo4j: graph.FakeGraphReader{RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			seen = append(seen, cypher)
			return nil, nil
		}},
		Profile: querycontract.ProfileLocalAuthoritative,
	}

	scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repo-team-a"},
	})
	for _, ctx := range []context.Context{allScopesContext(context.Background()), scopedCtx} {
		seen = nil
		rec := doCloudResourceResolve(handler, `{"name":"aws-orders","type":"cloud_resource","limit":10}`, ctx)
		if got, want := rec.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
		}
		if len(seen) != 8 {
			t.Fatalf("seek query count = %d, want 8 (4 exact + 4 prefix)", len(seen))
		}
		wantOrder := []struct {
			predicate string
			orderBy   string
		}{
			{"n.uid = $name", "ORDER BY n.uid ASC\nLIMIT $limit"},
			{"n.arn = $name", "ORDER BY n.arn ASC\nLIMIT $limit"},
			{"n.resource_id = $name", "ORDER BY n.resource_id ASC\nLIMIT $limit"},
			{"n.name = $name", "ORDER BY n.name ASC\nLIMIT $limit"},
			{"n.name STARTS WITH $name", "ORDER BY n.name ASC\nLIMIT $limit"},
			{"n.resource_id STARTS WITH $name", "ORDER BY n.resource_id ASC\nLIMIT $limit"},
			{"n.arn STARTS WITH $name", "ORDER BY n.arn ASC\nLIMIT $limit"},
			{"n.uid STARTS WITH $name", "ORDER BY n.uid ASC\nLIMIT $limit"},
		}
		for i, want := range wantOrder {
			q := seen[i]
			if strings.Contains(q, "ORDER BY CASE") {
				t.Fatalf("query[%d] contains ORDER BY CASE:\n%s", i, q)
			}
			if !strings.Contains(q, want.predicate) {
				t.Fatalf("query[%d] missing predicate %q:\n%s", i, want.predicate, q)
			}
			if !strings.Contains(q, want.orderBy) {
				t.Fatalf("query[%d] missing index-ordered %q:\n%s", i, want.orderBy, q)
			}
		}
	}
}

func TestResolveEntityCloudResourceUIDPrefixHonorsScopeAndFloor(t *testing.T) {
	t.Parallel()

	newHandler := func() *Handler {
		return &Handler{
			GraphBackend: querycontract.GraphBackendNeo4j,
			Neo4j: graph.FakeGraphReader{RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
				if !strings.Contains(cypher, "n.uid STARTS WITH $name") {
					return nil, nil
				}
				if !strings.Contains(cypher, "ORDER BY n.uid ASC\nLIMIT $limit") {
					t.Fatalf("UID prefix query missing ORDER BY n.uid ASC LIMIT $limit:\n%s", cypher)
				}
				const seededUID = "aws:123456789012:us-east-1:aws_rds_instance:orders"
				wantPrefix, _ := params["name"].(string)
				if !strings.HasPrefix(seededUID, wantPrefix) {
					return nil, nil
				}
				if grants, ok := params["scope_grants"].([]string); ok {
					allowed := false
					for _, g := range grants {
						if g == "repo-orders" {
							allowed = true
						}
					}
					if !allowed {
						return nil, nil
					}
				}
				return []map[string]any{{
					"id":            "aws:123456789012:us-east-1:aws_rds_instance:orders",
					"name":          "orders-db",
					"resource_id":   "orders-db",
					"resource_type": "aws_rds_instance",
					"provider":      "aws",
					"repo_id":       "repo-orders",
				}}, nil
			}},
			Profile: querycontract.ProfileLocalAuthoritative,
		}
	}

	t.Run("all_scopes_resolves_uid_prefix", func(t *testing.T) {
		t.Parallel()
		rec := doCloudResourceResolve(newHandler(), `{"name":"aws:1234","type":"cloud_resource","limit":5}`, allScopesContext(context.Background()))
		if got, want := rec.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
		}
		body := testutil.DecodeResponseBody(t, rec)
		entities := body["entities"].([]any)
		if len(entities) != 1 || entities[0].(map[string]any)["id"] != "aws:123456789012:us-east-1:aws_rds_instance:orders" {
			t.Fatalf("entities = %#v, want UID prefix match", entities)
		}
	})

	t.Run("scoped_authorized_resolves_and_unauthorized_excludes", func(t *testing.T) {
		t.Parallel()
		authorizedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
			Mode:                 auth.AuthModeScoped,
			AllowedRepositoryIDs: []string{"repo-orders"},
		})
		rec := doCloudResourceResolve(newHandler(), `{"name":"aws:1234","type":"cloud_resource","limit":5}`, authorizedCtx)
		if got, want := rec.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d", got, want)
		}
		if entities := testutil.DecodeResponseBody(t, rec)["entities"].([]any); len(entities) != 1 {
			t.Fatalf("authorized entities = %#v, want 1", entities)
		}

		unauthorizedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
			Mode:                 auth.AuthModeScoped,
			AllowedRepositoryIDs: []string{"repo-other"},
		})
		rec = doCloudResourceResolve(newHandler(), `{"name":"aws:1234","type":"cloud_resource","limit":5}`, unauthorizedCtx)
		if got, want := rec.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d", got, want)
		}
		if entities := testutil.DecodeResponseBody(t, rec)["entities"].([]any); len(entities) != 0 {
			t.Fatalf("unauthorized entities = %#v, want 0", entities)
		}
	})

	t.Run("two_rune_prefix_skips_uid_prefix_seek", func(t *testing.T) {
		t.Parallel()
		rec := doCloudResourceResolve(newHandler(), `{"name":"aw","type":"cloud_resource","limit":5}`, allScopesContext(context.Background()))
		if got, want := rec.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d", got, want)
		}
		if entities := testutil.DecodeResponseBody(t, rec)["entities"].([]any); len(entities) != 0 {
			t.Fatalf("two-rune query entities = %#v, want 0 (prefix skipped below 3 runes)", entities)
		}
	})
}

func TestBuildCloudResourceSeekQueryRejectsUnsupportedPropertyOrOperator(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		property string
		operator string
	}{
		{name: "unsupported_property", property: "region", operator: "="},
		{name: "unsupported_operator", property: "name", operator: "CONTAINS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			defer func() {
				if recover() == nil {
					t.Fatalf("BuildCloudResourceSeekQuery(%q, %q) did not panic", tc.property, tc.operator)
				}
			}()
			BuildCloudResourceSeekQuery(tc.property, tc.operator, "")
		})
	}
}
