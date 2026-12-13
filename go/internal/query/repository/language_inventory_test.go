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
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

type combinedLanguageStore struct {
	content.FakePortContentStore
	combinedCalls int
	legacyCalls   int
}

func (s *combinedLanguageStore) CountRepositoriesByLanguage(context.Context, []string, bool, []string, []string) (querycontract.RepositoryLanguageAggregate, error) {
	s.legacyCalls++
	return querycontract.RepositoryLanguageAggregate{}, nil
}

func (s *combinedLanguageStore) ListRepositoriesByLanguage(context.Context, []string, int, int, bool, []string, []string) ([]querycontract.RepositoryLanguageRepository, error) {
	s.legacyCalls++
	return nil, nil
}

func (s *combinedLanguageStore) ReadRepositoriesByLanguage(context.Context, []string, int, int, bool, []string, []string) (querycontract.RepositoryLanguageAggregate, []querycontract.RepositoryLanguageRepository, error) {
	s.combinedCalls++
	return querycontract.RepositoryLanguageAggregate{RepositoryCount: 1, FileCount: 3}, []querycontract.RepositoryLanguageRepository{{
		Repository: querycontract.RepositoryCatalogEntry{ID: "repository:web", Name: "web"},
		Languages:  []querycontract.RepositoryLanguageCount{{Language: "go", FileCount: 3}},
		FileCount:  3,
	}}, nil
}

func TestListRepositoriesByLanguageUsesOneCombinedRead(t *testing.T) {
	t.Parallel()

	store := &combinedLanguageStore{}
	handler := &Handler{Content: store}
	req := languageInventoryAdminRequest(t, "/api/v0/repositories/by-language?language=go&limit=1")
	w := httptest.NewRecorder()
	handler.ListRepositoriesByLanguage(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	if store.combinedCalls != 1 || store.legacyCalls != 0 {
		t.Fatalf("combined calls = %d, legacy calls = %d; want 1, 0", store.combinedCalls, store.legacyCalls)
	}
	resp := testutil.DecodeResponseBody(t, w)
	if got, want := resp["repository_count"], float64(1); got != want {
		t.Fatalf("repository_count = %#v, want %#v", got, want)
	}
}

// These route pins live in package repository (not the root
// repository_language_inventory_test.go) because the route-coverage gate
// requires a matching Test function in the handler's own directory. The
// root file keeps the deep ContentReader-backed coverage; these pin the
// moved routes' wiring: required params, status codes, and the admin-page
// shape against the promoted testutil fakes.

func languageInventoryAdminRequest(t *testing.T, target string) *http.Request {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, target, nil)
	return req.WithContext(auth.ContextWithAuthContext(
		req.Context(), auth.AuthContext{AllScopes: true},
	))
}

func TestListRepositoriesByLanguageRequiresLanguage(t *testing.T) {
	t.Parallel()

	handler := &Handler{}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/by-language", nil)
	w := httptest.NewRecorder()
	handler.ListRepositoriesByLanguage(w, req)

	if got, want := w.Code, http.StatusBadRequest; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
}

