// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
)

func TestGenericNodeWriterAdoptLegacyUnpackedOwnerUpgrade(t *testing.T) {
	t.Parallel()

	t.Run("same_source_only_excludes_bare_null_stubs", func(t *testing.T) {
		t.Parallel()
		exec := &countingGroupExecutor{counts: []int64{1}}
		writer := NewGenericNodeWriterWithDialect(exec, 500, search.Off)
		spec := NodeWriteSpec{
			Label:                    "RuntimeDeclaration",
			IdentityKeys:             []string{"repo_id", "relative_path", "line_number", "runtime", "order_index"},
			Properties:               []string{"raw_spec", "spec_kind"},
			PreserveForeignOwner:     true,
			AdoptLegacyUnpackedOwner: true,
		}
		prov := Provenance{
			ScopeID:         "scope-1",
			GenerationID:    "gen-2",
			EvidenceSource:  "reducer/runtime_declaration",
			TruthLevel:      TruthLevelDerived,
			RulePack:        "runtime_declaration_projection",
			RulePackVersion: "1.0.0",
		}
		rows := []map[string]any{{
			"repo_id": "repo-1", "relative_path": ".nvmrc", "line_number": int64(1),
			"runtime": "node", "order_index": int64(0),
			"raw_spec": "20", "spec_kind": "exact",
		}}
		written, err := writer.WriteNodesCounted(context.Background(), spec, rows, prov)
		if err != nil {
			t.Fatalf("WriteNodesCounted() error = %v", err)
		}
		if written != 1 {
			t.Fatalf("written = %d, want 1", written)
		}
		cypher := exec.groups[0][0].Cypher
		matchIdx := strings.Index(cypher, "ON MATCH SET")
		if matchIdx < 0 {
			t.Fatalf("missing ON MATCH SET:\n%s", cypher)
		}
		onMatch := cypher[matchIdx:]
		if !strings.Contains(onMatch, ownedNodeAdoptLegacyPredicate) {
			t.Fatalf("ON MATCH SET missing same-source legacy-adoption predicate:\n%s", onMatch)
		}
		if strings.Contains(onMatch, "n.evidence_source IS NULL") {
			t.Fatalf("AdoptLegacyUnpackedOwner without AdoptUnownedStubOwner must NOT adopt bare-NULL stubs:\n%s", onMatch)
		}
		if strings.Contains(onMatch, "n.evidence_source = CASE WHEN") {
			t.Fatalf("same-source legacy adoption must not rewrite n.evidence_source:\n%s", onMatch)
		}
		rawSpecIdx := strings.Index(onMatch, "n.raw_spec = CASE WHEN")
		rulePackIdx := strings.Index(onMatch, "n.rule_pack = CASE WHEN")
		if rawSpecIdx < 0 || rulePackIdx < rawSpecIdx {
			t.Fatalf("n.rule_pack upgrade must come last in ON MATCH SET:\n%s", onMatch)
		}
		if refs, _ := graph.UnanalyzedIndexWrites(cypher); len(refs) != 0 {
			t.Fatalf("UnanalyzedIndexWrites() = %+v, want empty", refs)
		}
	})

	t.Run("unowned_stub_opt_in_and_cache_isolation", func(t *testing.T) {
		t.Parallel()
		exec := &countingGroupExecutor{counts: []int64{1}}
		writer := NewGenericNodeWriterWithDialect(exec, 500, search.Off)
		baseSpec := NodeWriteSpec{
			Label:                    "CodeownerTeam",
			IdentityKeys:             []string{"ref"},
			PreserveForeignOwner:     true,
			AdoptLegacyUnpackedOwner: true,
		}
		stubSpec := baseSpec
		stubSpec.AdoptUnownedStubOwner = true
		prov := Provenance{
			ScopeID:         "scope-1",
			GenerationID:    "gen-2",
			EvidenceSource:  "reducer/codeowners",
			TruthLevel:      TruthLevelDerived,
			RulePack:        "codeowners_ownership",
			RulePackVersion: "1.0.0",
		}
		rows := []map[string]any{{"ref": "@org/platform"}}
		if _, err := writer.WriteNodesCounted(context.Background(), baseSpec, rows, prov); err != nil {
			t.Fatalf("baseSpec WriteNodesCounted() error = %v", err)
		}
		if _, err := writer.WriteNodesCounted(context.Background(), stubSpec, rows, prov); err != nil {
			t.Fatalf("stubSpec WriteNodesCounted() error = %v", err)
		}
		_, baseMatch, baseOK := strings.Cut(exec.groups[0][0].Cypher, "ON MATCH SET")
		if !baseOK {
			t.Fatalf("baseSpec missing ON MATCH SET:\n%s", exec.groups[0][0].Cypher)
		}
		_, stubMatch, stubOK := strings.Cut(exec.groups[1][0].Cypher, "ON MATCH SET")
		if !stubOK {
			t.Fatalf("stubSpec missing ON MATCH SET:\n%s", exec.groups[1][0].Cypher)
		}
		if strings.Contains(baseMatch, "n.evidence_source IS NULL") {
			t.Fatalf("baseSpec must not allow bare-NULL stub adoption:\n%s", baseMatch)
		}
		if !strings.Contains(stubMatch, ownedNodeAdoptUnownedStubPredicate) {
			t.Fatalf("stubSpec missing bare-NULL stub adoption predicate:\n%s", stubMatch)
		}
		evSrcIdx := strings.Index(stubMatch, "n.evidence_source = CASE WHEN")
		rulePackIdx := strings.Index(stubMatch, "n.rule_pack = CASE WHEN")
		if evSrcIdx < 0 || rulePackIdx < evSrcIdx {
			t.Fatalf("stubSpec must upgrade n.evidence_source before n.rule_pack at end of ON MATCH SET:\n%s", stubMatch)
		}
		if refs, _ := graph.UnanalyzedIndexWrites(exec.groups[1][0].Cypher); len(refs) != 0 {
			t.Fatalf("UnanalyzedIndexWrites() = %+v, want empty", refs)
		}
	})

	t.Run("invalid_adoption_combinations_fail_closed", func(t *testing.T) {
		t.Parallel()
		writer := NewGenericNodeWriterWithDialect(&countingGroupExecutor{counts: []int64{1}}, 500, search.Off)
		prov := Provenance{
			ScopeID: "scope-1", GenerationID: "gen-1", EvidenceSource: "reducer/codeowners",
			TruthLevel: TruthLevelDerived, RulePack: "codeowners_ownership", RulePackVersion: "1.0.0",
		}
		rows := []map[string]any{{"ref": "@org/platform"}}
		for name, spec := range map[string]NodeWriteSpec{
			"adopt_legacy_without_preserve_foreign": {
				Label: "CodeownerTeam", IdentityKeys: []string{"ref"},
				AdoptLegacyUnpackedOwner: true,
			},
			"adopt_stub_without_adopt_legacy": {
				Label: "CodeownerTeam", IdentityKeys: []string{"ref"},
				PreserveForeignOwner: true, AdoptUnownedStubOwner: true,
			},
		} {
			if _, err := writer.WriteNodesCounted(context.Background(), spec, rows, prov); err == nil {
				t.Errorf("%s: WriteNodesCounted() = nil, want fail-closed error", name)
			}
		}
	})
}

