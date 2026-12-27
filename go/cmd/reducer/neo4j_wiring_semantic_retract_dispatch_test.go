// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/semantic"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// routeRecordingReducerExecutor is group-capable and records which dispatch
// route — autocommit Execute vs grouped ExecuteGroup — each statement took, so
// a factory-level test can assert the production wiring routes retract DELETEs
// correctly per backend.
type routeRecordingReducerExecutor struct {
	executeCyphers []string
	groupCyphers   []string
}

func (e *routeRecordingReducerExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	e.executeCyphers = append(e.executeCyphers, stmt.Cypher)
	return nil
}

func (e *routeRecordingReducerExecutor) ExecuteGroup(_ context.Context, stmts []sourcecypher.Statement) error {
	for _, s := range stmts {
		e.groupCyphers = append(e.groupCyphers, s.Cypher)
	}
	return nil
}

func anyReducerCypherContains(cyphers []string, sub string) bool {
	for _, c := range cyphers {
		if strings.Contains(c, sub) {
			return true
		}
	}
	return false
}

// TestSemanticEntityWriterForGraphBackendNeo4jRoutesRetractGrouped proves the
// factory does NOT enable sequential retract for Neo4j: retract and upsert both
// route through ExecuteGroup (one atomic transaction), with zero statements on
// autocommit Execute. This guards the #5320 regression — unconditionally
// splitting retracts onto Execute removed Neo4j's atomic retract+upsert
// rollback.
func TestSemanticEntityWriterForGraphBackendNeo4jRoutesRetractGrouped(t *testing.T) {
	t.Parallel()

	exec := &routeRecordingReducerExecutor{}
	writer, err := semanticEntityWriterForGraphBackend(exec, 100, nil)
	if err != nil {
		t.Fatalf("semanticEntityWriterForGraphBackend() error = %v", err)
	}
	if _, err := writer.WriteSemanticEntities(context.Background(), semantic.EntityWrite{
		RepoIDs: []string{"repo-1"},
		Rows:    []semantic.EntityRow{semanticModuleRow("module-ts-1")},
	}); err != nil {
		t.Fatalf("WriteSemanticEntities() error = %v", err)
	}
	if len(exec.executeCyphers) != 0 {
		t.Fatalf("Neo4j factory: %d statement(s) routed through autocommit Execute, want 0 — retract+upsert must commit in one atomic ExecuteGroup", len(exec.executeCyphers))
	}
	// The Neo4j broad pipe-label retract must be inside the grouped transaction.
	if !anyReducerCypherContains(exec.groupCyphers, ":Annotation|Typedef|TypeAlias") {
		t.Fatal("Neo4j factory: the broad retract must be inside the grouped (atomic) transaction with the upserts")
	}
}
