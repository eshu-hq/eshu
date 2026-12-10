// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codeowners

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

type stubCodeownersContentStore struct {
	content.FakePortContentStore
	entries []querycontract.RepositoryCatalogEntry
}

func (s stubCodeownersContentStore) MatchRepositories(_ context.Context, _ string) ([]querycontract.RepositoryCatalogEntry, error) {
	return s.entries, nil
}

func TestCodeownersOwnershipResolvesNameAndSlugSelectors(t *testing.T) {
	t.Parallel()

	entries := []querycontract.RepositoryCatalogEntry{
		{ID: "repository:r_payments", Name: "payments", RepoSlug: "acme/payments"},
		{ID: "repository:r_billing", Name: "billing", RepoSlug: "acme/billing"},
		{ID: "repository:r_dup1", Name: "shared", RepoSlug: "org1/shared"},
		{ID: "repository:r_dup2", Name: "shared", RepoSlug: "org2/shared"},
	}

	for _, tc := range []struct {
		name     string
		selector string
		wantRepo string
	}{
		{name: "canonical id", selector: "repository:r_payments", wantRepo: "repository:r_payments"},
		{name: "repository name", selector: "payments", wantRepo: "repository:r_payments"},
		{name: "org/repo slug", selector: "acme/payments", wantRepo: "repository:r_payments"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			graph := &recordingCodeownersGraphReader{
				runRows: []map[string]any{
					{"pattern": "*", "source_path": ".github/CODEOWNERS", "order_index": int64(0), "owner_ref": "@acme/payments"},
				},
				singleRow: map[string]any{
					"owner_refs": []any{"@acme/payments", "@acme/platform"},
				},
			}
			handler := &Handler{
				Neo4j:        graph,
				Content:      stubCodeownersContentStore{entries: entries},
				Correlations: &fakeCodeownersCorrelationStore{},
			}
			mux := http.NewServeMux()
			handler.Mount(mux)

			req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?repository_id="+tc.selector, nil)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			if got, want := w.Code, http.StatusOK; got != want {
				t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
			}
			if got, want := graph.lastRunParams["repo_id"], tc.wantRepo; got != want {
				t.Fatalf("graph repo_id = %#v, want %#v", got, want)
			}

			var resp struct {
				RepositoryID   string                   `json:"repository_id"`
				EffectiveOwner EffectiveRepositoryOwner `json:"effective_owner"`
				DefaultOwners  []string                 `json:"default_owners"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("json.Unmarshal: %v", err)
			}
			if got, want := resp.RepositoryID, tc.wantRepo; got != want {
				t.Fatalf("repository_id = %q, want %q", got, want)
			}
			if want := (EffectiveRepositoryOwner{OwnerRef: "@acme/payments", Source: EffectiveOwnerSourceCodeowners}); resp.EffectiveOwner != want {
				t.Fatalf("effective_owner = %+v, want %+v", resp.EffectiveOwner, want)
			}
			if want := []string{"@acme/payments", "@acme/platform"}; !reflect.DeepEqual(resp.DefaultOwners, want) {
				t.Fatalf("default_owners = %#v, want %#v", resp.DefaultOwners, want)
			}
		})
	}

	t.Run("ambiguous name returns 409", func(t *testing.T) {
		t.Parallel()
		handler := &Handler{
			Neo4j:        &recordingCodeownersGraphReader{},
			Content:      stubCodeownersContentStore{entries: entries},
			Correlations: &fakeCodeownersCorrelationStore{},
		}
		mux := http.NewServeMux()
		handler.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?repository_id=shared", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusConflict; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
	})

	t.Run("unknown non-canonical selector returns 404 for unscoped caller", func(t *testing.T) {
		t.Parallel()
		handler := &Handler{
			Neo4j:        &recordingCodeownersGraphReader{},
			Content:      stubCodeownersContentStore{entries: entries},
			Correlations: &fakeCodeownersCorrelationStore{},
		}
		mux := http.NewServeMux()
		handler.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?repository_id=acme/does-not-exist", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusNotFound; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
	})
}

func TestCodeownersOwnershipBulkFleetListingPaginatesDeterministically(t *testing.T) {
	t.Parallel()

	graph := &recordingCodeownersGraphReader{
		runRowsByCall: [][]map[string]any{
			{
				{"repository_id": "repository:r_alpha", "repository_name": "alpha", "edge_count": int64(2)},
				{"repository_id": "repository:r_beta", "repository_name": "beta", "edge_count": int64(1)},
			},
			{
				{"repository_id": "repository:r_alpha", "repository_name": "alpha", "pattern": "*", "source_path": ".github/CODEOWNERS", "order_index": int64(0), "owner_ref": "@org/b"},
				{"repository_id": "repository:r_alpha", "repository_name": "alpha", "pattern": "*", "source_path": ".github/CODEOWNERS", "order_index": int64(0), "owner_ref": "@org/a"},
				{"repository_id": "repository:r_alpha", "repository_name": "alpha", "pattern": "/docs/", "source_path": ".github/CODEOWNERS", "order_index": int64(1), "owner_ref": "@org/docs"},
			},
		},
	}
	mux := newCodeownersOwnershipMux(graph, &fakeCodeownersCorrelationStore{})

	req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?limit=1", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}

	var resp struct {
		Repositories []RepositoryOwnershipSummary `json:"repositories"`
		Count        int                          `json:"count"`
		Limit        int                          `json:"limit"`
		Truncated    bool                         `json:"truncated"`
		NextCursor   struct {
			AfterRepositoryID string `json:"after_repository_id"`
		} `json:"next_cursor"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json.Unmarshal: %v; body = %s", err, w.Body.String())
	}
	if got, want := resp.Count, 1; got != want {
		t.Fatalf("count = %d, want %d", got, want)
	}
	if !resp.Truncated {
		t.Fatal("truncated = false, want true")
	}
	if got, want := resp.NextCursor.AfterRepositoryID, "repository:r_alpha"; got != want {
		t.Fatalf("next_cursor.after_repository_id = %q, want %q", got, want)
	}
	if len(resp.Repositories) != 1 {
		t.Fatalf("len(repositories) = %d, want 1", len(resp.Repositories))
	}
	got := resp.Repositories[0]
	if got.RepositoryID != "repository:r_alpha" || got.RepositoryName != "alpha" || !got.HasCodeowners {
		t.Fatalf("repositories[0] = %+v, want alpha with HasCodeowners=true", got)
	}
	if want := []string{"@org/a", "@org/b"}; !reflect.DeepEqual(got.DefaultOwners, want) {
		t.Fatalf("default_owners = %#v, want %#v", got.DefaultOwners, want)
	}
	if got, want := len(got.PathOverrideOwners), 1; got != want {
		t.Fatalf("len(path_override_owners) = %d, want %d", got, want)
	}
}

func TestCodeownersOwnershipBulkByOwnerRefAnchorsOnCodeownerTeamIndex(t *testing.T) {
	t.Parallel()

	graph := &recordingCodeownersGraphReader{
		runRowsByCall: [][]map[string]any{
			{
				{"repository_id": "repository:r_api", "repository_name": "api", "edge_count": int64(1)},
			},
			{
				{"repository_id": "repository:r_api", "repository_name": "api", "pattern": "*", "source_path": "CODEOWNERS", "order_index": int64(0), "owner_ref": "@org/platform"},
			},
		},
	}
	mux := newCodeownersOwnershipMux(graph, &fakeCodeownersCorrelationStore{})

	req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?owner_ref=@org/platform&after_repository_id=repository:r_a&limit=10", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	if len(graph.runCyphers) != 2 {
		t.Fatalf("graph Run calls = %d, want 2", len(graph.runCyphers))
	}
	if !strings.Contains(graph.runCyphers[0], "MATCH (team:CodeownerTeam {ref: $owner_ref})<-[rel:DECLARES_CODEOWNER]-(repo:Repository)") {
		t.Fatalf("first query did not anchor on CodeownerTeam.ref index: %q", graph.runCyphers[0])
	}
	if !strings.Contains(graph.runCyphers[0], "repo.id > $after_repository_id") {
		t.Fatalf("first query missing keyset cursor predicate: %q", graph.runCyphers[0])
	}
	if got, want := graph.runParams[0]["owner_ref"], "@org/platform"; got != want {
		t.Fatalf("params[owner_ref] = %#v, want %#v", got, want)
	}
}

