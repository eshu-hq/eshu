// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

func listOrgStubGraphRows() []map[string]any {
	return []map[string]any{
		{
			"id": "repository:acme-slug", "name": "alpha-service", "path": "/repos/alpha",
			"local_path": "/repos/alpha", "remote_url": "https://github.com/acme/alpha-service",
			"repo_slug": "acme/alpha-service", "has_remote": true, "evidence_source": "projector/canonical",
		},
		{
			"id": "repository:acme-https", "name": "https-only", "path": "/repos/https",
			"local_path": "/repos/https", "remote_url": "https://github.com/Acme/https-only.git",
			"repo_slug": "", "has_remote": true, "evidence_source": "projector/canonical",
		},
		{
			"id": "repository:acme-ssh", "name": "ssh-only", "path": "/repos/ssh",
			"local_path": "/repos/ssh", "remote_url": "git@github.com:acme/ssh-only.git",
			"repo_slug": "", "has_remote": true, "evidence_source": "projector/canonical",
		},
		{
			"id": "repository:acme-labs", "name": "labs-service", "path": "/repos/labs",
			"local_path": "/repos/labs", "remote_url": "https://github.com/acme-labs/labs-service",
			"repo_slug": "acme-labs/labs-service", "has_remote": true, "evidence_source": "projector/canonical",
		},
		{
			"id": "repository:acme-labs-remote", "name": "labs-remote", "path": "/repos/labs-r",
			"local_path": "/repos/labs-r", "remote_url": "git@github.com:acme-labs/labs-remote.git",
			"repo_slug": "", "has_remote": true, "evidence_source": "projector/canonical",
		},
		{
			"id": "repository:other-acme", "name": "acme", "path": "/repos/other-acme",
			"local_path": "/repos/other-acme", "remote_url": "https://github.com/other/acme/",
			"repo_slug": "other/acme", "has_remote": true, "evidence_source": "projector/canonical",
		},
		{
			"id": "repository:stub-ref", "name": "stub-dependency", "path": "",
			"local_path": "", "remote_url": "https://github.com/acme/stub-dependency",
			"repo_slug": "acme/stub-dependency", "has_remote": true, "evidence_source": "resolver/cross-repo",
		},
		{
			"id": "repository:stub-empty-name", "name": "", "path": "",
			"local_path": "", "remote_url": "https://github.com/acme/ghost",
			"repo_slug": "acme/ghost", "has_remote": true, "evidence_source": "projector/canonical",
		},
		{
			"id": "repository:stub-blank", "name": "", "path": "",
			"local_path": "", "remote_url": "",
			"repo_slug": "", "has_remote": false, "evidence_source": "",
		},
	}
}

