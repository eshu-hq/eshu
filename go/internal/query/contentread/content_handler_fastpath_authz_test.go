// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentread

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

type fullSeamAuthzStore struct {
	content.FakePortContentStore
	searchFilesCalls       []pagedAuthzCall
	searchEntitiesCalls    []pagedAuthzCall
	unscopedFileCalls      int
	unorderedFileCalls     int
	unscopedEntityCalls    int
	groupedCalls           [][]string
	fileRowsByRepo         map[string][]querycontract.FileContent
	entityRowsByRepo       map[string][]querycontract.EntityContent
	unscopedFileLeakRows   []querycontract.FileContent
	unscopedEntityLeakRows []querycontract.EntityContent
}

type pagedAuthzCall struct {
	repoID  string
	repoIDs []string
}

func (s *fullSeamAuthzStore) SearchFiles(_ context.Context, repoID string, repoIDs []string, _ string, _, _ int) ([]querycontract.FileContent, error) {
	s.searchFilesCalls = append(s.searchFilesCalls, pagedAuthzCall{repoID: repoID, repoIDs: slices.Clone(repoIDs)})
	if repoID != "" {
		return slices.Clone(s.fileRowsByRepo[repoID]), nil
	}
	var out []querycontract.FileContent
	for _, id := range repoIDs {
		out = append(out, s.fileRowsByRepo[id]...)
	}
	return out, nil
}

func (s *fullSeamAuthzStore) SearchEntities(_ context.Context, repoID string, repoIDs []string, _ string, _, _ int) ([]querycontract.EntityContent, error) {
	s.searchEntitiesCalls = append(s.searchEntitiesCalls, pagedAuthzCall{repoID: repoID, repoIDs: slices.Clone(repoIDs)})
	if repoID != "" {
		return slices.Clone(s.entityRowsByRepo[repoID]), nil
	}
	var out []querycontract.EntityContent
	for _, id := range repoIDs {
		out = append(out, s.entityRowsByRepo[id]...)
	}
	return out, nil
}

func (s *fullSeamAuthzStore) SearchFilesUnscoped(_ context.Context, _ string, _, _ int, _, _ string, _ int, _, _ string) (querycontract.FileSearchPage, error) {
	s.unscopedFileCalls++
	return querycontract.FileSearchPage{Files: slices.Clone(s.unscopedFileLeakRows)}, nil
}

func (s *fullSeamAuthzStore) SearchFilesUnordered(_ context.Context, _ string, _, _ int, _ bool, _, _ string) (querycontract.FileSearchPage, error) {
	s.unorderedFileCalls++
	return querycontract.FileSearchPage{Files: slices.Clone(s.unscopedFileLeakRows)}, nil
}

func (s *fullSeamAuthzStore) SearchFilesGrouped(_ context.Context, repoIDs []string, _ string, _, _, _ int, _ bool, _, _ string) (querycontract.FileSearchGroupPage, error) {
	s.groupedCalls = append(s.groupedCalls, slices.Clone(repoIDs))
	if len(repoIDs) == 0 {
		return querycontract.FileSearchGroupPage{
			Groups: []querycontract.RepoContentMatchGroup{{RepoID: "repo-b", MatchCount: 99}},
		}, nil
	}
	groups := make([]querycontract.RepoContentMatchGroup, 0, len(repoIDs))
	for _, id := range repoIDs {
		if rows := s.fileRowsByRepo[id]; len(rows) > 0 {
			groups = append(groups, querycontract.RepoContentMatchGroup{RepoID: id, MatchCount: int64(len(rows))})
		}
	}
	return querycontract.FileSearchGroupPage{Groups: groups}, nil
}

func (s *fullSeamAuthzStore) SearchEntitiesUnscoped(_ context.Context, _ string, _, _ int, _ querycontract.SearchCursor, _ int, _, _ bool) (querycontract.EntitySearchPage, error) {
	s.unscopedEntityCalls++
	return querycontract.EntitySearchPage{Entities: slices.Clone(s.unscopedEntityLeakRows)}, nil
}

