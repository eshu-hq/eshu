// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/component"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/searchembedruntime"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgclouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgdeployconfig "github.com/eshu-hq/eshu/go/internal/storage/postgres/deploy/config"
)

type refusingRouterReadStore struct{ db.ReadStore }

var errRouterReaderRefused = errors.New("reader refused")

func (refusingRouterReadStore) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errRouterReaderRefused
}

func TestRouterUsesReadStoreForSemanticScope(t *testing.T) {
	router, err := newRouterWithSemanticEmbeddingWithReadStore(nil, refusingRouterReadStore{}, nil, nil, nil, nil, query.QueryProfile(""), query.GraphBackend(""), nil, nil, searchembedruntime.Config{}, "", component.Policy{}, query.GovernanceStatusConfig{}, nil, false, query.CookieSecureMode(""))
	if err != nil {
		t.Fatal(err)
	}
	_, err = router.SemanticSearch.ScopeResolver.ResolveSemanticSearchScope(t.Context(), "repo")
	if !errors.Is(err, errRouterReaderRefused) {
		t.Fatalf("semantic scope error = %v, want guarded reader refusal", err)
	}
	_, err = router.Infra.CloudResources.ListCloudResourceIdentities(t.Context(), query.CloudResourceListPageFilter{Limit: 1})
	if !errors.Is(err, errRouterReaderRefused) {
		t.Fatalf("cloud resource error = %v, want guarded reader refusal", err)
	}
	_, err = router.Repositories.Freshness.ReadRepositoryFreshness(t.Context(), "repo")
	if !errors.Is(err, errRouterReaderRefused) {
		t.Fatalf("freshness error = %v, want guarded reader refusal", err)
	}
	hybrid, ok := newSemanticSearchHybridWithReadStore(refusingRouterReadStore{}, searchembedruntime.Config{Enabled: true}, nil).(*query.PersistedLocalSemanticSearchHybrid)
	if !ok {
		t.Fatal("semantic hybrid is not persisted local vector backend")
	}
	_, err = hybrid.Metadata.ListActive(t.Context(), pgstatus.EshuSearchVectorMetadataFilter{ScopeID: "scope", ProviderProfileID: "local", SourceClass: "search_documents", EmbeddingModelID: "model", VectorIndexVersion: "v1", Limit: 1})
	if !errors.Is(err, errRouterReaderRefused) {
		t.Fatalf("vector metadata error = %v, want guarded reader refusal", err)
	}
	_, err = router.Admin.ReadStore.ListWorkItems(t.Context(), query.WorkItemFilter{Limit: 1})
	if !errors.Is(err, errRouterReaderRefused) {
		t.Fatalf("admin list error = %v, want guarded reader refusal", err)
	}
	_, err = router.Status.GovernanceAudit.Summary(t.Context())
	if !errors.Is(err, errRouterReaderRefused) {
		t.Fatalf("audit summary error = %v, want guarded reader refusal", err)
	}
	if router.CloudDNS == nil || router.CloudDNS.Store == nil {
		t.Fatal("router.CloudDNS.Store is nil, want wired Postgres DNS reader")
	}
	_, err = router.CloudDNS.Store.ReadDNSRecords(t.Context(), pgclouddns.Filter{AllScopes: true, Limit: 1})
	if !errors.Is(err, errRouterReaderRefused) {
		t.Fatalf("cloud dns read error = %v, want guarded reader refusal", err)
	}
	if router.DeployConfig == nil || router.DeployConfig.Store == nil {
		t.Fatal("router.DeployConfig.Store is nil, want wired Postgres deploy config reader")
	}
	_, err = router.DeployConfig.Store.List(t.Context(), pgdeployconfig.Filter{AllowAllRepos: true, Limit: 1})
	if !errors.Is(err, errRouterReaderRefused) {
		t.Fatalf("deploy config read error = %v, want guarded reader refusal", err)
	}
}

func TestRouterMountsDeploymentConfigQueryRoute(t *testing.T) {
	t.Parallel()

	router, err := newRouterWithSemanticEmbeddingWithReadStore(nil, refusingRouterReadStore{}, nil, nil, nil, nil, query.QueryProfile(""), query.GraphBackend(""), nil, nil, searchembedruntime.Config{}, "", component.Policy{}, query.GovernanceStatusConfig{}, nil, false, query.CookieSecureMode(""))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	router.Mount(mux)

	postReq := httptest.NewRequest(http.MethodPost, "/api/v0/deployment-config/query", strings.NewReader("{"))
	if _, pattern := mux.Handler(postReq); pattern != "POST /api/v0/deployment-config/query" {
		t.Fatalf("mux pattern for POST /api/v0/deployment-config/query = %q, want %q", pattern, "POST /api/v0/deployment-config/query")
	}
	badJSONRec := httptest.NewRecorder()
	mux.ServeHTTP(badJSONRec, postReq)
	if badJSONRec.Code != http.StatusBadRequest {
		t.Fatalf("POST /api/v0/deployment-config/query malformed JSON status = %d, want %d", badJSONRec.Code, http.StatusBadRequest)
	}

	readRec := httptest.NewRecorder()
	mux.ServeHTTP(readRec, httptest.NewRequest(http.MethodPost, "/api/v0/deployment-config/query", strings.NewReader("{}")))
	if readRec.Code != http.StatusInternalServerError {
		t.Fatalf("POST /api/v0/deployment-config/query with refusing reader status = %d, want %d", readRec.Code, http.StatusInternalServerError)
	}

	getRec := httptest.NewRecorder()
	mux.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/api/v0/deployment-config/query", nil))
	if getRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/v0/deployment-config/query status = %d, want %d", getRec.Code, http.StatusMethodNotAllowed)
	}
}
