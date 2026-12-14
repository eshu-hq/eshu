// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	pgworkitem "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
)

type recordingWorkItemsReadModelStore struct {
	items        []Item
	detail       *Item
	lastList     ListFilter
	lastDetail   DetailFilter
	listCalled   bool
	detailCalled bool
}

func (s *recordingWorkItemsReadModelStore) ListWorkItems(_ context.Context, filter ListFilter) ([]Item, error) {
	s.listCalled = true
	s.lastList = filter
	return append([]Item(nil), s.items...), nil
}

func (s *recordingWorkItemsReadModelStore) GetWorkItemDetail(_ context.Context, filter DetailFilter) (*Item, error) {
	s.detailCalled = true
	s.lastDetail = filter
	if s.detail == nil {
		return nil, nil
	}
	copyItem := *s.detail
	return &copyItem, nil
}

func TestWorkItemsListHandlerPaginationFiltersAndScopedAuthz(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 4, 10, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 4, 9, 12, 0, 0, 0, time.UTC)
	store := &recordingWorkItemsReadModelStore{
		items: []Item{
			{
				ScopeID: "scope-jira-1", Provider: "jira", ProviderWorkItemID: "1001",
				WorkItemKey: "PLAT-101", ProjectKey: "PLAT", IssueType: "Story",
				Status: "In Progress", Priority: "High", Summary: "Wire Vault search",
				EpicKey: "PLAT-10", Labels: []string{"goal5"},
				LinkedRepositoryIDs: []string{"repo-granted", "repo-other"},
				ExternalLinks: []pgworkitem.ExternalLink{
					{LinkedRepositoryID: "repo-granted", SanitizedURL: "https://github.com/org/granted/pull/1"},
					{LinkedRepositoryID: "repo-other", SanitizedURL: "https://github.com/org/other/pull/2"},
				},
				UpdatedAt: &t1, ObservedAt: t1,
			},
			{
				ScopeID: "scope-jira-1", Provider: "jira", ProviderWorkItemID: "1002",
				WorkItemKey: "PLAT-102", ProjectKey: "PLAT", IssueType: "Bug",
				Status: "Open", UpdatedAt: &t2, ObservedAt: t2,
			},
		},
	}
	handler := &Handler{ReadModel: store, Profile: querycontract.ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/work-items?project_key=PLAT&status=In+Progress&issue_type=Story&priority=High&epic_key=PLAT-10&sprint_name=S1&sprint_state=active&label=goal5&component=api&q=vault&limit=1",
		nil,
	)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	if store.lastList.ProjectKey != "PLAT" || store.lastList.Status != "In Progress" ||
		store.lastList.IssueType != "Story" || store.lastList.Priority != "High" ||
		store.lastList.EpicKey != "PLAT-10" || store.lastList.SprintName != "S1" ||
		store.lastList.SprintState != "active" || store.lastList.Label != "goal5" ||
		store.lastList.Component != "api" || store.lastList.Query != "vault" ||
		store.lastList.Limit != 2 {
		t.Fatalf("filters not threaded: %+v", store.lastList)
	}
	var env struct {
		Data struct {
			Items      []Item `json:"items"`
			Count      int    `json:"count"`
			Truncated  bool   `json:"truncated"`
			NextCursor string `json:"next_cursor"`
		} `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if env.Truth == nil || env.Truth.Capability != ListCapability {
		t.Fatalf("unexpected truth: %+v", env.Truth)
	}
	if len(env.Data.Items) != 1 || !env.Data.Truncated || env.Data.NextCursor == "" {
		t.Fatalf("unexpected page: %+v", env.Data)
	}

	// Cursor continuation with matching filter decodes keyset.
	nextReq := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/work-items?project_key=PLAT&status=In+Progress&issue_type=Story&priority=High&epic_key=PLAT-10&sprint_name=S1&sprint_state=active&label=goal5&component=api&q=vault&limit=1&cursor="+env.Data.NextCursor,
		nil,
	)
	nextW := httptest.NewRecorder()
	mux.ServeHTTP(nextW, nextReq)
	if nextW.Code != http.StatusOK {
		t.Fatalf("cursor follow status = %d, want 200; body = %s", nextW.Code, nextW.Body.String())
	}
	if store.lastList.After == nil || store.lastList.After.WorkItemKey != "PLAT-101" {
		t.Fatalf("cursor keyset not decoded: %+v", store.lastList.After)
	}

	// Cursor with mismatched filter returns 400.
	badW := httptest.NewRecorder()
	mux.ServeHTTP(badW, httptest.NewRequest(http.MethodGet, "/api/v0/work-items?project_key=OTHER&cursor="+env.Data.NextCursor, nil))
	if badW.Code != http.StatusBadRequest {
		t.Fatalf("mismatched cursor status = %d, want 400", badW.Code)
	}

	// Scoped token binds AllowedRepositoryIDs and strips ungranted sibling links.
	scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repo-granted"},
	})
	scopedReq := httptest.NewRequest(http.MethodGet, "/api/v0/work-items?limit=1", nil).WithContext(scopedCtx)
	scopedW := httptest.NewRecorder()
	mux.ServeHTTP(scopedW, scopedReq)
	if scopedW.Code != http.StatusOK {
		t.Fatalf("scoped status = %d, want 200", scopedW.Code)
	}
	if len(store.lastList.AllowedRepositoryIDs) != 1 || store.lastList.AllowedRepositoryIDs[0] != "repo-granted" {
		t.Fatalf("AllowedRepositoryIDs = %v, want [repo-granted]", store.lastList.AllowedRepositoryIDs)
	}
	if strings.Contains(scopedW.Body.String(), "repo-other") {
		t.Fatalf("scoped response leaked ungranted sibling repo: %s", scopedW.Body.String())
	}

	// Empty grant short-circuits without touching store.
	emptyStore := &recordingWorkItemsReadModelStore{}
	emptyMux := http.NewServeMux()
	(&Handler{ReadModel: emptyStore, Profile: querycontract.ProfileProduction}).Mount(emptyMux)
	emptyCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode: auth.AuthModeScoped,
	})
	emptyW := httptest.NewRecorder()
	emptyMux.ServeHTTP(emptyW, httptest.NewRequest(http.MethodGet, "/api/v0/work-items?limit=10", nil).WithContext(emptyCtx))
	if emptyW.Code != http.StatusOK || emptyStore.listCalled {
		t.Fatalf("empty grant code=%d listCalled=%v, want 200/false", emptyW.Code, emptyStore.listCalled)
	}
}

func TestWorkItemDetailByteIdentical404ForMissingAndOutOfScope(t *testing.T) {
	t.Parallel()

	store := &recordingWorkItemsReadModelStore{detail: nil}
	handler := &Handler{ReadModel: store, Profile: querycontract.ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)

	// Unscoped missing item -> 404.
	missingReq := httptest.NewRequest(http.MethodGet, "/api/v0/work-items/PLAT-999", nil)
	missingReq.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	missingW := httptest.NewRecorder()
	mux.ServeHTTP(missingW, missingReq)
	if missingW.Code != http.StatusNotFound {
		t.Fatalf("missing status = %d, want 404; body = %s", missingW.Code, missingW.Body.String())
	}

	// Scoped out-of-grant (store returns nil because linked_repository_ids && $grant did not match) -> byte-identical 404.
	scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repo-granted"},
	})
	outOfScopeReq := httptest.NewRequest(http.MethodGet, "/api/v0/work-items/PLAT-999", nil).WithContext(scopedCtx)
	outOfScopeReq.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	outOfScopeW := httptest.NewRecorder()
	mux.ServeHTTP(outOfScopeW, outOfScopeReq)
	if outOfScopeW.Code != http.StatusNotFound {
		t.Fatalf("out-of-scope status = %d, want 404", outOfScopeW.Code)
	}
	if !bytes.Equal(missingW.Body.Bytes(), outOfScopeW.Body.Bytes()) {
		t.Fatalf("404 bodies differ:\nmissing:      %s\nout-of-scope: %s", missingW.Body.String(), outOfScopeW.Body.String())
	}

	// Empty grant -> byte-identical 404 without touching store.
	emptyStore := &recordingWorkItemsReadModelStore{}
	emptyMux := http.NewServeMux()
	(&Handler{ReadModel: emptyStore, Profile: querycontract.ProfileProduction}).Mount(emptyMux)
	emptyCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode: auth.AuthModeScoped,
	})
	emptyReq := httptest.NewRequest(http.MethodGet, "/api/v0/work-items/PLAT-999", nil).WithContext(emptyCtx)
	emptyReq.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	emptyW := httptest.NewRecorder()
	emptyMux.ServeHTTP(emptyW, emptyReq)
	if emptyW.Code != http.StatusNotFound || emptyStore.detailCalled {
		t.Fatalf("empty grant code=%d detailCalled=%v, want 404/false", emptyW.Code, emptyStore.detailCalled)
	}
	if !bytes.Equal(missingW.Body.Bytes(), emptyW.Body.Bytes()) {
		t.Fatalf("empty-grant 404 body differs:\nmissing:     %s\nempty-grant: %s", missingW.Body.String(), emptyW.Body.String())
	}
}

func TestWorkItemEvidenceRouteStillTakesPrecedenceOverDetailWildcard(t *testing.T) {
	t.Parallel()

	rmStore := &recordingWorkItemsReadModelStore{}
	handler := &Handler{ReadModel: rmStore, Profile: querycontract.ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)

	// Missing limit on /evidence hits listWorkItemEvidence (400), NOT getWorkItemDetail.
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v0/work-items/evidence", nil))
	if w.Code != http.StatusBadRequest || rmStore.detailCalled {
		t.Fatalf("/evidence routed wrongly: code=%d detailCalled=%v", w.Code, rmStore.detailCalled)
	}
}

func TestBuildWorkItemsSQLUsesIndexedPredicatesAndGrant(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 10, 12, 0, 0, 0, time.UTC)
	listSQL, listArgs := buildListWorkItemsSQL(ListFilter{
		ProjectKey:           "PLAT",
		Status:               "Open",
		Label:                "goal5",
		LinkedRepositoryID:   "repo-1",
		Query:                "vault search",
		AllowedRepositoryIDs: []string{"repo-1"},
		After: &ListKeyset{
			UpdatedAt: &now, WorkItemKey: "PLAT-1", ScopeID: "s1", Provider: "jira", ProviderWorkItemID: "1",
		},
		Limit: 26,
	})
	for _, want := range []string{
		"FROM work_items_current",
		"project_key = $1",
		"status = $2",
		"labels @> ARRAY[$3]::text[]",
		"linked_repository_ids @> ARRAY[$4]::text[]",
		"to_tsvector('english'::regconfig, summary || ' ' || work_item_key) @@ websearch_to_tsquery('english'::regconfig, $5)",
		"linked_repository_ids && $6::text[]",
		"ORDER BY updated_at DESC, work_item_key ASC, scope_id ASC, provider ASC, provider_work_item_id ASC",
	} {
		if !strings.Contains(listSQL, want) {
			t.Fatalf("list SQL missing %q:\n%s", want, listSQL)
		}
	}
	if strings.Contains(listSQL, "NULLS LAST") {
		t.Fatalf("list SQL must match migration 501/504 updated_at DESC (NULLS FIRST), got:\n%s", listSQL)
	}
	if len(listArgs) != 12 {
		t.Fatalf("len(listArgs) = %d, want 12", len(listArgs))
	}

	nilCursorSQL, _ := buildListWorkItemsSQL(ListFilter{
		After: &ListKeyset{WorkItemKey: "PLAT-1", ScopeID: "s1", Provider: "jira", ProviderWorkItemID: "1"},
		Limit: 10,
	})
	if !strings.Contains(nilCursorSQL, "updated_at IS NOT NULL OR (updated_at IS NULL AND") {
		t.Fatalf("nil updated_at cursor must include non-NULL rows under NULLS FIRST:\n%s", nilCursorSQL)
	}

	detailSQL, detailArgs := buildWorkItemDetailSQL(DetailFilter{
		WorkItemKey:          "PLAT-101",
		ScopeID:              "s1",
		AllowedRepositoryIDs: []string{"repo-1"},
	})
	for _, want := range []string{
		"work_item_key = $1",
		"scope_id = $2",
		"linked_repository_ids && $3::text[]",
		"LIMIT 1",
	} {
		if !strings.Contains(detailSQL, want) {
			t.Fatalf("detail SQL missing %q:\n%s", want, detailSQL)
		}
	}
	if len(detailArgs) != 3 {
		t.Fatalf("len(detailArgs) = %d, want 3", len(detailArgs))
	}
}

func TestScopedWorkItemRedactsIssueLinksAndEmptyRepoExternalLinks(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 4, 10, 12, 0, 0, 0, time.UTC)
	sample := Item{
		ScopeID: "scope-jira-1", Provider: "jira", ProviderWorkItemID: "1001",
		WorkItemKey: "PLAT-101", ProjectKey: "PLAT", IssueType: "Story",
		Status: "In Progress", Summary: "Scoped link redaction",
		LinkedRepositoryIDs: []string{"repo-granted", "repo-other"},
		IssueLinks: []pgworkitem.IssueLink{
			{LinkType: "Blocks", Direction: "outward", TargetWorkItemKey: "SECRET-99", TargetSummary: "Confidential target"},
		},
		ExternalLinks: []pgworkitem.ExternalLink{
			{LinkedRepositoryID: "repo-granted", SanitizedURL: "https://github.com/org/granted/pull/1"},
			{LinkedRepositoryID: "repo-other", SanitizedURL: "https://github.com/org/other/pull/2"},
			{LinkedRepositoryID: "", SanitizedURL: "https://pagerduty.example/incidents/P123"},
		},
		UpdatedAt: &t1, ObservedAt: t1,
	}
	store := &recordingWorkItemsReadModelStore{
		items:  []Item{sample},
		detail: &sample,
	}
	handler := &Handler{ReadModel: store, Profile: querycontract.ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)

	scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repo-granted"},
	})

	// Scoped list: strips IssueLinks, ungranted ExternalLinks, and empty-repo ExternalLinks.
	listW := httptest.NewRecorder()
	mux.ServeHTTP(listW, httptest.NewRequest(http.MethodGet, "/api/v0/work-items?limit=10", nil).WithContext(scopedCtx))
	if listW.Code != http.StatusOK {
		t.Fatalf("scoped list code = %d, want 200; body=%s", listW.Code, listW.Body.String())
	}
	if body := listW.Body.String(); strings.Contains(body, "SECRET-99") || strings.Contains(body, "Confidential target") || strings.Contains(body, "pagerduty.example") || strings.Contains(body, "repo-other") {
		t.Fatalf("scoped list leaked ungranted links: %s", body)
	}
	if !strings.Contains(listW.Body.String(), "github.com/org/granted/pull/1") {
		t.Fatalf("scoped list dropped granted external link: %s", listW.Body.String())
	}

	// Scoped detail: strips IssueLinks, ungranted ExternalLinks, and empty-repo ExternalLinks.
	detailW := httptest.NewRecorder()
	mux.ServeHTTP(detailW, httptest.NewRequest(http.MethodGet, "/api/v0/work-items/PLAT-101", nil).WithContext(scopedCtx))
	if detailW.Code != http.StatusOK {
		t.Fatalf("scoped detail code = %d, want 200; body=%s", detailW.Code, detailW.Body.String())
	}
	if body := detailW.Body.String(); strings.Contains(body, "SECRET-99") || strings.Contains(body, "Confidential target") || strings.Contains(body, "pagerduty.example") || strings.Contains(body, "repo-other") {
		t.Fatalf("scoped detail leaked ungranted links: %s", body)
	}
	if !strings.Contains(detailW.Body.String(), "github.com/org/granted/pull/1") {
		t.Fatalf("scoped detail dropped granted external link: %s", detailW.Body.String())
	}

	// Unscoped list & detail keep both IssueLinks and empty-repo ExternalLinks.
	unscopedListW := httptest.NewRecorder()
	mux.ServeHTTP(unscopedListW, httptest.NewRequest(http.MethodGet, "/api/v0/work-items?limit=10", nil))
	if body := unscopedListW.Body.String(); !strings.Contains(body, "SECRET-99") || !strings.Contains(body, "pagerduty.example") {
		t.Fatalf("unscoped list should retain IssueLinks and empty-repo ExternalLinks: %s", body)
	}
	unscopedDetailW := httptest.NewRecorder()
	mux.ServeHTTP(unscopedDetailW, httptest.NewRequest(http.MethodGet, "/api/v0/work-items/PLAT-101", nil))
	if body := unscopedDetailW.Body.String(); !strings.Contains(body, "SECRET-99") || !strings.Contains(body, "pagerduty.example") {
		t.Fatalf("unscoped detail should retain IssueLinks and empty-repo ExternalLinks: %s", body)
	}
}

func TestWorkItemDetailRejectsReservedOrBlankKey(t *testing.T) {
	t.Parallel()

	store := &recordingWorkItemsReadModelStore{}
	handler := &Handler{ReadModel: store, Profile: querycontract.ProfileProduction}

	for _, key := range []string{"", "   ", "evidence", "EVIDENCE"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v0/work-items/"+strings.TrimSpace(key), nil)
		req.SetPathValue("work_item_key", key)
		w := httptest.NewRecorder()
		handler.getWorkItemDetail(w, req)
		if w.Code != http.StatusBadRequest || store.detailCalled {
			t.Fatalf("key=%q: code=%d detailCalled=%v, want 400/false", key, w.Code, store.detailCalled)
		}
	}
}
