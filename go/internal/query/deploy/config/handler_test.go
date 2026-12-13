// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	pgdeployconfig "github.com/eshu-hq/eshu/go/internal/storage/postgres/deploy/config"
)

type fakeReader struct {
	calls []pgdeployconfig.Filter
	page  pgdeployconfig.Page
	err   error
}

func (f *fakeReader) List(_ context.Context, filter pgdeployconfig.Filter) (pgdeployconfig.Page, error) {
	f.calls = append(f.calls, filter)
	return f.page, f.err
}

type fakeGraph struct {
	runFn       func(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error)
	runSingleFn func(ctx context.Context, cypher string, params map[string]any) (map[string]any, error)
	calls       int
}

func (g *fakeGraph) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	g.calls++
	if g.runFn != nil {
		return g.runFn(ctx, cypher, params)
	}
	return nil, nil
}

func (g *fakeGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	g.calls++
	if g.runSingleFn != nil {
		return g.runSingleFn(ctx, cypher, params)
	}
	return nil, nil
}

func serveRequest(t *testing.T, h *Handler, ctx context.Context, body string) *httptest.ResponseRecorder {
	return serveRequestWithAccept(t, h, ctx, body, "")
}

func serveRequestWithAccept(t *testing.T, h *Handler, ctx context.Context, body, accept string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v0/deployment-config/query", strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestQueryDeploymentConfigEmptyGrantShortCircuitsWithoutBackendReads(t *testing.T) {
	store := &fakeReader{}
	graph := &fakeGraph{}
	h := &Handler{Store: store, Neo4j: graph}

	ctx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:      auth.AuthModeScoped,
		AllScopes: false,
	})
	rec := serveRequest(t, h, ctx, `{"service_name":"orders"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if len(store.calls) != 0 || graph.calls != 0 {
		t.Fatalf("empty grant touched backends: sqlCalls=%d graphCalls=%d", len(store.calls), graph.calls)
	}
}

func TestQueryDeploymentConfigServiceLookupIntersectsGrantsAndWithholdsSourceCache(t *testing.T) {
	store := &fakeReader{
		page: pgdeployconfig.Page{
			Items: []pgdeployconfig.Item{{
				EntityID:     "e1",
				RepoID:       "repository:granted",
				RelativePath: "WEB-INF/web.xml",
				EntityType:   "Variable",
				EntityName:   "secret_reference:future_provider:api_key",
				StartLine:    4,
				EndLine:      4,
				Language:     "deploy_config",
				SourceCache:  "MUST_BE_CLEARED_BY_HANDLER",
				ConfigKind:   "secret_reference",
				Metadata: map[string]any{
					"config_kind":           "secret_reference",
					"provider":              "future_provider",
					"key_name":              "api_key",
					"source_cache_withheld": true,
				},
			}},
		},
	}
	var seenWhere string
	graph := &fakeGraph{
		runFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			seenWhere = cypher
			return []map[string]any{{
				"id":       "workload:orders",
				"repo_id":  "repository:ungranted",
				"defining": []any{"repository:ungranted", "repository:granted"},
			}}, nil
		},
	}
	h := &Handler{Store: store, Neo4j: graph}

	ctx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repository:granted"},
	})
	rec := serveRequestWithAccept(t, h, ctx, `{"service_name":"orders","provider":"future_provider"}`, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "MUST_BE_CLEARED_BY_HANDLER") {
		t.Fatalf("response leaked source_cache: %s", rec.Body.String())
	}
	if len(store.calls) != 1 || len(store.calls[0].RepoIDs) != 1 || store.calls[0].RepoIDs[0] != "repository:granted" {
		t.Fatalf("store calls = %+v, want strictly [repository:granted]", store.calls)
	}
	if store.calls[0].Provider != "future_provider" {
		t.Fatalf("tolerant provider lost: %q", store.calls[0].Provider)
	}
	if strings.Contains(seenWhere, "\nAND") || strings.Contains(seenWhere, "\tAND") {
		t.Fatalf("cypher WHERE violated single-line NornicDB rule:\n%s", seenWhere)
	}

	var env struct {
		Data struct {
			Items      []pgdeployconfig.Item `json:"items"`
			Count      int                   `json:"count"`
			Pagination struct {
				Mode               string `json:"mode"`
				TotalCount         int    `json:"total_count"`
				TotalCountAccuracy string `json:"total_count_accuracy"`
				HasMore            bool   `json:"has_more"`
			} `json:"pagination"`
		} `json:"data"`
		Truth map[string]any `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if env.Data.Count != 1 || len(env.Data.Items) != 1 || env.Data.Items[0].SourceCache != "" {
		t.Fatalf("unexpected decoded envelope: %+v", env)
	}
	if env.Data.Pagination.Mode != "cursor" || env.Data.Pagination.TotalCount != 1 || env.Data.Pagination.TotalCountAccuracy != "exact" || env.Data.Pagination.HasMore {
		t.Fatalf("unexpected pagination: %+v", env.Data.Pagination)
	}
	if env.Truth == nil {
		t.Fatalf("missing truth envelope")
	}
}

