// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type recordingCoreSearchKeyGraph struct {
	mu      sync.Mutex
	queries []string
}

func (g *recordingCoreSearchKeyGraph) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	g.mu.Lock()
	g.queries = append(g.queries, cypher)
	g.mu.Unlock()
	switch {
	case strings.HasPrefix(cypher, "SHOW INDEXES"):
		return []map[string]any{{"state": "ONLINE"}}, nil
	case strings.Contains(cypher, "AS unkeyed"):
		return []map[string]any{{"unkeyed": int64(0)}}, nil
	case strings.Contains(cypher, "db.index.fulltext.queryNodes('infra_search_key_ft'"):
		return []map[string]any{{"id": "cloud:ft-orders", "name": "my-orders-db"}}, nil
	default:
		return nil, nil
	}
}

func (g *recordingCoreSearchKeyGraph) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, errors.New("RunSingle not expected")
}

func (g *recordingCoreSearchKeyGraph) snapshotQueries() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.queries...)
}

func (g *recordingCoreSearchKeyGraph) clearQueries() {
	g.mu.Lock()
	g.queries = nil
	g.mu.Unlock()
}

func TestBuildCoreRouterWiresInfraSearchKeyOnEntitiesAndInfra(t *testing.T) {
	t.Parallel()

	env := func(v string) func(string) string {
		return func(key string) string {
			if key == "ESHU_INFRA_SEARCH_KEY_READ" {
				return v
			}
			return ""
		}
	}

	t.Run("unset_defaults_off_and_emits_no_call_tokens", func(t *testing.T) {
		t.Parallel()

		graph := &recordingCoreSearchKeyGraph{}
		router, err := BuildCoreRouter(CoreServeDeps{
			Profile:      ProfileLocalAuthoritative,
			GraphBackend: GraphBackendNeo4j,
			Graph:        graph,
			Getenv:       env(""),
		})
		if err != nil {
			t.Fatalf("BuildCoreRouter() error = %v", err)
		}
		if router.Infra == nil || router.Infra.SearchKey == nil {
			t.Fatalf("router.Infra.SearchKey = nil, want disabled reader")
		}
		if router.Entities == nil || router.Entities.InfraSearchKey == nil {
			t.Fatalf("router.Entities.InfraSearchKey = nil, want same reader as router.Infra.SearchKey")
		}
		if router.Entities.InfraSearchKey != router.Infra.SearchKey {
			t.Fatalf("router.Entities.InfraSearchKey (%p) != router.Infra.SearchKey (%p)",
				router.Entities.InfraSearchKey, router.Infra.SearchKey)
		}
		if router.Entities.InfraSearchKey.Enabled {
			t.Fatalf("router.Entities.InfraSearchKey.Enabled = true, want false when unset")
		}
		if router.Entities.InfraSearchKey.Readiness != nil {
			t.Fatalf("router.Entities.InfraSearchKey.Readiness != nil when GraphDriven=false")
		}

		req := httptest.NewRequest(http.MethodPost, "/api/v0/entities/resolve",
			bytes.NewBufferString(`{"name":"orders","type":"cloud_resource","limit":5}`))
		req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{Mode: AuthModeShared, AllScopes: true}))
		rec := httptest.NewRecorder()
		router.Entities.ResolveEntity(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("ResolveEntity status = %d, want 200 body=%s", rec.Code, rec.Body.String())
		}
		for _, q := range graph.snapshotQueries() {
			if strings.Contains(strings.ToUpper(q), "CALL") {
				t.Fatalf("default ResolveEntity Cypher contained CALL token:\n%s", q)
			}
		}
	})

	t.Run("enabled_on_driven_neo4j_wires_same_ready_reader", func(t *testing.T) {
		t.Parallel()

		graph := &recordingCoreSearchKeyGraph{}
		router, err := BuildCoreRouter(CoreServeDeps{
			Profile:      ProfileLocalAuthoritative,
			GraphBackend: GraphBackendNeo4j,
			GraphDriven:  true,
			Graph:        graph,
			Getenv:       env("on"),
		})
		if err != nil {
			t.Fatalf("BuildCoreRouter() error = %v", err)
		}
		if router.Infra == nil || router.Infra.SearchKey == nil {
			t.Fatalf("router.Infra.SearchKey = nil, want enabled reader")
		}
		if router.Entities == nil || router.Entities.InfraSearchKey == nil {
			t.Fatalf("router.Entities.InfraSearchKey = nil, want same reader as router.Infra.SearchKey")
		}
		if router.Entities.InfraSearchKey != router.Infra.SearchKey {
			t.Fatalf("router.Entities.InfraSearchKey (%p) != router.Infra.SearchKey (%p)",
				router.Entities.InfraSearchKey, router.Infra.SearchKey)
		}
		if !router.Entities.InfraSearchKey.Enabled || router.Entities.InfraSearchKey.Readiness == nil {
			t.Fatalf("Entities.InfraSearchKey = %+v, want enabled with readiness", router.Entities.InfraSearchKey)
		}

		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for !router.Entities.InfraSearchKey.Readiness.Current().Ready {
			select {
			case <-timer.C:
				t.Fatalf("Entities.InfraSearchKey readiness = %+v after 5s, want Ready",
					router.Entities.InfraSearchKey.Readiness.Current())
			case <-ticker.C:
			}
		}

		graph.clearQueries()
		req := httptest.NewRequest(http.MethodPost, "/api/v0/entities/resolve",
			bytes.NewBufferString(`{"name":"orders","type":"cloud_resource","limit":5}`))
		req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{Mode: AuthModeShared, AllScopes: true}))
		rec := httptest.NewRecorder()
		router.Entities.ResolveEntity(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("ResolveEntity status = %d, want 200 body=%s", rec.Code, rec.Body.String())
		}
		sawFulltext := false
		for _, q := range graph.snapshotQueries() {
			if strings.Contains(q, "db.index.fulltext.queryNodes('infra_search_key_ft'") {
				sawFulltext = true
				break
			}
		}
		if !sawFulltext {
			t.Fatalf("expected enabled+ready ResolveEntity fallback to invoke infra_search_key_ft; queries=%#v",
				graph.snapshotQueries())
		}
	})

	t.Run("invalid_env_fails_router_build", func(t *testing.T) {
		t.Parallel()

		_, err := BuildCoreRouter(CoreServeDeps{
			Profile:      ProfileLocalAuthoritative,
			GraphBackend: GraphBackendNeo4j,
			Getenv:       env("yes"),
		})
		if err == nil || !strings.Contains(err.Error(), "ESHU_INFRA_SEARCH_KEY_READ") {
			t.Fatalf("BuildCoreRouter() error = %v, want ESHU_INFRA_SEARCH_KEY_READ error", err)
		}
	})
}

