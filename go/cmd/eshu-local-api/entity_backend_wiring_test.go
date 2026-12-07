// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/component"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/searchembedruntime"
)

// TestEntityHandlerReceivesGraphBackendInAPIWiring proves newRouterWithSemanticEmbedding hands the
// parsed graph backend to the EntityHandler (#7380). Dropping the field would
// silently keep Neo4j on the 16-statement per-label entity-context loop; the dialect selector
// treats an unset backend as NornicDB. Neo4j is used because it differs from the
// unset default.
func TestEntityHandlerReceivesGraphBackendInAPIWiring(t *testing.T) {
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
	if router.Entities == nil {
		t.Fatal("router.Entities = nil, want mounted EntityHandler")
	}
	if got, want := router.Entities.GraphBackend, query.GraphBackendNeo4j; got != want {
		t.Fatalf("router.Entities.GraphBackend = %q, want %q (graphBackend not passed to EntityHandler in cmd/api wiring)", got, want)
	}
}

// TestStartInfraSearchKeyReadWiresEntityHandler proves startInfraSearchKeyRead
// wires EntityHandler.InfraSearchKey to the exact same reader as
// InfraHandler.SearchKey, leaves it disabled/unarmed when unset, and tolerates
// nil infra or entity handler pointers.
func TestStartInfraSearchKeyReadWiresEntityHandler(t *testing.T) {
	t.Parallel()

	env := func(v string) func(string) string {
		return func(key string) string {
			if key == "ESHU_INFRA_SEARCH_KEY_READ" {
				return v
			}
			return ""
		}
	}

	t.Run("unset_leaves_disabled_and_unarmed", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)

		infra := &query.InfraHandler{}
		entities := &query.EntityHandler{}
		if err := startInfraSearchKeyRead(ctx, env(""), infra, entities, query.GraphBackendNeo4j, false, nil, nil, nil); err != nil {
			t.Fatalf("startInfraSearchKeyRead() error = %v", err)
		}
		if entities.InfraSearchKey == nil || entities.InfraSearchKey != infra.SearchKey {
			t.Fatalf("Entities.InfraSearchKey = %p, want same reader as Infra.SearchKey (%p)", entities.InfraSearchKey, infra.SearchKey)
		}
		if entities.InfraSearchKey.Enabled || entities.InfraSearchKey.Readiness != nil {
			t.Fatalf("unset Entities.InfraSearchKey = %+v, want disabled with no readiness", entities.InfraSearchKey)
		}
	})

	t.Run("on_wires_ready_reader_to_entities_even_with_nil_infra", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)

		entities := &query.EntityHandler{}
		if err := startInfraSearchKeyRead(ctx, env("on"), nil, entities, query.GraphBackendNeo4j, true, onlineProbeGraph{}, nil, nil); err != nil {
			t.Fatalf("startInfraSearchKeyRead() error = %v", err)
		}
		if entities.InfraSearchKey == nil || !entities.InfraSearchKey.Enabled || entities.InfraSearchKey.Readiness == nil {
			t.Fatalf("Entities.InfraSearchKey = %+v, want enabled with readiness", entities.InfraSearchKey)
		}
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for !entities.InfraSearchKey.Readiness.Current().Ready {
			select {
			case <-timer.C:
				t.Fatalf("readiness = %+v after 5s, want Ready", entities.InfraSearchKey.Readiness.Current())
			case <-ticker.C:
			}
		}
	})

	t.Run("nil_infra_and_entities_noop", func(t *testing.T) {
		t.Parallel()
		if err := startInfraSearchKeyRead(context.Background(), env("yes"), nil, nil, query.GraphBackendNeo4j, false, nil, nil, nil); err != nil {
			t.Fatalf("startInfraSearchKeyRead(nil, nil) error = %v, want nil", err)
		}
	})
}