// graphFilterSimFake emulates the repositoryListWhereClause predicates against
// canned graph rows so tests verify both the emitted Cypher clauses and exact
// COUNT/page parity.
func graphFilterSimFake(t *testing.T, rows []map[string]any, onQuery func(cypher string, params map[string]any)) graph.FakeGraphReader {
	t.Helper()
	matchRow := func(cypher string, params map[string]any, row map[string]any) bool {
		if strings.Contains(cypher, "allowed_repository_ids") {
			allowed, _ := params["allowed_repository_ids"].([]string)
			id, _ := row["id"].(string)
			found := false
			for _, candidate := range allowed {
				if candidate == id {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		if strings.Contains(cypher, repositoryListIndexedCondition) {
			name, _ := row["name"].(string)
			source, _ := row["evidence_source"].(string)
			if name == "" || (source != "projector/canonical" && source != "retirement/repository") {
				return false
			}
		}
		if needle, _ := params["name_contains"].(string); needle != "" {
			name, _ := row["name"].(string)
			slug, _ := row["repo_slug"].(string)
			if !strings.Contains(strings.ToLower(name), needle) && !strings.Contains(strings.ToLower(slug), needle) {
				return false
			}
		}
		if orgPrefix, _ := params["org_prefix"].(string); orgPrefix != "" {
			slug := strings.ToLower(querycontract.StringVal(row, "repo_slug"))
			remote := strings.ToLower(querycontract.StringVal(row, "remote_url"))
			slash, _ := params["org_remote_slash"].(string)
			colon, _ := params["org_remote_colon"].(string)
			matchedSlug := strings.HasPrefix(slug, orgPrefix)
			matchedRemote := !strings.Contains(slug, "/") && (strings.Contains(remote, slash) || strings.Contains(remote, colon))
			if !matchedSlug && !matchedRemote {
				return false
			}
		}
		return true
	}
	return graph.FakeGraphReader{
		RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
			if onQuery != nil {
				onQuery(cypher, params)
			}
			if strings.Contains(cypher, "(s:Repository)-[:DEPENDS_ON]->(t:Repository)") || strings.Contains(cypher, "DEPENDS_ON") {
				return []map[string]any{}, nil
			}
			if strings.Contains(cypher, "workload_count") || strings.Contains(cypher, "platform_type") {
				return []map[string]any{}, nil
			}
			kept := make([]map[string]any, 0, len(rows))
			for _, row := range rows {
				if matchRow(cypher, params, row) {
					kept = append(kept, row)
				}
			}
			if strings.Contains(cypher, "count(r) AS total") {
				return []map[string]any{{"total": int64(len(kept))}}, nil
			}
			offset, _ := params["offset"].(int)
			limit, _ := params["limit"].(int)
			if offset >= len(kept) {
				return []map[string]any{}, nil
			}
			end := len(kept)
			if limit > 0 && offset+limit < end {
				end = offset + limit
			}
			return kept[offset:end], nil
		},
	}
}

func TestListRepositoriesExcludesStubsAndEmptyNamesByDefaultGraphPath(t *testing.T) {
	t.Parallel()

	var countCypher, pageCypher string
	fake := graphFilterSimFake(t, listOrgStubGraphRows(), func(cypher string, _ map[string]any) {
		switch {
		case strings.Contains(cypher, "count(r) AS total"):
			countCypher = cypher
		case strings.Contains(cypher, "SKIP $offset"):
			pageCypher = cypher
		}
	})
	handler := &Handler{Neo4j: fake, Profile: querycontract.ProfileLocalAuthoritative}

	for _, target := range []string{"/api/v0/repositories", "/api/v0/repositories?include_stubs=false"} {
		rec := httptest.NewRecorder()
		handler.listRepositories(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if got, want := rec.Code, http.StatusOK; got != want {
			t.Fatalf("%s status = %d, want %d body=%s", target, got, want, rec.Body.String())
		}
		body := decodeListFilterBody(t, rec)
		if got, want := body["total"], float64(6); got != want {
			t.Fatalf("%s total = %#v, want %#v (6 canonical named repos)", target, got, want)
		}
		if got, want := listFilterRowNames(t, body), []string{"alpha-service", "https-only", "ssh-only", "labs-service", "labs-remote", "acme"}; !equalStrings(got, want) {
			t.Fatalf("%s names = %#v, want %#v", target, got, want)
		}
		if !strings.Contains(countCypher, repositoryListIndexedCondition) || !strings.Contains(pageCypher, repositoryListIndexedCondition) {
			t.Fatalf("%s missing indexed condition: count=%q page=%q", target, countCypher, pageCypher)
		}
		orderIdx := strings.Index(pageCypher, "ORDER BY")
		whereIdx := strings.Index(pageCypher, "WHERE")
		if whereIdx < 0 || orderIdx < 0 || whereIdx >= orderIdx {
			t.Fatalf("%s WHERE must precede ORDER BY:\n%s", target, pageCypher)
		}
	}
}

func TestListRepositoriesIncludeStubsTrueGraphPath(t *testing.T) {
	t.Parallel()

	var countCypher, pageCypher string
	fake := graphFilterSimFake(t, listOrgStubGraphRows(), func(cypher string, _ map[string]any) {
		switch {
		case strings.Contains(cypher, "count(r) AS total"):
			countCypher = cypher
		case strings.Contains(cypher, "SKIP $offset"):
			pageCypher = cypher
		}
	})
	handler := &Handler{Neo4j: fake, Profile: querycontract.ProfileLocalAuthoritative}
	rec := httptest.NewRecorder()
	handler.listRepositories(rec, httptest.NewRequest(http.MethodGet, "/api/v0/repositories?include_stubs=true", nil))

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
	}
	if countCypher != repositoryCountCypher {
		t.Fatalf("count cypher = %q, want bare %q", countCypher, repositoryCountCypher)
	}
	if strings.Contains(pageCypher, repositoryListIndexedCondition) {
		t.Fatalf("include_stubs=true page cypher must not include indexed condition:\n%s", pageCypher)
	}
	body := decodeListFilterBody(t, rec)
	if got, want := body["total"], float64(9); got != want {
		t.Fatalf("total = %#v, want %#v (all 9 rows including stubs and empty names)", got, want)
	}
}

func TestListRepositoriesOrgFilterGraphPathPositiveAndNegative(t *testing.T) {
	t.Parallel()

	var countCypher, pageCypher string
	fake := graphFilterSimFake(t, listOrgStubGraphRows(), func(cypher string, _ map[string]any) {
		switch {
		case strings.Contains(cypher, "count(r) AS total"):
			countCypher = cypher
		case strings.Contains(cypher, "SKIP $offset"):
			pageCypher = cypher
		}
	})
	handler := &Handler{Neo4j: fake, Profile: querycontract.ProfileLocalAuthoritative}

	// Positive: case-insensitive, trimmed org matches slug prefix, HTTPS /org/,
	// and SSH :org/ while excluding acme-labs, other/acme, stubs, and empty names.
	rec := httptest.NewRecorder()
	handler.listRepositories(rec, httptest.NewRequest(http.MethodGet, "/api/v0/repositories?org=++AcMe++", nil))
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
	}
	if !strings.Contains(countCypher, "$org_prefix") || !strings.Contains(pageCypher, "$org_prefix") {
		t.Fatalf("org predicate missing: count=%q page=%q", countCypher, pageCypher)
	}
	body := decodeListFilterBody(t, rec)
	if got, want := body["total"], float64(3); got != want {
		t.Fatalf("total = %#v, want 3 (acme-slug, acme-https, acme-ssh)", got)
	}
	if got, want := listFilterRowNames(t, body), []string{"alpha-service", "https-only", "ssh-only"}; !equalStrings(got, want) {
		t.Fatalf("names = %#v, want %#v", got, want)
	}

	// Composed with include_stubs=true: includes acme stubs too, still excludes acme-labs and other/acme.
	rec = httptest.NewRecorder()
	handler.listRepositories(rec, httptest.NewRequest(http.MethodGet, "/api/v0/repositories?org=acme&include_stubs=true", nil))
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
	}
	body = decodeListFilterBody(t, rec)
	if got, want := body["total"], float64(5); got != want {
		t.Fatalf("total with include_stubs=true = %#v, want 5", got)
	}

	// Negative: unknown org returns empty 200.
	rec = httptest.NewRecorder()
	handler.listRepositories(rec, httptest.NewRequest(http.MethodGet, "/api/v0/repositories?org=no-such-org", nil))
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
	}
	body = decodeListFilterBody(t, rec)
	if got, want := body["total"], float64(0); got != want {
		t.Fatalf("unknown org total = %#v, want 0", got)
	}

	// Negative: substring collision org=ac must not match acme or acme-labs.
	rec = httptest.NewRecorder()
	handler.listRepositories(rec, httptest.NewRequest(http.MethodGet, "/api/v0/repositories?org=ac", nil))
	if got, want := decodeListFilterBody(t, rec)["total"], float64(0); got != want {
		t.Fatalf("prefix collision org=ac total = %#v, want 0", got)
	}
}

