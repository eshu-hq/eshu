// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

// TestListRepositoriesGroupsByDependencyCluster proves the end-to-end handler
// path: given repos A->B, B->C and isolated D, the list response groups A/B/C
// under one dependency-cluster group_key named for the hub (B: in-degree tie
// with C broken by id, name read from the page row) and leaves D as
// missing_evidence (#12678).
func TestListRepositoriesGroupsByDependencyCluster(t *testing.T) {
	t.Parallel()

	reader := graph.FakeRepoGraphReader{
		RunSingleFn: func(context.Context, string, map[string]any) (map[string]any, error) {
			return map[string]any{"total": int64(4)}, nil
		},
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "(s:Repository)-[:DEPENDS_ON]->(t:Repository)"):
				// dependency-cluster edge pre-pass
				return dependencyEdgeRowsForRead(cypher, []map[string]any{
					{"source_id": "repository:a", "target_id": "repository:b"},
					{"source_id": "repository:b", "target_id": "repository:c"},
				}), nil
			case strings.Contains(cypher, "MATCH (r:Repository)"):
				// page query
				return []map[string]any{
					{"id": "repository:a", "name": "a"},
					{"id": "repository:b", "name": "b"},
					{"id": "repository:c", "name": "c"},
					{"id": "repository:d", "name": "d"},
				}, nil
			default:
				return []map[string]any{{"total": 4}}, nil
			}
		},
	}

	handler := &Handler{Neo4j: reader, Profile: querycontract.ProfileLocalAuthoritative}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories?limit=10", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()

	handler.listRepositories(rec, req)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
	}

	var envelope querycontract.ResponseEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	data := envelope.Data.(map[string]any)
	repositories := data["repositories"].([]any)
	if len(repositories) != 4 {
		t.Fatalf("repositories len = %d, want 4", len(repositories))
	}

	groups := map[string]map[string]string{}
	for _, raw := range repositories {
		repo := raw.(map[string]any)
		groups[querycontract.StringVal(repo, "id")] = map[string]string{
			"source": querycontract.StringVal(repo, "group_source"),
			"key":    querycontract.StringVal(repo, "group_key"),
		}
	}

	for _, id := range []string{"repository:a", "repository:b", "repository:c"} {
		if groups[id]["source"] != repositoryGroupSourceDependencyCluster {
			t.Errorf("%s group_source = %q, want %q", id, groups[id]["source"], repositoryGroupSourceDependencyCluster)
		}
		if groups[id]["key"] != "b" {
			t.Errorf("%s group_key = %q, want b (hub display name)", id, groups[id]["key"])
		}
	}
	if groups["repository:d"]["source"] != repositoryGroupSourceMissing {
		t.Errorf("repository:d group_source = %q, want %q", groups["repository:d"]["source"], repositoryGroupSourceMissing)
	}
}

// TestListRepositoriesScopedDependencyClusterMembership proves a scoped caller
// only sees cluster membership computed from edges within their grant. The edge
// pre-pass query the handler issues must scope both endpoints, so a depender or
// dependency outside the grant cannot pull an in-grant repo into a cross-grant
// cluster.
func TestListRepositoriesScopedDependencyClusterMembership(t *testing.T) {
	t.Parallel()

	var capturedEdgeCypher string
	reader := graph.FakeRepoGraphReader{
		RunSingleFn: func(context.Context, string, map[string]any) (map[string]any, error) {
			return map[string]any{"total": int64(1)}, nil
		},
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "(s:Repository)-[:DEPENDS_ON]->(t:Repository)"):
				capturedEdgeCypher = cypher
				return []map[string]any{}, nil
			case strings.Contains(cypher, "MATCH (r:Repository)"):
				return []map[string]any{{"id": "repository:a", "name": "a"}}, nil
			default:
				return []map[string]any{{"total": 1}}, nil
			}
		},
	}

	handler := &Handler{Neo4j: reader, Profile: querycontract.ProfileLocalAuthoritative}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories?limit=10", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "workspace-a",
		SubjectClass:         "team",
		SubjectIDHash:        "sha256:team-a",
		PolicyRevisionHash:   "sha256:policy",
		AllowedRepositoryIDs: []string{"repository:a"},
	}))
	rec := httptest.NewRecorder()

	handler.listRepositories(rec, req)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
	}
	if capturedEdgeCypher == "" {
		t.Fatal("dependency-cluster edge query was not issued for the scoped caller")
	}
	if !strings.Contains(capturedEdgeCypher, "s.id IN $allowed_repository_ids") ||
		!strings.Contains(capturedEdgeCypher, "t.id IN $allowed_repository_ids") {
		t.Fatalf("scoped edge query does not scope both endpoints to the grant:\n%s", capturedEdgeCypher)
	}
}