func TestGenericEdgeWriterParallelRelationshipIdentityKeys(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewGenericEdgeWriter(exec, 500)
	spec := EdgeWriteSpec{
		SourceLabel:              "Repository",
		TargetLabel:              "CodeownerTeam",
		SourceIdentityKeys:       []string{"id"},
		TargetIdentityKeys:       []string{"ref"},
		EdgeType:                 string(edgetype.DeclaresCodeowner),
		RelationshipIdentityKeys: []string{"pattern", "source_path"},
		Properties:               []string{"pattern", "source_path", "order_index"},
	}
	prov := Provenance{
		ScopeID: "scope-1", GenerationID: "gen-1", EvidenceSource: "reducer/codeowners",
		TruthLevel: TruthLevelDerived, RulePack: "codeowners_ownership", RulePackVersion: "1.0.0",
	}
	rows := []map[string]any{
		{"source_id": "repo-1", "target_ref": "@org/a", "pattern": "*.go", "source_path": "CODEOWNERS", "order_index": int64(0)},
		{"source_id": "repo-1", "target_ref": "@org/a", "pattern": "*.md", "source_path": "CODEOWNERS", "order_index": int64(1)},
	}
	if err := writer.WriteEdges(context.Background(), spec, rows, prov); err != nil {
		t.Fatalf("WriteEdges() error = %v", err)
	}
	cypher := exec.groupCalls[0][0].Cypher
	if !strings.Contains(cypher, "MERGE (source)-[rel:DECLARES_CODEOWNER {pattern: row.pattern, source_path: row.source_path}]->(target)") {
		t.Fatalf("missing relationship identity keys in MERGE:\n%s", cypher)
	}
	if strings.Contains(cypher, "rel.pattern =") || strings.Contains(cypher, "rel.source_path =") {
		t.Fatalf("relationship identity keys must not be redundantly SET:\n%s", cypher)
	}
	if !strings.Contains(cypher, "rel.order_index = row.order_index") {
		t.Fatalf("missing mutable property order_index:\n%s", cypher)
	}

	// Blank relationship identity key must fail closed.
	bad := []map[string]any{{"source_id": "repo-1", "target_ref": "@org/a", "pattern": "  ", "source_path": "CODEOWNERS", "order_index": int64(0)}}
	if err := writer.WriteEdges(context.Background(), spec, bad, prov); err == nil {
		t.Fatal("WriteEdges(blank relationship identity key) = nil, want error")
	}
}