func TestListRepositoriesOrgAndStubsContentPath(t *testing.T) {
	t.Parallel()

	entries := []querycontract.RepositoryCatalogEntry{
		{ID: "repository:acme-slug", Name: "alpha-service", RepoSlug: "acme/alpha-service", RemoteURL: "https://github.com/acme/alpha-service"},
		{ID: "repository:acme-https", Name: "https-only", RemoteURL: "https://github.com/Acme/https-only.git"},
		{ID: "repository:acme-ssh", Name: "ssh-only", RemoteURL: "git@github.com:acme/ssh-only.git"},
		{ID: "repository:acme-labs", Name: "labs-service", RepoSlug: "acme-labs/labs-service", RemoteURL: "https://github.com/acme-labs/labs-service"},
		{ID: "repository:other-acme", Name: "acme", RepoSlug: "other/acme", RemoteURL: "https://github.com/other/acme/"},
		{ID: "repository:empty-name", Name: "   ", RepoSlug: "acme/empty", RemoteURL: "https://github.com/acme/empty"},
	}
	handler := &Handler{
		Content: content.FakePortContentStore{Repositories: entries},
		Profile: querycontract.ProfileLocalAuthoritative,
	}

	// Default excludes empty-name row.
	rec := httptest.NewRecorder()
	handler.listRepositories(rec, httptest.NewRequest(http.MethodGet, "/api/v0/repositories?org=acme&projection=compact", nil))
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
	}
	body := decodeListFilterBody(t, rec)
	if got, want := body["total"], float64(3); got != want {
		t.Fatalf("content org=acme total = %#v, want 3", got)
	}
	if got, want := listFilterRowNames(t, body), []string{"alpha-service", "https-only", "ssh-only"}; !equalStrings(got, want) {
		t.Fatalf("content org=acme names = %#v, want %#v", got, want)
	}

	// include_stubs=true restores the empty-name row.
	rec = httptest.NewRecorder()
	handler.listRepositories(rec, httptest.NewRequest(http.MethodGet, "/api/v0/repositories?org=acme&include_stubs=true", nil))
	if got, want := decodeListFilterBody(t, rec)["total"], float64(4); got != want {
		t.Fatalf("content org=acme include_stubs=true total = %#v, want 4", got)
	}

	// Composed org + name filter.
	rec = httptest.NewRecorder()
	handler.listRepositories(rec, httptest.NewRequest(http.MethodGet, "/api/v0/repositories?org=acme&name=ssh", nil))
	body = decodeListFilterBody(t, rec)
	if got, want := body["total"], float64(1); got != want {
		t.Fatalf("content org+name total = %#v, want 1", got)
	}
	if got, want := listFilterRowNames(t, body), []string{"ssh-only"}; !equalStrings(got, want) {
		t.Fatalf("content org+name names = %#v, want %#v", got, want)
	}
}

