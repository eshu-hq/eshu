// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"reflect"
	"testing"

	backendconformance "github.com/eshu-hq/eshu/go/internal/conformance/backend"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/semantic/entity"
)

// TestSemanticModuleConformanceCasesUseTheReducerWiring pins the writer
// construction backendconformance mirrors to the reducer's own
// semanticEntityWriterForGraphBackend. The live conformance cases for the
// semantic :Module write (#6965 Phase 4) are only meaningful if they run the
// statements the reducer really sends Neo4j; if the wiring changes this fails
// until the mirror follows.
func TestSemanticModuleConformanceCasesUseTheReducerWiring(t *testing.T) {
	t.Parallel()

	production := func(executor sourcecypher.Executor) *entity.SemanticEntityWriter {
		writer, err := semanticEntityWriterForGraphBackend(executor, 100, nil)
		if err != nil {
			t.Fatalf("semanticEntityWriterForGraphBackend() error = %v", err)
		}
		return writer
	}
	mirror, err := backendconformance.SemanticEntityWriterFor(backendconformance.BackendNeo4j)
	if err != nil {
		t.Fatalf("SemanticEntityWriterFor() error = %v", err)
	}

	want, err := backendconformance.SemanticModuleWriteCases(production)
	if err != nil {
		t.Fatalf("SemanticModuleWriteCases(production) error = %v", err)
	}
	got, err := backendconformance.SemanticModuleWriteCases(mirror)
	if err != nil {
		t.Fatalf("SemanticModuleWriteCases(mirror) error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("conformance semantic Module cases differ from the reducer wiring\n got: %#v\nwant: %#v", got, want)
	}
}
