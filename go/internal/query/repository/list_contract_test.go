// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

func TestListRepositoriesReturnsBoundedEnvelopeFromContentCatalog(t *testing.T) {
	t.Parallel()

	handler := &Handler{
		Content: content.FakePortContentStore{
			Repositories: []querycontract.RepositoryCatalogEntry{
				{ID: "repository:one", Name: "one"},
				{ID: "repository:two", Name: "two"},
				{ID: "repository:three", Name: "three"},
			},
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories?limit=2", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()

	handler.listRepositories(rec, req)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
	}
	var envelope querycontract.ResponseEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}
	data, ok := envelope.Data.(map[string]any)
	if !ok {
		t.Fatalf("envelope data type = %T, want map", envelope.Data)
	}
	repositories, ok := data["repositories"].([]any)
	if !ok || len(repositories) != 2 {
		t.Fatalf("repositories = %#v, want two rows", data["repositories"])
	}
	if got, want := data["limit"], float64(2); got != want {
		t.Fatalf("limit = %#v, want %#v", got, want)
	}
	if got, want := data["truncated"], true; got != want {
		t.Fatalf("truncated = %#v, want %#v", got, want)
	}
	if envelope.Truth == nil || envelope.Truth.Capability != "platform_impact.context_overview" {
		t.Fatalf("truth = %#v, want context overview truth", envelope.Truth)
	}
}

// TestListRepositoriesTotalIsIndependentOfPageSize asserts that the response
// carries a "total" field reflecting the full repository count, not the page
// slice length. This is the regression guard for issue #3392: previously the
// only count in the response was the page-slice length, so a limit=1 request
// always returned count=1 instead of the true total.
func TestListRepositoriesTotalIsIndependentOfPageSize(t *testing.T) {
	t.Parallel()

	// Content store has three repositories; request only one per page.
	handler := &Handler{
		Content: content.FakePortContentStore{
			Repositories: []querycontract.RepositoryCatalogEntry{
				{ID: "repository:one", Name: "one"},
				{ID: "repository:two", Name: "two"},
				{ID: "repository:three", Name: "three"},
			},
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories?limit=1&offset=0", nil)
	rec := httptest.NewRecorder()

	handler.listRepositories(rec, req)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body=%s", got, want, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	// count reflects the page slice (1 item returned).
	if got, want := body["count"], float64(1); got != want {
		t.Fatalf("count = %#v, want %#v (page slice length)", got, want)
	}
	// total must reflect all three repositories regardless of page size.
	if got, want := body["total"], float64(3); got != want {
		t.Fatalf("total = %#v, want %#v (true repository count independent of page)", got, want)
	}
	if got, want := body["next_offset"], float64(1); got != want {
		t.Fatalf("next_offset = %#v, want %#v", got, want)
	}
	pg, ok := body["pagination"].(map[string]any)
	if !ok {
		t.Fatalf("pagination = %#v, want object", body["pagination"])
	}
	if got, want := pg["mode"], "offset"; got != want {
		t.Fatalf("pagination.mode = %#v, want offset", got)
	}
	if got, want := pg["total_count"], float64(3); got != want {
		t.Fatalf("pagination.total_count = %#v, want 3", got)
	}
	if got, want := pg["has_more"], true; got != want {
		t.Fatalf("pagination.has_more = %#v, want true", got)
	}
}

// isRepositoryCountCypher reports whether a Cypher string is the bounded count
// query emitted by queryRepositoryTotal. Test fakes use this to dispatch the
// count response separately from the page response.
func isRepositoryCountCypher(cypher string) bool {
	return strings.Contains(cypher, "RETURN count(r) AS total")
}

// TestListRepositoriesTotalFromGraphIsIndependentOfPageSize asserts that when
// the graph backend is present the response total reflects a true COUNT query,
// not the page slice. The fake graph returns two rows for the page query and a
// separate count row for the total query.
func TestListRepositoriesTotalFromGraphIsIndependentOfPageSize(t *testing.T) {
	t.Parallel()

	pageRows := []map[string]any{
		{"id": "repository:alpha", "name": "alpha", "path": "", "local_path": "", "remote_url": "", "repo_slug": "", "has_remote": false, "is_dependency": false},
	}
	// The graph has 42 repositories in total; the page limit is 1.
	graph := graph.FakeGraphReader{
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			if isRepositoryCountCypher(cypher) {
				return []map[string]any{{"total": int64(42)}}, nil
			}
			return pageRows, nil
		},
	}
	handler := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories?limit=1&offset=0", nil)
	rec := httptest.NewRecorder()

	handler.listRepositories(rec, req)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body=%s", got, want, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if got, want := body["count"], float64(1); got != want {
		t.Fatalf("count = %#v, want %#v (page slice)", got, want)
	}
	if got, want := body["total"], float64(42); got != want {
		t.Fatalf("total = %#v, want %#v (graph total independent of page)", got, want)
	}
}