func TestGenericEdgeWriterForeignOwnerAndTargetFences(t *testing.T) {
	t.Parallel()

	prov := Provenance{
		ScopeID:         "scope-1",
		GenerationID:    "gen-2",
		EvidenceSource:  "reducer/runtime_declaration",
		TruthLevel:      TruthLevelDerived,
		RulePack:        "runtime_declaration_projection",
		RulePackVersion: "1.0.0",
	}
	baseRow := []map[string]any{{
		"source_id":            "repo-1",
		"target_repo_id":       "repo-1",
		"target_relative_path": ".nvmrc",
		"target_line_number":   int64(1),
		"target_runtime":       "node",
		"target_order_index":   int64(0),
		"raw_spec":             "20",
		"spec_kind":            "exact",
	}}
	baseSpec := EdgeWriteSpec{
		SourceLabel:        "Repository",
		TargetLabel:        "RuntimeDeclaration",
		SourceIdentityKeys: []string{"id"},
		TargetIdentityKeys: []string{"repo_id", "relative_path", "line_number", "runtime", "order_index"},
		EdgeType:           string(edgetype.DeclaresRuntime),
		Properties:         []string{"raw_spec", "spec_kind"},
	}

	t.Run("preserve_foreign_edge_owner_strict", func(t *testing.T) {
		t.Parallel()
		exec := &countingGroupExecutor{counts: []int64{1}}
		writer := NewGenericEdgeWriter(exec, 500)
		spec := baseSpec
		spec.PreserveForeignOwner = true
		if _, err := writer.WriteEdgesCounted(context.Background(), spec, baseRow, prov); err != nil {
			t.Fatalf("WriteEdgesCounted() error = %v", err)
		}
		cypher := exec.groups[0][0].Cypher
		if !strings.Contains(cypher, "ON CREATE SET ") || !strings.Contains(cypher, "ON MATCH SET ") {
			t.Fatalf("missing ON CREATE/ON MATCH SET:\n%s", cypher)
		}
		_, onMatch, _ := strings.Cut(cypher, "ON MATCH SET")
		wantPred := ownedEdgePredicate("$rule_pack", false)
		if !strings.Contains(onMatch, wantPred) {
			t.Fatalf("ON MATCH SET missing strict edge owner predicate %q:\n%s", wantPred, onMatch)
		}
		if strings.Contains(onMatch, "rel.evidence_source = CASE WHEN") || strings.Contains(onMatch, "rel.rule_pack = CASE WHEN") {
			t.Fatalf("strict edge owner guard must not reassign evidence_source or rule_pack:\n%s", onMatch)
		}
		if !strings.HasSuffix(strings.TrimSpace(cypher), "RETURN count(rel) AS "+sourcecypher.MatchedCountColumn) {
			t.Fatalf("non-target-fenced counted write must return count(rel):\n%s", cypher)
		}
		if refs, _ := graph.UnanalyzedIndexWrites(cypher); len(refs) != 0 {
			t.Fatalf("UnanalyzedIndexWrites() = %+v, want empty", refs)
		}
	})

	t.Run("preserve_foreign_edge_and_target_owner_with_legacy_adoption", func(t *testing.T) {
		t.Parallel()
		exec := &countingGroupExecutor{counts: []int64{1}}
		writer := NewGenericEdgeWriter(exec, 500)
		spec := baseSpec
		spec.PreserveForeignOwner = true
		spec.AdoptLegacyUnpackedOwner = true
		spec.PreserveForeignTargetOwner = true
		written, err := writer.WriteEdgesCounted(context.Background(), spec, baseRow, prov)
		if err != nil {
			t.Fatalf("WriteEdgesCounted() error = %v", err)
		}
		if written != 1 {
			t.Fatalf("written = %d, want 1", written)
		}
		cypher := exec.groups[0][0].Cypher
		wantTargetFence := "FOREACH (_ IN CASE WHEN " + ownedTargetNodePredicate("$rule_pack") + " THEN [1] ELSE [] END |"
		if !strings.Contains(cypher, wantTargetFence) {
			t.Fatalf("missing target-owner FOREACH fence %q:\n%s", wantTargetFence, cypher)
		}
		_, onMatch, ok := strings.Cut(cypher, "ON MATCH SET")
		if !ok {
			t.Fatalf("missing ON MATCH SET:\n%s", cypher)
		}
		wantEdgePred := ownedEdgePredicate("$rule_pack", true)
		if !strings.Contains(onMatch, wantEdgePred) {
			t.Fatalf("ON MATCH SET missing legacy-adoption edge predicate %q:\n%s", wantEdgePred, onMatch)
		}
		if strings.Contains(onMatch, "rel.evidence_source = CASE WHEN") {
			t.Fatalf("legacy edge adoption must not reassign rel.evidence_source:\n%s", onMatch)
		}
		rawSpecIdx := strings.Index(onMatch, "rel.raw_spec = CASE WHEN")
		rulePackIdx := strings.Index(onMatch, "rel.rule_pack = CASE WHEN")
		if rawSpecIdx < 0 || rulePackIdx < rawSpecIdx {
			t.Fatalf("rel.rule_pack upgrade must come last in ON MATCH SET:\n%s", onMatch)
		}
		if !strings.HasSuffix(strings.TrimSpace(cypher), "RETURN count(target) AS "+sourcecypher.MatchedCountColumn) {
			t.Fatalf("target-fenced counted edge write must return count(target) AS matched_count:\n%s", cypher)
		}
		if refs, _ := graph.UnanalyzedIndexWrites(cypher); len(refs) != 0 {
			t.Fatalf("UnanalyzedIndexWrites() = %+v, want empty", refs)
		}
	})

	t.Run("per_row_provenance_and_cache_isolation", func(t *testing.T) {
		t.Parallel()
		exec := &recordingGroupExecutor{}
		writer := NewGenericEdgeWriter(exec, 500)
		plainSpec := baseSpec
		fencedSpec := baseSpec
		fencedSpec.PreserveForeignOwner = true
		fencedSpec.PreserveForeignTargetOwner = true

		rowOverride := []map[string]any{{
			"source_id":            "repo-1",
			"target_repo_id":       "repo-1",
			"target_relative_path": ".nvmrc",
			"target_line_number":   int64(1),
			"target_runtime":       "node",
			"target_order_index":   int64(0),
			"raw_spec":             "20",
			"spec_kind":            "exact",
			"rule_pack":            "override_pack",
		}}
		if err := writer.WriteEdges(context.Background(), plainSpec, baseRow, prov); err != nil {
			t.Fatalf("plainSpec WriteEdges: %v", err)
		}
		if err := writer.WriteEdges(context.Background(), fencedSpec, rowOverride, prov); err != nil {
			t.Fatalf("fencedSpec WriteEdges: %v", err)
		}
		plainCypher := exec.groupCalls[0][0].Cypher
		fencedCypher := exec.groupCalls[1][0].Cypher
		if strings.Contains(plainCypher, "FOREACH") || strings.Contains(plainCypher, "ON MATCH SET") {
			t.Fatalf("plainSpec unexpectedly received fenced cypher:\n%s", plainCypher)
		}
		if !strings.Contains(fencedCypher, ownedTargetNodePredicate("row.rule_pack")) {
			t.Fatalf("per-row provenance target fence must use row.rule_pack:\n%s", fencedCypher)
		}
		if !strings.Contains(fencedCypher, ownedEdgePredicate("row.rule_pack", false)) {
			t.Fatalf("per-row provenance edge fence must use row.rule_pack:\n%s", fencedCypher)
		}
	})

	t.Run("adopt_legacy_without_preserve_foreign_fails_closed", func(t *testing.T) {
		t.Parallel()
		writer := NewGenericEdgeWriter(&recordingGroupExecutor{}, 500)
		badSpec := baseSpec
		badSpec.AdoptLegacyUnpackedOwner = true
		if err := writer.WriteEdges(context.Background(), badSpec, baseRow, prov); err == nil {
			t.Fatal("AdoptLegacyUnpackedOwner without PreserveForeignOwner must fail closed")
		}
	})
}