func TestStartCoreInfraSearchKeyReadNilHandlerGuards(t *testing.T) {
	t.Parallel()

	env := func(v string) func(string) string {
		return func(key string) string {
			if key == "ESHU_INFRA_SEARCH_KEY_READ" {
				return v
			}
			return ""
		}
	}

	if err := startCoreInfraSearchKeyRead(env("yes"), nil, nil, GraphBackendNeo4j, false, nil, nil, nil); err != nil {
		t.Fatalf("startCoreInfraSearchKeyRead(nil, nil) error = %v, want nil", err)
	}

	entitiesOnly := &EntityHandler{}
	if err := startCoreInfraSearchKeyRead(env("on"), nil, entitiesOnly, GraphBackendNornicDB, true, nil, nil, nil); err != nil {
		t.Fatalf("startCoreInfraSearchKeyRead(nil, entities) error = %v", err)
	}
	if entitiesOnly.InfraSearchKey == nil || !entitiesOnly.InfraSearchKey.Enabled || entitiesOnly.InfraSearchKey.Readiness != nil {
		t.Fatalf("entitiesOnly.InfraSearchKey = %+v, want enabled with no readiness", entitiesOnly.InfraSearchKey)
	}

	infraOnly := &InfraHandler{}
	if err := startCoreInfraSearchKeyRead(env(""), infraOnly, nil, GraphBackendNeo4j, false, nil, nil, nil); err != nil {
		t.Fatalf("startCoreInfraSearchKeyRead(infra, nil) error = %v", err)
	}
	if infraOnly.SearchKey == nil || infraOnly.SearchKey.Enabled || infraOnly.SearchKey.Readiness != nil {
		t.Fatalf("infraOnly.SearchKey = %+v, want disabled with no readiness", infraOnly.SearchKey)
	}

	infra := &InfraHandler{}
	entities := &EntityHandler{}
	if err := startCoreInfraSearchKeyRead(env("on"), infra, entities, GraphBackendNornicDB, true, nil, nil, nil); err != nil {
		t.Fatalf("startCoreInfraSearchKeyRead(infra, entities) error = %v", err)
	}
	if entities.InfraSearchKey == nil || entities.InfraSearchKey != infra.SearchKey {
		t.Fatalf("entities.InfraSearchKey = %p, want %p", entities.InfraSearchKey, infra.SearchKey)
	}
}
