// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/semantic"
)

// semanticEntityMaterializationHandler finds the reducercontract.DomainSemanticEntityMaterialization
// definition implementedDefaultDomainDefinitions built and returns its handler,
// failing the test if the domain or its handler type is missing.
func semanticEntityMaterializationHandler(t *testing.T, definitions []DomainDefinition) semantic.Handler {
	t.Helper()

	for _, def := range definitions {
		if def.Domain != reducercontract.DomainSemanticEntityMaterialization {
			continue
		}
		handler, ok := def.Handler.(semantic.Handler)
		if !ok {
			t.Fatalf("reducercontract.DomainSemanticEntityMaterialization handler type = %T, want semantic.Handler", def.Handler)
		}
		return handler
	}

	t.Fatal("implementedDefaultDomainDefinitions() did not return a reducercontract.DomainSemanticEntityMaterialization definition")
	return semantic.Handler{}
}

// TestImplementedDefaultDomainDefinitionsLeavesSemanticEntityRepairQueueNilWithoutRootQueue
// covers the #6061 nil-guard in defaults_domain_catalog.go: when
// DefaultHandlers.GraphProjectionRepairQueue is nil, the built handler's
// RepairQueue must stay nil as an interface value, not a non-nil interface
// wrapping a nil semanticEntityRepairQueueAdapter.queue. Without the guard,
// assigning semanticEntityRepairQueueAdapter{queue: nil} unconditionally
// produces exactly that typed-nil-in-interface: RepairQueue != nil would be
// true, and the handler would dereference the nil queue on publish failure.
func TestImplementedDefaultDomainDefinitionsLeavesSemanticEntityRepairQueueNilWithoutRootQueue(t *testing.T) {
	t.Parallel()

	definitions := implementedDefaultDomainDefinitions(DefaultHandlers{})

	handler := semanticEntityMaterializationHandler(t, definitions)
	if handler.RepairQueue != nil {
		t.Fatalf("RepairQueue = %#v, want nil interface when GraphProjectionRepairQueue was not wired", handler.RepairQueue)
	}
}

// TestImplementedDefaultDomainDefinitionsWiresSemanticEntityRepairQueueWhenRootQueueSet
// covers the complementary path: when GraphProjectionRepairQueue is set, the
// built handler's RepairQueue must be non-nil and wrap the provided queue via
// semanticEntityRepairQueueAdapter.
func TestImplementedDefaultDomainDefinitionsWiresSemanticEntityRepairQueueWhenRootQueueSet(t *testing.T) {
	t.Parallel()

	rootQueue := &recordingSemanticEntityRepairQueue{}
	definitions := implementedDefaultDomainDefinitions(DefaultHandlers{
		GraphProjectionRepairQueue: rootQueue,
	})

	handler := semanticEntityMaterializationHandler(t, definitions)
	if handler.RepairQueue == nil {
		t.Fatal("RepairQueue = nil, want a non-nil adapter wrapping the provided GraphProjectionRepairQueue")
	}
	adapter, ok := handler.RepairQueue.(semanticEntityRepairQueueAdapter)
	if !ok {
		t.Fatalf("RepairQueue type = %T, want semanticEntityRepairQueueAdapter", handler.RepairQueue)
	}
	if adapter.queue != rootQueue {
		t.Fatalf("adapter.queue = %#v, want the exact GraphProjectionRepairQueue passed in DefaultHandlers", adapter.queue)
	}
}