// TestRepositoryDependencyClusterHubIsMostDependedOn proves the hub is the
// component member with the most distinct inbound DEPENDS_ON edges: three
// repositories depend on lib, while base has two distinct dependers even
// though one of them repeats its edge. Repeated edges do not inflate
// in-degree, so lib stays the hub.
func TestRepositoryDependencyClusterHubIsMostDependedOn(t *testing.T) {
	t.Parallel()

	edges := []repositoryDependencyEdge{
		{Source: "repository:app1", Target: "repository:lib"},
		{Source: "repository:app2", Target: "repository:lib"},
		{Source: "repository:app3", Target: "repository:lib"},
		{Source: "repository:lib", Target: "repository:base"},
		{Source: "repository:app1", Target: "repository:base"},
		{Source: "repository:app1", Target: "repository:base"},
		{Source: "repository:app1", Target: "repository:base"},
	}
	clusters := buildRepositoryDependencyClusters(edges)
	for id, cluster := range clusters {
		if cluster.HubID != "repository:lib" || cluster.Size != 5 {
			t.Errorf("%s cluster = %#v, want hub repository:lib size 5", id, cluster)
		}
	}
}

// clusterListReader fakes the repository list graph reads for the cluster
// tests: the dependency-edge pre-pass, the hub-name lookup, the role-summary
// reads (empty), and the page query. hubIDs captures the ids the hub lookup
// asked for and hubCypher its statement.
func clusterListReader(edges, page, hubRows []map[string]any, hubIDs *[]string, hubCypher *string) graph.FakeRepoGraphReader {
	return graph.FakeRepoGraphReader{
		RunSingleFn: func(context.Context, string, map[string]any) (map[string]any, error) {
			return map[string]any{"total": int64(len(page))}, nil
		},
		RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "UNWIND $ids AS hub_id"):
				if hubIDs != nil {
					*hubIDs, _ = params["ids"].([]string)
				}
				if hubCypher != nil {
					*hubCypher = cypher
				}
				return hubRows, nil
			case strings.Contains(cypher, "(s:Repository)-[:DEPENDS_ON]->(t:Repository)"):
				return dependencyEdgeRowsForRead(cypher, edges), nil
			case strings.Contains(cypher, "workload_count"), strings.Contains(cypher, "platform_type"):
				return nil, nil
			case strings.Contains(cypher, "MATCH (r:Repository)"):
				return page, nil
			default:
				return nil, nil
			}
		},
	}
}

// listClusterRows runs the list route and returns its rows keyed by id.
func listClusterRows(t *testing.T, reader graph.FakeRepoGraphReader, ctx context.Context) map[string]map[string]any {
	t.Helper()
	handler := &Handler{Neo4j: reader, Profile: querycontract.ProfileLocalAuthoritative}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories?limit=50", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	handler.listRepositories(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	rows := map[string]map[string]any{}
	for _, raw := range body["repositories"].([]any) {
		row := raw.(map[string]any)
		rows[querycontract.StringVal(row, "id")] = row
	}
	return rows
}