func TestScopedTokenEmptyAndWhitespaceSelectorsNeverBypassAuthorization(t *testing.T) {
	t.Parallel()

	scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "workspace-a",
		AllowedRepositoryIDs: []string{"repo-a"},
	})

	selectors := []struct {
		name  string
		extra string
	}{
		{"normal omitted filter", ""},
		{"whitespace repo_id", `,"repo_id":" "`},
		{"empty element in repo_ids", `,"repo_ids":[""]`},
		{"whitespace element in repo_ids", `,"repo_ids":["   "]`},
		{"allowed repo plus empty element", `,"repo_ids":["repo-a",""]`},
	}

	for _, sel := range selectors {
		for _, mode := range []struct {
			name string
			body string
		}{
			{"ordered", `{"query":"handler"` + sel.extra + `}`},
			{"unordered", `{"query":"handler","order":"unordered"` + sel.extra + `}`},
			{"grouped", `{"query":"handler","group_by":"repo_id"` + sel.extra + `}`},
		} {
			t.Run(sel.name+"/"+mode.name, func(t *testing.T) {
				t.Parallel()
				store := &fullSeamAuthzStore{
					fileRowsByRepo: map[string][]querycontract.FileContent{
						"repo-a": {{RepoID: "repo-a", RelativePath: "a.go"}},
					},
					unscopedFileLeakRows: []querycontract.FileContent{
						{RepoID: "repo-b", RelativePath: "secret.go"},
					},
				}
				h := &ContentHandler{Content: store, Profile: querycontract.ProfileLocalAuthoritative}
				rec, raw := postContentEnvelope(t, h, scopedCtx, "/api/v0/content/files/search", mode.body)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
				}
				if store.unscopedFileCalls != 0 || store.unorderedFileCalls != 0 {
					t.Fatalf("scoped caller reached unscoped=%d unordered=%d (authz bypass!)", store.unscopedFileCalls, store.unorderedFileCalls)
				}
				bodyStr := rec.Body.String()
				if strings.Contains(bodyStr, "repo-b") {
					t.Fatalf("cross-tenant repo-b leaked into response: %s", bodyStr)
				}
				data := raw["data"].(map[string]any)
				if mode.name == "grouped" {
					if len(store.groupedCalls) != 1 || !slices.Equal(store.groupedCalls[0], []string{"repo-a"}) {
						t.Fatalf("groupedCalls = %#v, want [[repo-a]]", store.groupedCalls)
					}
					return
				}
				if len(store.searchFilesCalls) != 1 || store.searchFilesCalls[0].repoID != "repo-a" {
					t.Fatalf("searchFilesCalls = %+v, want single scoped repo-a", store.searchFilesCalls)
				}
				if order, ok := data["order"]; ok && order == "unordered" {
					t.Fatalf("scoped ordered read echoed order=%q: %s", order, bodyStr)
				}
			})
		}

		t.Run(sel.name+"/entities", func(t *testing.T) {
			t.Parallel()
			store := &fullSeamAuthzStore{
				entityRowsByRepo: map[string][]querycontract.EntityContent{
					"repo-a": {{EntityID: "e-a", RepoID: "repo-a", RelativePath: "a.go"}},
				},
				unscopedEntityLeakRows: []querycontract.EntityContent{
					{EntityID: "e-b", RepoID: "repo-b", RelativePath: "secret.go"},
				},
			}
			h := &ContentHandler{Content: store, Profile: querycontract.ProfileLocalAuthoritative}
			rec, _ := postContentEnvelope(t, h, scopedCtx, "/api/v0/content/entities/search", `{"query":"handler"`+sel.extra+`}`)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
			}
			if store.unscopedEntityCalls != 0 {
				t.Fatalf("scoped entity caller reached SearchEntitiesUnscoped %d times", store.unscopedEntityCalls)
			}
			if len(store.searchEntitiesCalls) != 1 || store.searchEntitiesCalls[0].repoID != "repo-a" {
				t.Fatalf("searchEntitiesCalls = %+v, want single scoped repo-a", store.searchEntitiesCalls)
			}
			if strings.Contains(rec.Body.String(), "repo-b") {
				t.Fatalf("cross-tenant entity repo-b leaked: %s", rec.Body.String())
			}
		})
	}
}