// presenceContentStore adds the optional entity-type presence port to the
// shared content double so the role summary can read infra families.
type presenceContentStore struct {
	content.FakePortContentStore
	types    map[string][]string
	err      error
	gotTypes []string
}

func (s *presenceContentStore) RepositoryEntityTypePresence(_ context.Context, repoIDs, entityTypes []string) (map[string][]string, error) {
	s.gotTypes = entityTypes
	if s.err != nil {
		return nil, s.err
	}
	out := map[string][]string{}
	for _, id := range repoIDs {
		if types, ok := s.types[id]; ok {
			out[id] = types
		}
	}
	return out, nil
}

// roleListReader fakes the graph reads behind a full repository list page
// with role summary rows. workloadErr fails the workload-count read.
func roleListReader(workloadErr error) graph.FakeRepoGraphReader {
	return graph.FakeRepoGraphReader{
		RunSingleFn: func(context.Context, string, map[string]any) (map[string]any, error) {
			return map[string]any{"total": int64(4)}, nil
		},
		RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "(s:Repository)-[:DEPENDS_ON]->(t:Repository)"):
				return dependencyEdgeRowsForRead(cypher, []map[string]any{
					{"source_id": "repository:svc", "target_id": "repository:lib"},
				}), nil
			case strings.Contains(cypher, "workload_count"):
				if workloadErr != nil {
					return nil, workloadErr
				}
				if _, ok := params["repo_ids"].([]string); !ok {
					return nil, errors.New("repo_ids not bound")
				}
				return []map[string]any{{"repo_id": "repository:svc", "workload_count": int64(2)}}, nil
			case strings.Contains(cypher, "platform_type"):
				return []map[string]any{
					{"repo_id": "repository:svc", "platform_type": "kubernetes"},
					{"repo_id": "repository:svc", "platform_type": "ecs"},
				}, nil
			case strings.Contains(cypher, "MATCH (r:Repository)"):
				return []map[string]any{
					{"id": "repository:iac", "name": "iac"},
					{"id": "repository:lib", "name": "lib"},
					{"id": "repository:plain", "name": "plain"},
					{"id": "repository:svc", "name": "svc"},
				}, nil
			default:
				return nil, nil
			}
		},
	}
}

func listRoleRows(t *testing.T, handler *Handler, target string) (map[string]map[string]any, []any) {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.listRepositories(rec, httptest.NewRequest(http.MethodGet, target, nil))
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
	reasons, _ := body["partial_reasons"].([]any)
	return rows, reasons
}