// TestListRepositoriesMegaClusterGuard proves a component of exactly
// repositoryDependencyClusterMaxSize members is still grouped as one
// dependency cluster, while one member more falls through to the
// source-backed tiers: the hub to repository_dependency_flag, slugged
// dependents to repo_slug_namespace, a remote-only dependent to
// remote_url_owner, and a bare dependent to missing_evidence. is_dependency
// stays true on the hub either way (#12678).
func TestListRepositoriesMegaClusterGuard(t *testing.T) {
	t.Parallel()

	for _, size := range []int{repositoryDependencyClusterMaxSize, repositoryDependencyClusterMaxSize + 1} {
		edges := []map[string]any{}
		page := []map[string]any{{"id": "repository:core", "name": "core"}}
		for i := 1; i < size; i++ {
			id := fmt.Sprintf("repository:dep-%02d", i)
			row := map[string]any{"id": id, "name": fmt.Sprintf("dep-%02d", i), "repo_slug": fmt.Sprintf("team-x/dep-%02d", i)}
			switch i {
			case 1:
				delete(row, "repo_slug")
			case 2:
				delete(row, "repo_slug")
				row["remote_url"] = "https://example.com/owner-y/dep-02.git"
			}
			page = append(page, row)
			edges = append(edges, map[string]any{"source_id": id, "target_id": "repository:core"})
		}
		rows := listClusterRows(t, clusterListReader(edges, page, nil, nil, nil), context.Background())
		if len(rows) != size {
			t.Fatalf("size %d: rows = %d, want %d", size, len(rows), size)
		}
		if !querycontract.BoolVal(rows["repository:core"], "is_dependency") {
			t.Fatalf("size %d: core is_dependency = false, want true", size)
		}
		if size <= repositoryDependencyClusterMaxSize {
			for id, row := range rows {
				if row["group_source"] != repositoryGroupSourceDependencyCluster || row["group_key"] != "core" {
					t.Errorf("size %d: %s group = %v/%v, want dependency_cluster/core", size, id, row["group_source"], row["group_key"])
				}
			}
			continue
		}
		want := map[string][2]string{
			"repository:core":   {repositoryGroupSourceDependencyFlag, "Dependencies"},
			"repository:dep-01": {repositoryGroupSourceMissing, ""},
			"repository:dep-02": {repositoryGroupSourceRemoteOwner, "Owner Y"},
			"repository:dep-03": {repositoryGroupSourceSlugNamespace, "Team X"},
		}
		for id, w := range want {
			if got := rows[id]; got["group_source"] != w[0] || querycontract.StringVal(got, "group_key") != w[1] {
				t.Errorf("size %d: %s group = %v/%v, want %s/%s", size, id, got["group_source"], got["group_key"], w[0], w[1])
			}
		}
	}
}

// TestListRepositoriesResolvesOffPageHubName proves a hub that is not on the
// returned page gets its display name from one bounded batched lookup that
// asks only for that hub id, and that a scoped caller's lookup carries the
// grant predicate. When the lookup finds no name the key is the hub id with
// its "repository:" prefix stripped, never the raw id.
func TestListRepositoriesResolvesOffPageHubName(t *testing.T) {
	t.Parallel()

	edges := []map[string]any{{"source_id": "repository:app", "target_id": "repository:lib"}}
	page := []map[string]any{{"id": "repository:app", "name": "app"}}

	var ids []string
	hubRows := []map[string]any{{"id": "repository:lib", "name": "shared-lib"}}
	rows := listClusterRows(t, clusterListReader(edges, page, hubRows, &ids, nil), context.Background())
	if got := rows["repository:app"]["group_key"]; got != "shared-lib" {
		t.Fatalf("group_key = %v, want shared-lib (off-page hub name)", got)
	}
	if len(ids) != 1 || ids[0] != "repository:lib" {
		t.Fatalf("hub lookup ids = %v, want [repository:lib]", ids)
	}

	rows = listClusterRows(t, clusterListReader(edges, page, nil, nil, nil), context.Background())
	if got := rows["repository:app"]["group_key"]; got != "lib" {
		t.Fatalf("fallback group_key = %v, want lib (prefix stripped)", got)
	}

	var hubCypher string
	scoped := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "workspace-a",
		SubjectClass:         "team",
		SubjectIDHash:        "sha256:team-a",
		PolicyRevisionHash:   "sha256:policy",
		AllowedRepositoryIDs: []string{"repository:app", "repository:lib"},
	})
	rows = listClusterRows(t, clusterListReader(edges, page, hubRows, nil, &hubCypher), scoped)
	if !strings.Contains(hubCypher, "r.id IN $allowed_repository_ids") {
		t.Fatalf("scoped hub lookup lacks the grant predicate:\n%s", hubCypher)
	}
	if got := rows["repository:app"]["group_key"]; got != "shared-lib" {
		t.Fatalf("scoped group_key = %v, want shared-lib", got)
	}
}
