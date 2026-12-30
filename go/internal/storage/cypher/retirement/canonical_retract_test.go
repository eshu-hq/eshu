// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"
)

// TestBuildRetirementCanonicalNodeRetractStatements pins the G5 shape: the
// unbounded full-refresh File and Directory retracts plus one statement
// per retractable entity label, all bound to the retirement sentinel
// generation so every live generation matches the `<>` predicate.
func TestBuildRetirementCanonicalNodeRetractStatements(t *testing.T) {
	t.Parallel()

	stmts, err := BuildRetirementCanonicalNodeRetractStatements("repo-retired", "rr-42")
	if err != nil {
		t.Fatalf("BuildRetirementCanonicalNodeRetractStatements: %v", err)
	}
	labels := node.RetractEntityLabels()
	// File retract + Directory retract + one per entity label. The
	// entity-containment and positive-list refresh statements must not
	// appear: the materialization carries no files or entities.
	if want := 2 + len(labels); len(stmts) != want {
		t.Fatalf("statements = %d, want %d (file + directory + %d labels)", len(stmts), want, len(labels))
	}
	sentinel := RetirementSentinelGenerationID("rr-42")
	for i, stmt := range stmts {
		if stmt.Operation != sourcecypher.OperationCanonicalRetract {
			t.Errorf("stmt %d Operation = %q, want %q", i, stmt.Operation, sourcecypher.OperationCanonicalRetract)
		}
		if stmt.Parameters["repo_id"] != "repo-retired" {
			t.Errorf("stmt %d repo_id = %v, want repo-retired", i, stmt.Parameters["repo_id"])
		}
		if stmt.Parameters["generation_id"] != sentinel {
			t.Errorf("stmt %d generation_id = %v, want %q", i, stmt.Parameters["generation_id"], sentinel)
		}
		if !strings.Contains(stmt.Cypher, "DETACH DELETE") {
			t.Errorf("stmt %d Cypher is not a DETACH DELETE:\n%s", i, stmt.Cypher)
		}
	}
	if stmts[0].Cypher != node.RetractFilesCypher {
		t.Errorf("first statement is not the unbounded File retract:\n%s", stmts[0].Cypher)
	}
	seen := map[string]bool{}
	for _, stmt := range stmts[2:] {
		for _, label := range labels {
			if strings.Contains(stmt.Cypher, "(n:"+label+")") {
				seen[label] = true
			}
		}
	}
	for _, label := range labels {
		if !seen[label] {
			t.Errorf("no G5 statement retracts label %q", label)
		}
	}
}

func TestBuildRetirementCanonicalNodeRetractStatementsFailsClosed(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ repoID, retirementID string }{
		{"", "rr-42"},
		{"  ", "rr-42"},
		{"repo-retired", ""},
		{"repo-retired", "  "},
	} {
		if _, err := BuildRetirementCanonicalNodeRetractStatements(tc.repoID, tc.retirementID); err == nil {
			t.Errorf("BuildRetirementCanonicalNodeRetractStatements(%q, %q) succeeded, want error", tc.repoID, tc.retirementID)
		}
	}
}