func TestListRepositoriesInvalidOrgAndIncludeStubsReturn400BeforeReads(t *testing.T) {
	t.Parallel()

	called := false
	fake := graph.FakeGraphReader{
		RunFn: func(context.Context, string, map[string]any) ([]map[string]any, error) {
			called = true
			return nil, nil
		},
	}
	handler := &Handler{Neo4j: fake, Profile: querycontract.ProfileLocalAuthoritative}
	badURLs := []string{
		"/api/v0/repositories?include_stubs=bogus",
		"/api/v0/repositories?include_stubs=",
		"/api/v0/repositories?org=" + strings.Repeat("a", 201),
		"/api/v0/repositories?org=/acme",
		"/api/v0/repositories?org=acme/",
		"/api/v0/repositories?org=acme:",
		"/api/v0/repositories?org=acme//sub",
		"/api/v0/repositories?org=acme:sub",
		"/api/v0/repositories?org=acme\\sub",
	}
	for _, target := range badURLs {
		rec := httptest.NewRecorder()
		handler.listRepositories(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if got, want := rec.Code, http.StatusBadRequest; got != want {
			t.Fatalf("%s status = %d, want %d body=%s", target, got, want, rec.Body.String())
		}
	}
	if called {
		t.Fatal("graph reader was invoked despite 400 filter validation failure")
	}
}

func TestListRepositoriesOrgAndIncludeStubsRespectCallerGrant(t *testing.T) {
	t.Parallel()

	var countCypher, pageCypher string
	fake := graphFilterSimFake(t, listOrgStubGraphRows(), func(cypher string, _ map[string]any) {
		switch {
		case strings.Contains(cypher, "count(r) AS total"):
			countCypher = cypher
		case strings.Contains(cypher, "SKIP $offset"):
			pageCypher = cypher
		}
	})
	handler := &Handler{Neo4j: fake, Profile: querycontract.ProfileLocalAuthoritative}

	// Grant only repository:acme-labs; requesting org=acme with include_stubs=true
	// must bind the grant before ORDER BY/LIMIT and return 0 rows.
	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories?org=acme&include_stubs=true", nil)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "workspace-a",
		SubjectClass:         "team",
		SubjectIDHash:        "sha256:team-a",
		PolicyRevisionHash:   "sha256:policy",
		AllowedRepositoryIDs: []string{"repository:acme-labs"},
	}))
	rec := httptest.NewRecorder()
	handler.listRepositories(rec, req)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d body=%s", got, want, rec.Body.String())
	}
	if !strings.Contains(countCypher, "allowed_repository_ids") || !strings.Contains(pageCypher, "allowed_repository_ids") {
		t.Fatalf("grant missing from Cypher: count=%q page=%q", countCypher, pageCypher)
	}
	if strings.Index(pageCypher, "allowed_repository_ids") >= strings.Index(pageCypher, "ORDER BY") {
		t.Fatalf("grant must precede ORDER BY:\n%s", pageCypher)
	}
	body := decodeListFilterBody(t, rec)
	if got, want := body["total"], float64(0); got != want {
		t.Fatalf("scoped cross-org total = %#v, want 0", got)
	}

	// Content path: grant intersects org filter.
	contentHandler := &Handler{
		Content: content.FakePortContentStore{Repositories: listFilterTestRepos()},
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	rec = httptest.NewRecorder()
	contentHandler.listRepositories(rec, scopedListRequest(t, "/api/v0/repositories?org=acme"))
	if got, want := decodeListFilterBody(t, rec)["total"], float64(0); got != want {
		t.Fatalf("content scoped cross-grant org total = %#v, want 0", got)
	}
}

