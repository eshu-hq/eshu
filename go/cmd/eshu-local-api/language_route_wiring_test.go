// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/component"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/searchembedruntime"
)

// TestLanguageQueryRouteMountedByAPIWiring proves the hoisted language-query
// mount (#6060 lane A) survived cmd/api wiring: LanguageQueryHandler lives
// in root package query and mounts from APIRouter.Mount via its own Language
// field, so deleting the Language entry from the router literal below would
// silently unmount POST /api/v0/code/language-query (mux.Handler reports an
// empty pattern for unmounted routes; a status-code probe cannot distinguish
// unmounted from erroring). The router is built with nil stores exactly as
// the wiring tolerates: construction performs no I/O, only assignment.
func TestLanguageQueryRouteMountedByAPIWiring(t *testing.T) {
	t.Parallel()

	router, err := newRouterWithSemanticEmbedding(
		nil, nil, nil, nil, nil,
		query.ProfileLocalAuthoritative,
		query.GraphBackendNeo4j,
		slog.Default(),
		nil,
		searchembedruntime.Config{},
		"",
		component.Policy{},
		query.GovernanceStatusConfig{},
		nil,
		false,
		"",
	)
	if err != nil {
		t.Fatalf("newRouterWithSemanticEmbedding() error = %v", err)
	}
	mux := http.NewServeMux()
	router.Mount(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v0/code/language-query", nil)
	_, pattern := mux.Handler(req)
	if pattern != "POST /api/v0/code/language-query" {
		t.Fatalf("mux pattern = %q, want POST /api/v0/code/language-query (Language entry missing from api wiring?)", pattern)
	}
}

// TestKubernetesHandlerWiresLiveResourceReaders proves the local API builds
// the #12232 live resource store and, with a graph, the topology and repo
// binding readers; without a graph both stay nil so the routes answer 503.
func TestKubernetesHandlerWiresLiveResourceReaders(t *testing.T) {
	t.Parallel()
	handler := newKubernetesHandler(nil, nil, query.ProfileLocalAuthoritative)
	if handler.LiveObjects == nil || handler.Correlations == nil {
		t.Fatalf("live object or correlation store not wired: %+v", handler)
	}
	if handler.Topology != nil || handler.RepoBinder != nil {
		t.Fatalf("graph readers wired without a graph: %+v", handler)
	}
	handler = newKubernetesHandler(nil, stubKubernetesGraph{}, query.ProfileLocalAuthoritative)
	if handler.Topology == nil || handler.RepoBinder == nil {
		t.Fatalf("graph readers not wired with a graph: %+v", handler)
	}
}

type stubKubernetesGraph struct{}

func (stubKubernetesGraph) Run(context.Context, string, map[string]any) ([]map[string]any, error) {
	return nil, nil
}

func (stubKubernetesGraph) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, nil
}
