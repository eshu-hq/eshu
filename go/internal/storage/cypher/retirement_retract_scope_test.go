// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"slices"
	"strings"
	"testing"

	docgraph "github.com/eshu-hq/eshu/go/internal/reducer/documentation/graphmodel"
	workitemgraph "github.com/eshu-hq/eshu/go/internal/reducer/workitem/graphmodel"
)

// TestBuildRetirementScopeNodeRetractStatements pins the G5s shape: one
// scope-keyed DETACH DELETE per tombstone scope for every #12263
// scope-owned label, filtered by the owning writer's evidence_source as a
// bound parameter so the statement stays replay-safe. Neither label carries a
// repository id, and repository retirement deletes the scope with no later
// generation, so the writers' own tombstone and complete-generation sweep can
// never run for these nodes again.
func TestBuildRetirementScopeNodeRetractStatements(t *testing.T) {
	t.Parallel()

	stmts, err := BuildRetirementScopeNodeRetractStatements([]string{"scope-b", " scope-a ", "scope-b"})
	if err != nil {
		t.Fatalf("BuildRetirementScopeNodeRetractStatements: %v", err)
	}
	type want struct{ pattern, variable, scopeID, evidenceSource string }
	wants := []want{
		{"(d:DocumentationDocument)", "d", "scope-a", docgraph.EvidenceSourceDocument},
		{"(w:WorkItem)", "w", "scope-a", workitemgraph.EvidenceSourceWorkItem},
		{"(d:DocumentationDocument)", "d", "scope-b", docgraph.EvidenceSourceDocument},
		{"(w:WorkItem)", "w", "scope-b", workitemgraph.EvidenceSourceWorkItem},
	}
	if len(stmts) != len(wants) {
		t.Fatalf("len(statements) = %d, want %d (2 deduplicated scopes x 2 labels)", len(stmts), len(wants))
	}
	for i, w := range wants {
		stmt := stmts[i]
		if !strings.HasPrefix(stmt.Cypher, "MATCH "+w.pattern) {
			t.Errorf("statement %d = %q, want it to match %s", i, stmt.Cypher, w.pattern)
		}
		anchor := w.variable + ".scope_id = $scope_id AND " + w.variable + ".evidence_source = $evidence_source"
		if !strings.Contains(stmt.Cypher, anchor) {
			t.Errorf("statement %d missing %q anchor:\n%s", i, anchor, stmt.Cypher)
		}
		if !strings.HasSuffix(stmt.Cypher, "DETACH DELETE "+w.variable) {
			t.Errorf("statement %d must DETACH DELETE its node:\n%s", i, stmt.Cypher)
		}
		if stmt.Operation != OperationCanonicalRetract {
			t.Errorf("statement %d Operation = %q, want %q", i, stmt.Operation, OperationCanonicalRetract)
		}
		if got := stmt.Parameters["scope_id"]; got != w.scopeID {
			t.Errorf("statement %d scope_id = %v, want %s", i, got, w.scopeID)
		}
		if got := stmt.Parameters["evidence_source"]; got != w.evidenceSource {
			t.Errorf("statement %d evidence_source = %v, want %s", i, got, w.evidenceSource)
		}
		if !isIdempotentRetractStatement(stmt) {
			t.Errorf("G5s statement %d must stay replay-safe:\n%s", i, stmt.Cypher)
		}
	}
}

// TestBuildRetirementScopeNodeRetractStatementsFailsClosed pins that a blank
// scope id never reaches the graph: an empty scope_id equality would match
// every node some writer stamped with an empty scope, which no tombstone owns.
func TestBuildRetirementScopeNodeRetractStatementsFailsClosed(t *testing.T) {
	t.Parallel()

	for _, scopeIDs := range [][]string{nil, {}, {"  "}, {"scope-a", ""}} {
		if _, err := BuildRetirementScopeNodeRetractStatements(scopeIDs); err == nil {
			t.Errorf("BuildRetirementScopeNodeRetractStatements(%q) must fail closed", scopeIDs)
		}
	}
}

// TestRetirementScopeOwnedNodesMatchWorkItemDocumentRetractLabels keeps the
// G5s table in lockstep with the replay-coverage label set: a #12263 label
// added to workItemDocumentRetractLabels without a retirement arm would
// orphan its nodes on every repository retirement.
func TestRetirementScopeOwnedNodesMatchWorkItemDocumentRetractLabels(t *testing.T) {
	t.Parallel()

	labels := make([]string, 0, len(retirementScopeOwnedNodes))
	for _, node := range retirementScopeOwnedNodes {
		labels = append(labels, node.label)
	}
	slices.Sort(labels)
	want := slices.Clone(workItemDocumentRetractLabels)
	slices.Sort(want)
	if !slices.Equal(labels, want) {
		t.Fatalf("retirementScopeOwnedNodes labels = %v, want workItemDocumentRetractLabels %v", labels, want)
	}
}

// TestRetirementResidueCensusCountsScopeOwnedNodes pins the 2z arms for the
// G5s cascade: one arm per scope-owned label, seeking its scope_id index with
// the same evidence_source predicate the retract uses, over every tombstone
// scope, so the census and the cascade cannot drift apart.
func TestRetirementResidueCensusCountsScopeOwnedNodes(t *testing.T) {
	t.Parallel()

	checks, err := BuildRetirementResidueCensus("repo-retired", "/r/retired", nil, []string{"scope-b", "scope-a", "scope-b"}, false)
	if err != nil {
		t.Fatalf("BuildRetirementResidueCensus: %v", err)
	}
	wants := map[string]struct{ pattern, predicate, evidenceSource string }{
		"documentation_document_residue": {
			"MATCH (d:DocumentationDocument)",
			"d.scope_id IN $scope_ids AND d.evidence_source = $evidence_source",
			docgraph.EvidenceSourceDocument,
		},
		"work_item_residue": {
			"MATCH (w:WorkItem)",
			"w.scope_id IN $scope_ids AND w.evidence_source = $evidence_source",
			workitemgraph.EvidenceSourceWorkItem,
		},
	}
	seen := map[string]bool{}
	for _, c := range checks {
		w, ok := wants[c.Name]
		if !ok {
			continue
		}
		seen[c.Name] = true
		if !strings.HasPrefix(c.Cypher, w.pattern) || !strings.Contains(c.Cypher, w.predicate) {
			t.Errorf("arm %s = %q, want %s WHERE %s", c.Name, c.Cypher, w.pattern, w.predicate)
		}
		if !strings.HasSuffix(c.Cypher, "AS count") {
			t.Errorf("arm %s must return one count row:\n%s", c.Name, c.Cypher)
		}
		scopes, ok := c.Parameters["scope_ids"].([]string)
		if !ok || !slices.Equal(scopes, []string{"scope-a", "scope-b"}) {
			t.Errorf("arm %s scope_ids = %v, want the sorted deduplicated [scope-a scope-b]", c.Name, c.Parameters["scope_ids"])
		}
		if c.Parameters["evidence_source"] != w.evidenceSource {
			t.Errorf("arm %s evidence_source = %v, want %s", c.Name, c.Parameters["evidence_source"], w.evidenceSource)
		}
	}
	for name := range wants {
		if !seen[name] {
			t.Errorf("census arm %s missing", name)
		}
	}

	for _, scopeIDs := range [][]string{nil, {" "}, {"scope-a", ""}} {
		if _, err := BuildRetirementResidueCensus("repo-retired", "/r/retired", nil, scopeIDs, false); err == nil {
			t.Errorf("residue census with scope ids %q must fail closed", scopeIDs)
		}
	}
}
