// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"context"
	"testing"

	appgraph "github.com/eshu-hq/eshu/go/internal/app/reducer/graph"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/crossplane"
	"github.com/eshu-hq/eshu/go/internal/reducer/registry"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestBuildReducerCrossplaneHandlersWiresCompositionTargets(t *testing.T) {
	t.Parallel()

	handlers := BuildCrossplaneHandlers(postgres.SQLDB{}, appgraph.CanonicalWriters{}, nil)
	if handlers.CrossplaneCompositionTargets == nil {
		t.Fatal("BuildCrossplaneHandlers().CrossplaneCompositionTargets = nil, want non-nil store")
	}

	reg, err := registry.NewDefaultRegistry(registry.DefaultHandlers{
		FactLoader: noopCrossplaneFactLoader{},
		CrossplaneHandlers: registry.CrossplaneHandlers{
			CrossplaneSatisfiedByEdgeWriter: noopCrossplaneEdgeWriter{},
			CrossplaneCompositionTargets:    handlers.CrossplaneCompositionTargets,
		},
	})
	if err != nil {
		t.Fatalf("NewDefaultRegistry(): %v", err)
	}
	def, ok := reg.Definition(reducer.DomainCrossplaneSatisfiedByMaterialization)
	if !ok {
		t.Fatal("DomainCrossplaneSatisfiedByMaterialization not registered")
	}
	h, ok := def.Handler.(crossplane.CrossplaneSatisfiedByMaterializationHandler)
	if !ok {
		t.Fatalf("handler type = %T, want CrossplaneSatisfiedByMaterializationHandler", def.Handler)
	}
	if h.CompositionTargets == nil {
		t.Fatal("wired CrossplaneSatisfiedByMaterializationHandler.CompositionTargets = nil, want non-nil")
	}
}

type noopCrossplaneFactLoader struct{}

func (noopCrossplaneFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return nil, nil
}

func (noopCrossplaneFactLoader) ListFactsByKind(context.Context, string, string, string) ([]facts.Envelope, error) {
	return nil, nil
}

type noopCrossplaneEdgeWriter struct{}

func (noopCrossplaneEdgeWriter) WriteCrossplaneSatisfiedByEdges(context.Context, []map[string]any, string, string, string) error {
	return nil
}

func (noopCrossplaneEdgeWriter) RetractCrossplaneSatisfiedByEdges(context.Context, []string, string, string) error {
	return nil
}