func TestListRepositoriesByLanguageRendersAdminPage(t *testing.T) {
	t.Parallel()

	family := repositoryLanguageFamily("go")
	handler := &Handler{
		Content: content.FakePortContentStore{
			LanguageCounts: map[string]querycontract.RepositoryLanguageAggregate{
				strings.Join(family, ","): {RepositoryCount: 2, FileCount: 42},
			},
			LanguageRepos: []querycontract.RepositoryLanguageRepository{
				{
					Repository: testutil.RepositoryStatsCatalogEntry(),
					Languages:  []querycontract.RepositoryLanguageCount{{Language: "go", FileCount: 42}},
					FileCount:  42,
				},
			},
		},
	}
	req := languageInventoryAdminRequest(t, "/api/v0/repositories/by-language?language=go")
	w := httptest.NewRecorder()
	handler.ListRepositoriesByLanguage(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	resp := testutil.DecodeResponseBody(t, w)
	if got, want := resp["language"], "go"; got != want {
		t.Fatalf("language = %#v, want %#v", got, want)
	}
	if got, want := resp["repository_count"], float64(2); got != want {
		t.Fatalf("repository_count = %#v, want %#v", got, want)
	}
	if got, want := resp["truncated"], false; got != want {
		t.Fatalf("truncated = %#v, want %#v", got, want)
	}
	rows, ok := resp["repositories"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("repositories = %#v, want 1 row", resp["repositories"])
	}
}

func TestGetRepositoryLanguageInventoryRendersAdminRows(t *testing.T) {
	t.Parallel()

	handler := &Handler{
		Content: content.FakePortContentStore{
			LanguageInventory: []querycontract.RepositoryLanguageInventoryRow{
				{Language: "go", RepositoryCount: 2, FileCount: 42},
			},
		},
	}
	req := languageInventoryAdminRequest(t, "/api/v0/repositories/language-inventory")
	w := httptest.NewRecorder()
	handler.GetRepositoryLanguageInventory(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	resp := testutil.DecodeResponseBody(t, w)
	rows, ok := resp["languages"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("languages = %#v, want 1 row", resp["languages"])
	}
}

func TestListRepositoriesByLanguageCountOnlyKeepsCountRead(t *testing.T) {
	t.Parallel()
	store := &combinedLanguageStore{}
	handler := &Handler{Content: store}

	// GET /api/v0/repositories/by-language rejects limit=0 (minimum: 1).
	badReq := languageInventoryAdminRequest(t, "/api/v0/repositories/by-language?language=go&limit=0")
	badW := httptest.NewRecorder()
	handler.ListRepositoriesByLanguage(badW, badReq)
	if got, want := badW.Code, http.StatusBadRequest; got != want {
		t.Fatalf("by-language limit=0 status = %d, want %d; body = %s", got, want, badW.Body.String())
	}

	// Dedicated GET /api/v0/repositories/by-language/count uses the count-only store read.
	req := languageInventoryAdminRequest(t, "/api/v0/repositories/by-language/count?language=go")
	w := httptest.NewRecorder()
	handler.CountRepositoriesByLanguage(w, req)
	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	if store.combinedCalls != 0 || store.legacyCalls != 1 {
		t.Fatalf("combined calls = %d, legacy calls = %d; want 0, 1", store.combinedCalls, store.legacyCalls)
	}
	resp := testutil.DecodeResponseBody(t, w)
	if _, hasRepos := resp["repositories"]; hasRepos {
		t.Fatalf("count response unexpectedly included repositories: %#v", resp)
	}
	// last_indexed_at is a date-time; with no indexed files it is omitted
	// rather than served as an empty, schema-invalid string.
	if v, ok := resp["last_indexed_at"]; ok {
		t.Fatalf("last_indexed_at = %#v, want omitted when no timestamp is known", v)
	}
}

func TestRepositoryLanguageRoutesValidateOffsetUpperBoundAndEmitPagination(t *testing.T) {
	t.Parallel()

	family := repositoryLanguageFamily("go")
	handler := &Handler{
		Content: content.FakePortContentStore{
			LanguageCounts: map[string]querycontract.RepositoryLanguageAggregate{
				strings.Join(family, ","): {RepositoryCount: 3, FileCount: 30},
			},
			LanguageRepos: []querycontract.RepositoryLanguageRepository{
				{Repository: querycontract.RepositoryCatalogEntry{ID: "repository:a", Name: "a"}, FileCount: 10},
				{Repository: querycontract.RepositoryCatalogEntry{ID: "repository:b", Name: "b"}, FileCount: 10},
				{Repository: querycontract.RepositoryCatalogEntry{ID: "repository:c", Name: "c"}, FileCount: 10},
			},
			LanguageInventory: []querycontract.RepositoryLanguageInventoryRow{
				{Language: "go", RepositoryCount: 3, FileCount: 30},
				{Language: "python", RepositoryCount: 2, FileCount: 20},
			},
		},
	}

	// Offset > 10000 rejected with 400 on both routes.
	for _, target := range []string{
		"/api/v0/repositories/by-language?language=go&offset=10001",
		"/api/v0/repositories/language-inventory?offset=10001",
	} {
		req := languageInventoryAdminRequest(t, target)
		w := httptest.NewRecorder()
		if strings.Contains(target, "by-language") {
			handler.ListRepositoriesByLanguage(w, req)
		} else {
			handler.GetRepositoryLanguageInventory(w, req)
		}
		if got, want := w.Code, http.StatusBadRequest; got != want {
			t.Fatalf("%s status = %d, want %d; body = %s", target, got, want, w.Body.String())
		}
	}

	// Truncated by-language page emits next_offset and exact pagination.
	w1 := httptest.NewRecorder()
	handler.ListRepositoriesByLanguage(w1, languageInventoryAdminRequest(t, "/api/v0/repositories/by-language?language=go&limit=1&offset=0"))
	if w1.Code != http.StatusOK {
		t.Fatalf("by-language status = %d, want 200; body = %s", w1.Code, w1.Body.String())
	}
	resp1 := testutil.DecodeResponseBody(t, w1)
	if got, want := resp1["next_offset"], float64(1); got != want {
		t.Fatalf("by-language next_offset = %#v, want 1", got)
	}
	pg1, ok := resp1["pagination"].(map[string]any)
	if !ok || pg1["has_more"] != true || pg1["total_count"] != float64(3) || pg1["suggested_rollup_tool"] != "count_repositories_by_language" {
		t.Fatalf("by-language pagination = %#v, want exact total_count=3 has_more=true", resp1["pagination"])
	}

	// Truncated language-inventory page emits next_offset and lower_bound pagination.
	w2 := httptest.NewRecorder()
	handler.GetRepositoryLanguageInventory(w2, languageInventoryAdminRequest(t, "/api/v0/repositories/language-inventory?limit=1&offset=0"))
	if w2.Code != http.StatusOK {
		t.Fatalf("language-inventory status = %d, want 200; body = %s", w2.Code, w2.Body.String())
	}
	resp2 := testutil.DecodeResponseBody(t, w2)
	if got, want := resp2["next_offset"], float64(1); got != want {
		t.Fatalf("language-inventory next_offset = %#v, want 1", got)
	}
	pg2, ok := resp2["pagination"].(map[string]any)
	if !ok || pg2["has_more"] != true || pg2["total_count_accuracy"] != "lower_bound" {
		t.Fatalf("language-inventory pagination = %#v, want lower_bound has_more=true", resp2["pagination"])
	}
}