func TestUnscopedMethodsFailClosedForScopedCaller(t *testing.T) {
	t.Parallel()

	scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "workspace-a",
		AllowedRepositoryIDs: []string{"repo-a"},
	})
	store := &fullSeamAuthzStore{
		unscopedFileLeakRows:   []querycontract.FileContent{{RepoID: "repo-b", RelativePath: "secret.go"}},
		unscopedEntityLeakRows: []querycontract.EntityContent{{EntityID: "e-b", RepoID: "repo-b", RelativePath: "secret.go"}},
	}
	h := &ContentHandler{Content: store, Profile: querycontract.ProfileLocalAuthoritative}
	req := contentSearchRequest{Query: "handler", Order: contentSearchOrderUnordered}

	for _, tc := range []struct {
		name string
		call func(w http.ResponseWriter, r *http.Request)
	}{
		{"searchFilesUnscoped", func(w http.ResponseWriter, r *http.Request) {
			h.searchFilesUnscoped(w, r, req, store)
		}},
		{"searchFilesUnordered", func(w http.ResponseWriter, r *http.Request) {
			h.searchFilesUnordered(w, r, req, store)
		}},
		{"searchEntitiesUnscoped", func(w http.ResponseWriter, r *http.Request) {
			h.searchEntitiesUnscoped(w, r, contentSearchRequest{Query: "handler"}, store)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/api/v0/content/files/search", nil).WithContext(scopedCtx)
			tc.call(rec, r)
			if store.unscopedFileCalls != 0 || store.unorderedFileCalls != 0 || store.unscopedEntityCalls != 0 {
				t.Fatalf("%s bypassed scoped guard and hit unscoped backend", tc.name)
			}
			var raw map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if data, _ := raw["data"].(map[string]any); data != nil {
				if order, ok := data["order"]; ok && order == "unordered" {
					t.Fatalf("fail-closed response must not claim order=unordered: %+v", data)
				}
			}
		})
	}
}

func TestSearchFilesBudgetMSWhitespaceSelectors(t *testing.T) {
	t.Parallel()

	scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "workspace-a",
		AllowedRepositoryIDs: []string{"repo-a"},
	})

	cases := []struct {
		name       string
		ctx        context.Context
		body       string
		wantStatus int
		wantBudget int
	}{
		{
			name:       "unscoped whitespace repo_ids element succeeds",
			ctx:        context.Background(),
			body:       `{"query":"x","repo_ids":[" "],"budget_ms":500}`,
			wantStatus: http.StatusOK,
			wantBudget: 500,
		},
		{
			name:       "unscoped whitespace repo_id succeeds",
			ctx:        context.Background(),
			body:       `{"query":"x","repo_id":" ","budget_ms":500}`,
			wantStatus: http.StatusOK,
			wantBudget: 500,
		},
		{
			name:       "unscoped mixed empty and whitespace repo_ids succeeds",
			ctx:        context.Background(),
			body:       `{"query":"x","repo_ids":[" ",""],"budget_ms":500}`,
			wantStatus: http.StatusOK,
			wantBudget: 500,
		},
		{
			name:       "unscoped non-blank repo_ids rejected",
			ctx:        context.Background(),
			body:       `{"query":"x","repo_ids":["repo-a"],"budget_ms":500}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "unscoped whitespace plus non-blank repo_ids rejected",
			ctx:        context.Background(),
			body:       `{"query":"x","repo_ids":[" ","repo-a"],"budget_ms":500}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "unscoped non-blank repo_id rejected",
			ctx:        context.Background(),
			body:       `{"query":"x","repo_id":"repo-a","budget_ms":500}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "scoped caller with whitespace repo_ids still rejected",
			ctx:        scopedCtx,
			body:       `{"query":"x","repo_ids":[" "],"budget_ms":500}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "scoped caller with whitespace repo_id still rejected",
			ctx:        scopedCtx,
			body:       `{"query":"x","repo_id":" ","budget_ms":500}`,
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := &unscopedSearchStore{}
			h := &ContentHandler{Content: store, Profile: querycontract.ProfileLocalAuthoritative}
			rec, _ := postFileSearch(t, h, tc.ctx, tc.body)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantStatus == http.StatusOK {
				if store.calls != 1 || store.gotArg.budgetMS != tc.wantBudget {
					t.Fatalf("calls = %d, budgetMS = %d; want calls=1, budgetMS=%d", store.calls, store.gotArg.budgetMS, tc.wantBudget)
				}
			} else {
				if store.calls != 0 {
					t.Fatalf("unscoped store called %d times on 400", store.calls)
				}
				if !strings.Contains(rec.Body.String(), "budget_ms") {
					t.Fatalf("400 body = %s, want budget_ms rejection message", rec.Body.String())
				}
			}
		})
	}
}