func TestQueryDeploymentConfigServiceWithoutGrantedReposSkipsPostgres(t *testing.T) {
	store := &fakeReader{}
	graph := &fakeGraph{
		runFn: func(context.Context, string, map[string]any) ([]map[string]any, error) {
			return []map[string]any{{
				"id":       "workload:other",
				"repo_id":  "repository:ungranted",
				"defining": []any{"repository:ungranted"},
			}}, nil
		},
	}
	h := &Handler{Store: store, Neo4j: graph}
	ctx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repository:granted"},
	})
	rec := serveRequest(t, h, ctx, `{"service_id":"workload:other"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if len(store.calls) != 0 {
		t.Fatalf("expected 0 Postgres calls when no workload repo is granted, got %d", len(store.calls))
	}
}

func TestQueryDeploymentConfigRepoSelectorDeniesUngrantedRepository(t *testing.T) {
	store := &fakeReader{}
	graph := &fakeGraph{
		runFn: func(context.Context, string, map[string]any) ([]map[string]any, error) {
			return nil, nil
		},
	}
	h := &Handler{Store: store, Neo4j: graph}
	ctx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repository:granted"},
	})
	rec := serveRequest(t, h, ctx, `{"repo_id":"repository:secret_other"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("ungranted repo status = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
	if len(store.calls) != 0 {
		t.Fatalf("expected 0 Postgres calls for ungranted repo, got %d", len(store.calls))
	}
}

func TestQueryDeploymentConfigValidationAndPaginationCursorRoundTrip(t *testing.T) {
	store := &fakeReader{
		page: pgdeployconfig.Page{
			Items:     []pgdeployconfig.Item{{EntityID: "e1", RepoID: "repository:a", RelativePath: "a.xml", StartLine: 1}},
			Truncated: true,
			NextCursor: &pgdeployconfig.Cursor{
				RepoID: "repository:a", RelativePath: "a.xml", StartLine: 1, EntityID: "e1",
			},
		},
	}
	allScope := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:      auth.AuthModeShared,
		AllScopes: true,
	})

	bad := serveRequest(t, &Handler{Store: store}, allScope, `{"unknown_field":1}`)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d, want 400", bad.Code)
	}

	badKind := serveRequest(t, &Handler{Store: store}, allScope, `{"config_kind":"invalid_kind"}`)
	if badKind.Code != http.StatusBadRequest {
		t.Fatalf("invalid config_kind status = %d, want 400", badKind.Code)
	}

	okRec := serveRequest(t, &Handler{Store: store}, allScope, `{"config_kind":"datasource","limit":25}`)
	if okRec.Code != http.StatusOK {
		t.Fatalf("valid request status = %d, want 200; body=%s", okRec.Code, okRec.Body.String())
	}
	var pageBody struct {
		NextCursor string `json:"next_cursor"`
		Truncated  bool   `json:"truncated"`
	}
	if err := json.Unmarshal(okRec.Body.Bytes(), &pageBody); err != nil {
		t.Fatalf("decode page: %v", err)
	}
	if !pageBody.Truncated || pageBody.NextCursor == "" {
		t.Fatalf("expected truncated=true and non-empty next_cursor, got %+v", pageBody)
	}

	nextRec := serveRequest(t, &Handler{Store: store}, allScope, `{"cursor":"`+pageBody.NextCursor+`"}`)
	if nextRec.Code != http.StatusOK {
		t.Fatalf("cursor follow-up status = %d, want 200; body=%s", nextRec.Code, nextRec.Body.String())
	}
	if got := store.calls[len(store.calls)-1].After; got == nil || got.EntityID != "e1" || got.StartLine != 1 {
		t.Fatalf("cursor not forwarded to store: %+v", got)
	}
}