func TestGenericRepoAndRepoPathRetractStatements(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	nw := NewGenericNodeWriter(exec, 500)
	ew := NewGenericEdgeWriter(exec, 500)

	if err := ew.RetractEdgesByRepoIDs(context.Background(), EdgeRepoRetractSpec{
		SourceLabel: "Repository", SourceIdentityKey: "id", TargetLabel: "RuntimeDeclaration",
		EdgeTypes: []string{string(edgetype.DeclaresRuntime)}, EvidenceSource: "reducer/runtime_declaration",
		RulePack: "runtime_declaration_projection", AdoptLegacyUnpackedOwner: true,
	}, []string{"repo-b", "repo-a", "repo-a"}); err != nil {
		t.Fatalf("RetractEdgesByRepoIDs: %v", err)
	}
	if err := ew.RetractEdgesByTargetRepoPaths(context.Background(), EdgeRepoRetractSpec{
		SourceLabel: "Repository", SourceIdentityKey: "id", TargetLabel: "RuntimeDeclaration",
		TargetPathProperty: "relative_path", EdgeTypes: []string{string(edgetype.DeclaresRuntime)},
		EvidenceSource: "reducer/runtime_declaration", RulePack: "runtime_declaration_projection",
		AdoptLegacyUnpackedOwner: true,
	}, map[string][]string{"repo-a": {".nvmrc", ".tool-versions"}}); err != nil {
		t.Fatalf("RetractEdgesByTargetRepoPaths: %v", err)
	}
	if err := nw.RetractNodesByRepoIDs(context.Background(), NodeRepoRetractSpec{
		Label: "RuntimeDeclaration", RepoProperty: "repo_id", EvidenceSource: "reducer/runtime_declaration",
		RulePack: "runtime_declaration_projection", AdoptLegacyUnpackedOwner: true, OrphanOnly: true,
	}, []string{"repo-a"}); err != nil {
		t.Fatalf("RetractNodesByRepoIDs: %v", err)
	}
	if err := nw.RetractNodesByRepoPaths(context.Background(), NodeRepoRetractSpec{
		Label: "RuntimeDeclaration", RepoProperty: "repo_id", PathProperty: "relative_path",
		EvidenceSource: "reducer/runtime_declaration", RulePack: "runtime_declaration_projection",
		AdoptLegacyUnpackedOwner: true, OrphanOnly: true,
	}, map[string][]string{"repo-a": {".nvmrc"}}); err != nil {
		t.Fatalf("RetractNodesByRepoPaths: %v", err)
	}

	if len(exec.groupCalls) != 0 {
		t.Fatalf("retracts must never use ExecuteGroup, got %d group calls", len(exec.groupCalls))
	}
	if len(exec.executeCalls) != 4 {
		t.Fatalf("executeCalls = %d, want 4", len(exec.executeCalls))
	}
	for i, stmt := range exec.executeCalls {
		if stmt.Operation != sourcecypher.OperationCanonicalRetract {
			t.Errorf("stmt[%d] Operation = %q, want retract", i, stmt.Operation)
		}
		if !strings.Contains(stmt.Cypher, ".rule_pack, $rule_pack) = $rule_pack") {
			t.Errorf("stmt[%d] missing AdoptLegacyUnpackedOwner coalesce fence:\n%s", i, stmt.Cypher)
		}
		// Retract WHERE blocks stay conjunctive (conformance retract-fence rule).
		if strings.Contains(stmt.Cypher, " OR ") || strings.Contains(stmt.Cypher, "IS NULL") {
			t.Errorf("stmt[%d] retract fence must not use OR / IS NULL:\n%s", i, stmt.Cypher)
		}
	}
	if !strings.Contains(exec.executeCalls[1].Cypher, "UNWIND $scopes AS row") || !strings.Contains(exec.executeCalls[1].Cypher, "target.relative_path IN row.paths") {
		t.Fatalf("unexpected edge repo-path retract:\n%s", exec.executeCalls[1].Cypher)
	}
	if !strings.Contains(exec.executeCalls[3].Cypher, "UNWIND $scopes AS row") || !strings.Contains(exec.executeCalls[3].Cypher, "NOT EXISTS { (n)--() }") {
		t.Fatalf("unexpected node repo-path retract:\n%s", exec.executeCalls[3].Cypher)
	}
}
