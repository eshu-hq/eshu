// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materializededges

import (
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	runtimedeclarationv1 "github.com/eshu-hq/eshu-sdk/factschema/runtimedeclaration/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestRuntimeDeclarationEntityIDNumericRenderingParity pins that the shared
// five-part derivation renders identically from bundled rule-pack edge intents
// (string-encoded numeric keys) and from live graph properties (int64).
func TestRuntimeDeclarationEntityIDNumericRenderingParity(t *testing.T) {
	t.Parallel()

	payload, err := factschema.EncodeRuntimeDeclarationVersion(runtimedeclarationv1.Version{
		RepoID:       "repository:eshu-fixture-runtime-pins",
		RelativePath: ".tool-versions",
		ScopeDir:     ".",
		LineNumber:   1,
		OrderIndex:   0,
		SourceKind:   "tool_versions",
		Runtime:      "node",
		RawSpec:      "20.11.1",
		SpecKind:     runtimedeclarationv1.SpecKindExact,
	})
	if err != nil {
		t.Fatalf("encode runtime_declaration.version payload: %v", err)
	}
	_, intents, err := evaluateBundledRulePackEdges(reducercontract.DomainRuntimeDeclarationProjection, []facts.Envelope{{
		FactID:           "rd-parity-1",
		ScopeID:          "scope-parity",
		FactKind:         facts.RuntimeDeclarationVersionFactKind,
		SchemaVersion:    facts.RuntimeDeclarationSchemaVersionV1,
		CollectorKind:    "git",
		SourceConfidence: facts.SourceConfidenceObserved,
		Payload:          payload,
	}})
	if err != nil {
		t.Fatalf("evaluateBundledRulePackEdges: %v", err)
	}
	if len(intents) != 1 {
		t.Fatalf("evaluateBundledRulePackEdges produced %d intents, want 1", len(intents))
	}
	in := intents[0]
	guardSide := RuntimeDeclarationEntityID(map[string]any{
		"repo_id":       in.ToKeys["repo_id"],
		"relative_path": in.ToKeys["relative_path"],
		"line_number":   in.ToKeys["line_number"],
		"runtime":       in.ToKeys["runtime"],
		"order_index":   in.ToKeys["order_index"],
	})
	graphSide := RuntimeDeclarationEntityID(map[string]any{
		"repo_id":       "repository:eshu-fixture-runtime-pins",
		"relative_path": ".tool-versions",
		"line_number":   int64(1),
		"runtime":       "node",
		"order_index":   int64(0),
	})

	const want = "repository:eshu-fixture-runtime-pins|.tool-versions|1|node|0"
	if guardSide != want {
		t.Errorf("RuntimeDeclarationEntityID(rule-pack intent) = %q, want %q", guardSide, want)
	}
	if graphSide != want {
		t.Errorf("RuntimeDeclarationEntityID(graph int64 props) = %q, want %q", graphSide, want)
	}
}