// TestListRepositoriesEmitsRoleSummary proves every full graph row carries
// role, workload_count, platforms, and infra_families, covering all four
// roles, and that the infra read asks for the canonical infrastructure types.
func TestListRepositoriesEmitsRoleSummary(t *testing.T) {
	t.Parallel()

	store := &presenceContentStore{types: map[string][]string{
		"repository:iac": {"TerraformResource"},
		"repository:svc": {"K8sResource", "HelmChart"},
	}}
	handler := &Handler{Neo4j: roleListReader(nil), Content: store, Profile: querycontract.ProfileLocalAuthoritative}
	rows, reasons := listRoleRows(t, handler, "/api/v0/repositories?limit=10")

	want := map[string]struct {
		role      string
		workloads float64
		platforms []any
		families  []any
	}{
		"repository:svc":   {repositoryRoleService, 2, []any{"ecs", "kubernetes"}, []any{"helm"}},
		"repository:iac":   {repositoryRoleIaC, 0, []any{}, []any{"terraform"}},
		"repository:lib":   {repositoryRoleLibrary, 0, []any{}, []any{}},
		"repository:plain": {repositoryRoleRepository, 0, []any{}, []any{}},
	}
	for id, w := range want {
		row := rows[id]
		if row["role"] != w.role || row["workload_count"] != w.workloads ||
			!reflect.DeepEqual(row["platforms"], w.platforms) || !reflect.DeepEqual(row["infra_families"], w.families) {
			t.Errorf("%s = role %v workloads %v platforms %v families %v, want %+v",
				id, row["role"], row["workload_count"], row["platforms"], row["infra_families"], w)
		}
	}
	if testutilAnyContains(reasons, repositoryRoleSummaryIncompleteReason) {
		t.Errorf("partial_reasons = %v, want no role-summary reason on a complete read", reasons)
	}
	if !reflect.DeepEqual(store.gotTypes, InfrastructureEntityTypes) {
		t.Errorf("infra read asked for %v, want InfrastructureEntityTypes", store.gotTypes)
	}

	// The compact projection ships none of the role fields and never reads them.
	compactStore := &presenceContentStore{}
	handler = &Handler{Neo4j: roleListReader(errors.New("role read must not run")), Content: compactStore, Profile: querycontract.ProfileLocalAuthoritative}
	rows, reasons = listRoleRows(t, handler, "/api/v0/repositories?limit=10&projection=compact")
	for id, row := range rows {
		for _, key := range []string{"role", "workload_count", "platforms", "infra_families", "group_key"} {
			if _, ok := row[key]; ok {
				t.Errorf("compact %s carries %s", id, key)
			}
		}
	}
	if testutilAnyContains(reasons, repositoryRoleSummaryIncompleteReason) || compactStore.gotTypes != nil {
		t.Errorf("compact page read the role summary: reasons=%v types=%v", reasons, compactStore.gotTypes)
	}
}

// TestListRepositoriesRoleSummaryDegradesHonestly proves a failed
// workload-count read, a failed infra read, and a content store without the
// presence port each keep the page at 200 with every row present and add
// repository_role_summary_incomplete, and that the content-only path (no
// graph) emits the same fields with the same disclosure.
func TestListRepositoriesRoleSummaryDegradesHonestly(t *testing.T) {
	t.Parallel()

	healthy := &presenceContentStore{}
	cases := map[string]*Handler{
		"workload read fails": {Neo4j: roleListReader(errors.New("graph down")), Content: healthy},
		"infra read fails":    {Neo4j: roleListReader(nil), Content: &presenceContentStore{err: errors.New("pg down")}},
		"no presence port":    {Neo4j: roleListReader(nil), Content: content.FakePortContentStore{}},
		"content only": {Content: &presenceContentStore{
			FakePortContentStore: content.FakePortContentStore{Repositories: []querycontract.RepositoryCatalogEntry{{ID: "repository:iac", Name: "iac"}}},
			types:                map[string][]string{"repository:iac": {"TerraformModule"}},
		}},
	}
	for name, handler := range cases {
		handler.Profile = querycontract.ProfileLocalAuthoritative
		rows, reasons := listRoleRows(t, handler, "/api/v0/repositories?limit=10")
		if len(rows) == 0 {
			t.Fatalf("%s: no rows, want the primary rows kept", name)
		}
		if !testutilAnyContains(reasons, repositoryRoleSummaryIncompleteReason) {
			t.Errorf("%s: partial_reasons = %v, want %q", name, reasons, repositoryRoleSummaryIncompleteReason)
		}
		for id, row := range rows {
			for _, key := range []string{"role", "workload_count", "platforms", "infra_families"} {
				if _, ok := row[key]; !ok {
					t.Errorf("%s: %s lacks %s", name, id, key)
				}
			}
		}
		if name == "content only" && rows["repository:iac"]["role"] != repositoryRoleIaC {
			t.Errorf("content only: iac role = %v, want iac from the content infra read", rows["repository:iac"]["role"])
		}
	}
}

func testutilAnyContains(values []any, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
