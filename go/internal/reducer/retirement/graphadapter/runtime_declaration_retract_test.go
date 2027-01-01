// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphadapter_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/retirement/graphadapter"
	retirementrunner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
)

// TestRuntimeDeclarationRetractAdoptsLegacyEdgesThenNodes pins the retirement
// step for the runtime_declaration_projection pack: it retracts the
// repository's DECLARES_RUNTIME edges and then its orphaned RuntimeDeclaration
// nodes, both with the legacy-adopting rule_pack fence the opted-in pack
// itself uses, so pre-migration rule_pack IS NULL rows are retired too.
func TestRuntimeDeclarationRetractAdoptsLegacyEdgesThenNodes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	exec := &captureExecutor{}
	if err := graphadapter.New(testDeps(exec)).RetractDedicated(ctx, retirementrunner.StepRuntimeDeclaration, "repo-1", []string{"scope-1"}); err != nil {
		t.Fatalf("RetractDedicated: %v", err)
	}
	if len(exec.stmts) != 2 {
		t.Fatalf("statements = %d, want edge retract then node retract", len(exec.stmts))
	}
	edge, node := exec.stmts[0].Cypher, exec.stmts[1].Cypher
	if !strings.Contains(edge, "[rel:DECLARES_RUNTIME]") || !strings.Contains(edge, "coalesce(rel.rule_pack, $rule_pack) = $rule_pack") {
		t.Errorf("edge retract must adopt legacy DECLARES_RUNTIME edges:\n%s", edge)
	}
	if !strings.Contains(node, "(n:RuntimeDeclaration)") || !strings.Contains(node, "coalesce(n.rule_pack, $rule_pack) = $rule_pack") {
		t.Errorf("node retract must adopt legacy RuntimeDeclaration nodes:\n%s", node)
	}
	for i, stmt := range exec.stmts {
		if got := stmt.Parameters["rule_pack"]; got != "runtime_declaration_projection" {
			t.Errorf("stmt[%d] rule_pack = %v, want runtime_declaration_projection", i, got)
		}
	}

	// An edge retract failure stops before the node retract and keeps the cause.
	boom := errors.New("neo4j down")
	failing := &captureExecutor{err: boom}
	err := graphadapter.New(testDeps(failing)).RetractDedicated(ctx, retirementrunner.StepRuntimeDeclaration, "repo-1", []string{"scope-1"})
	if !errors.Is(err, boom) {
		t.Fatalf("edge failure err = %v, want %v", err, boom)
	}
	if len(failing.stmts) != 1 {
		t.Fatalf("statements after edge failure = %d, want 1 (node retract must not run)", len(failing.stmts))
	}

	// Each generic writer is required on its own.
	onlyEdge := graphadapter.Deps{GenericEdge: generic.NewGenericEdgeWriter(exec, 0)}
	if err := graphadapter.New(onlyEdge).RetractDedicated(ctx, retirementrunner.StepRuntimeDeclaration, "repo-1", nil); err == nil {
		t.Fatal("runtime declaration retract accepted a missing node writer")
	}
	onlyNode := graphadapter.Deps{GenericNode: generic.NewGenericNodeWriterWithDialect(exec, 0, search.Off)}
	if err := graphadapter.New(onlyNode).RetractDedicated(ctx, retirementrunner.StepRuntimeDeclaration, "repo-1", nil); err == nil {
		t.Fatal("runtime declaration retract accepted a missing edge writer")
	}
}