func TestCodeownersOwnershipBulkByRepositoryIDsResolvesSelectorsAndBoundsCount(t *testing.T) {
	t.Parallel()

	entries := []querycontract.RepositoryCatalogEntry{
		{ID: "repository:r_a", Name: "svc-a", RepoSlug: "acme/svc-a"},
		{ID: "repository:r_b", Name: "svc-b", RepoSlug: "acme/svc-b"},
	}

	t.Run("comma-separated and repeated repository_ids include repos without CODEOWNERS", func(t *testing.T) {
		t.Parallel()

		graph := &recordingCodeownersGraphReader{
			runRows: []map[string]any{
				{"repository_id": "repository:r_a", "repository_name": "svc-a", "pattern": "*", "source_path": ".github/CODEOWNERS", "order_index": int64(0), "owner_ref": "@acme/team-a"},
			},
		}
		handler := &Handler{
			Neo4j:        graph,
			Content:      stubCodeownersContentStore{entries: entries},
			Correlations: &fakeCodeownersCorrelationStore{},
		}
		mux := http.NewServeMux()
		handler.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?repository_ids=acme/svc-a,repository:r_a&repository_ids=svc-b", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusOK; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}

		var resp struct {
			Repositories []RepositoryOwnershipSummary `json:"repositories"`
			Count        int                          `json:"count"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if got, want := resp.Count, 2; got != want {
			t.Fatalf("count = %d, want %d; body = %s", got, want, w.Body.String())
		}
		if resp.Repositories[0].RepositoryID != "repository:r_a" || !resp.Repositories[0].HasCodeowners {
			t.Fatalf("repositories[0] = %+v, want r_a with HasCodeowners=true", resp.Repositories[0])
		}
		if resp.Repositories[1].RepositoryID != "repository:r_b" || resp.Repositories[1].HasCodeowners {
			t.Fatalf("repositories[1] = %+v, want r_b with HasCodeowners=false", resp.Repositories[1])
		}
	})

	t.Run("rejects more than 100 repository_ids", func(t *testing.T) {
		t.Parallel()
		ids := make([]string, 0, 101)
		for i := range 101 {
			ids = append(ids, fmt.Sprintf("repo-%d", i))
		}
		mux := newCodeownersOwnershipMux(&recordingCodeownersGraphReader{}, &fakeCodeownersCorrelationStore{})
		req := httptest.NewRequest(http.MethodGet, "/api/v0/codeowners/ownership?repository_ids="+strings.Join(ids, ","), nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if got, want := w.Code, http.StatusBadRequest; got != want {
			t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
		}
	})

	t.Run("rejects conflicting single-repo and bulk params", func(t *testing.T) {
		t.Parallel()
		mux := newCodeownersOwnershipMux(&recordingCodeownersGraphReader{}, &fakeCodeownersCorrelationStore{})
		for _, target := range []string{
			"/api/v0/codeowners/ownership?repository_id=repo-1&repository_ids=repo-2",
			"/api/v0/codeowners/ownership?repository_id=repo-1&owner_ref=@org/team",
			"/api/v0/codeowners/ownership?repository_id=repo-1&after_repository_id=repo-0",
			"/api/v0/codeowners/ownership?after_order_index=0&after_pattern=*&after_ref=@org/team",
		} {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if got, want := w.Code, http.StatusBadRequest; got != want {
				t.Fatalf("%s: status = %d, want %d; body = %s", target, got, want, w.Body.String())
			}
		}
	})
}