func TestListRepositoriesPreservesRetiredAndExcludesStubsByDefault(t *testing.T) {
	t.Parallel()

	rows := []map[string]any{
		{
			"id": "repository:indexed", "name": "indexed-svc", "repo_slug": "acme/indexed-svc",
			"remote_url": "https://github.com/acme/indexed-svc", "has_remote": true, "evidence_source": "projector/canonical",
		},
		{
			"id": "repository:retired", "name": "retired-svc", "repo_slug": "acme/retired-svc",
			"remote_url": "https://github.com/acme/retired-svc", "has_remote": true, "evidence_source": "retirement/repository",
		},
		{
			"id": "repository:stub-empty-source", "name": "stub-empty-source", "repo_slug": "acme/stub-empty-source",
			"remote_url": "https://github.com/acme/stub-empty-source", "has_remote": true, "evidence_source": "",
		},
		{
			"id": "repository:stub-cross-repo", "name": "stub-cross-repo", "repo_slug": "acme/stub-cross-repo",
			"remote_url": "https://github.com/acme/stub-cross-repo", "has_remote": true, "evidence_source": "cross_repo_relationship_resolution",
		},
		{
			"id": "repository:empty-name", "name": "", "repo_slug": "acme/empty-name",
			"remote_url": "https://github.com/acme/empty-name", "has_remote": true, "evidence_source": "retirement/repository",
		},
	}
	handler := &Handler{Neo4j: graphFilterSimFake(t, rows, nil), Profile: querycontract.ProfileLocalAuthoritative}

	// Default (include_stubs=false): canonical indexed and retired repos stay; stubs and empty-name nodes are excluded.
	rec := httptest.NewRecorder()
	handler.listRepositories(rec, httptest.NewRequest(http.MethodGet, "/api/v0/repositories?include_stubs=false", nil))
	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("default status = %d, want %d body=%s", got, want, rec.Body.String())
	}
	body := decodeListFilterBody(t, rec)
	if got, want := body["total"], float64(2); got != want {
		t.Fatalf("default total = %#v, want 2 (indexed + retired)", got)
	}
	if got, want := listFilterRowNames(t, body), []string{"indexed-svc", "retired-svc"}; !equalStrings(got, want) {
		t.Fatalf("default names = %#v, want %#v", got, want)
	}

	// include_stubs=true restores both unindexed stubs and the empty-name placeholder.
	rec = httptest.NewRecorder()
	handler.listRepositories(rec, httptest.NewRequest(http.MethodGet, "/api/v0/repositories?include_stubs=true", nil))
	if got, want := decodeListFilterBody(t, rec)["total"], float64(5); got != want {
		t.Fatalf("include_stubs=true total = %#v, want 5", got)
	}

	// Content-catalog filter mirrors the same retired preservation and stub exclusion.
	keptDefault := filterRepositoryMaps(rows, repositoryListFilter{IncludeStubs: false})
	if len(keptDefault) != 3 { // content path admits empty evidence_source as content-backed, plus canonical and retired; excludes cross_repo_relationship_resolution and empty-name
		t.Fatalf("content default len = %d, want 3", len(keptDefault))
	}
	keptWithStubs := filterRepositoryMaps(rows, repositoryListFilter{IncludeStubs: true})
	if len(keptWithStubs) != 5 {
		t.Fatalf("content include_stubs=true len = %d, want 5", len(keptWithStubs))
	}
}
