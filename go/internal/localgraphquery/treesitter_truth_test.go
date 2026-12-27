// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

func TestTreeSitterTruthLadderAndReasons(t *testing.T) {
	goSym := localgraph.SymbolRecord{
		UID: "sym:a.go:Foo", Path: "a.go", Name: "Foo", Qualified: "pkg.Foo",
		Kind: "function", Language: "go", Extractor: localgraph.ExtractorGoAST,
		StartLine: 10, EndLine: 20,
	}
	tsSym := localgraph.SymbolRecord{
		UID: "sym:b.ts:Foo", Path: "b.ts", Name: "Foo", Qualified: "web.Foo",
		Kind: "function", Language: "typescript", Extractor: localgraph.ExtractorTreeSitter,
		StartLine: 5, EndLine: 15,
	}
	lexSym := localgraph.SymbolRecord{
		UID: "sym:c.rb:Foo", Path: "c.rb", Name: "Foo", Qualified: "rb.Foo",
		Kind: "function", Language: "ruby", Extractor: localgraph.ExtractorLexical,
		StartLine: 2, EndLine: 8,
	}

	cases := []struct {
		name             string
		exactProven      bool
		freshState       string
		statusExtractors []string
		symbols          []localgraph.SymbolRecord
		wantLevel        apicontract.TruthLevel
		wantBasis        apicontract.TruthBasis
		wantContains     []string
		wantNotContains  []string
	}{
		{
			name:             "tree_sitter_only_never_exact_and_no_go_ast_claim",
			exactProven:      true,
			freshState:       "fresh",
			statusExtractors: []string{localgraph.ExtractorTreeSitter},
			symbols:          []localgraph.SymbolRecord{tsSym},
			wantLevel:        apicontract.TruthLevelDerived,
			wantBasis:        apicontract.TruthBasisSemanticFacts,
			wantContains:     []string{"tree-sitter"},
			wantNotContains:  []string{"pure-Go go/ast"},
		},
		{
			name:             "tree_sitter_only_empty_result_never_exact",
			exactProven:      true,
			freshState:       "fresh",
			statusExtractors: []string{localgraph.ExtractorTreeSitter},
			symbols:          nil,
			wantLevel:        apicontract.TruthLevelDerived,
			wantBasis:        apicontract.TruthBasisSemanticFacts,
			wantContains:     []string{"tree-sitter"},
			wantNotContains:  []string{"pure-Go go/ast"},
		},
		{
			name:             "mixed_tree_sitter_and_lexical_is_hybrid",
			exactProven:      true,
			freshState:       "fresh",
			statusExtractors: []string{localgraph.ExtractorTreeSitter, localgraph.ExtractorLexical},
			symbols:          []localgraph.SymbolRecord{tsSym, lexSym},
			wantLevel:        apicontract.TruthLevelDerived,
			wantBasis:        apicontract.TruthBasisHybrid,
			wantContains:     []string{"tree-sitter", "lexical"},
			wantNotContains:  []string{"pure-Go go/ast"},
		},
		{
			name:             "mixed_go_ast_and_tree_sitter_is_semantic_facts_derived",
			exactProven:      true,
			freshState:       "fresh",
			statusExtractors: []string{localgraph.ExtractorGoAST, localgraph.ExtractorTreeSitter},
			symbols:          []localgraph.SymbolRecord{goSym, tsSym},
			wantLevel:        apicontract.TruthLevelDerived,
			wantBasis:        apicontract.TruthBasisSemanticFacts,
			wantContains:     []string{"go/ast", "tree-sitter"},
		},
		{
			name:             "stale_tree_sitter_is_fallback",
			exactProven:      true,
			freshState:       "stale",
			statusExtractors: []string{localgraph.ExtractorTreeSitter},
			symbols:          []localgraph.SymbolRecord{tsSym},
			wantLevel:        apicontract.TruthLevelFallback,
			wantBasis:        apicontract.TruthBasisSemanticFacts,
			wantContains:     []string{"tree-sitter"},
			wantNotContains:  []string{"pure-Go go/ast"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reader := newDefaultMockReader()
			reader.freshness.State = tc.freshState
			reader.status.Extractors = tc.statusExtractors
			reader.symbols = tc.symbols

			svc := NewService(reader, WithGoASTExactProven(tc.exactProven), WithClock(fixedClock()))
			env, err := svc.FindSymbol(context.Background(), FindSymbolRequest{Symbol: "Foo"})
			if err != nil {
				t.Fatalf("FindSymbol: %v", err)
			}
			assertTruthInvariants(t, env, ToolFindSymbol)
			if env.Truth.Level != tc.wantLevel {
				t.Errorf("truth.level = %q, want %q", env.Truth.Level, tc.wantLevel)
			}
			if env.Truth.Basis != tc.wantBasis {
				t.Errorf("truth.basis = %q, want %q", env.Truth.Basis, tc.wantBasis)
			}
			for _, substr := range tc.wantContains {
				if !strings.Contains(env.Truth.Reason, substr) {
					t.Errorf("truth.reason %q missing %q", env.Truth.Reason, substr)
				}
			}
			for _, forbidden := range tc.wantNotContains {
				if strings.Contains(env.Truth.Reason, forbidden) {
					t.Errorf("truth.reason %q must not contain %q", env.Truth.Reason, forbidden)
				}
			}
		})
	}
}

func TestTreeSitterCallGraphAndAnalysisTruthReasons(t *testing.T) {
	tsTarget := localgraph.SymbolRecord{
		UID: "sym:web/app.ts:render", Path: "web/app.ts", Name: "render", Qualified: "web.render",
		Kind: "function", Language: "typescript", Extractor: localgraph.ExtractorTreeSitter,
		Exported: true, StartLine: 1, EndLine: 10, ModulePath: "web",
	}
	tsCaller := localgraph.SymbolRecord{
		UID: "sym:web/main.ts:boot", Path: "web/main.ts", Name: "boot", Qualified: "web.boot",
		Kind: "function", Language: "typescript", Extractor: localgraph.ExtractorTreeSitter,
		StartLine: 1, EndLine: 10, ModulePath: "web",
	}

	reader := newDefaultMockReader()
	reader.status.Extractors = []string{localgraph.ExtractorTreeSitter}
	reader.symbols = []localgraph.SymbolRecord{tsTarget, tsCaller}
	reader.byFileRanges["web/app.ts"] = []localgraph.SymbolRecord{tsTarget}
	reader.callersByUID[tsTarget.UID] = []localgraph.TraversalHit{
		{Symbol: tsCaller, Depth: 1, ResolutionMethod: localgraph.ResolutionImportBinding},
	}
	reader.calleesByUID[tsCaller.UID] = []localgraph.TraversalHit{
		{Symbol: tsTarget, Depth: 1, ResolutionMethod: localgraph.ResolutionImportBinding},
	}
	reader.chains = []localgraph.CallChain{
		{Depth: 1, Nodes: []localgraph.SymbolRecord{tsCaller, tsTarget}, ResolutionMethods: []string{localgraph.ResolutionImportBinding}},
	}
	reader.deadCode = []localgraph.SymbolRecord{tsCaller}
	reader.hubs = []localgraph.HubRecord{{Symbol: tsTarget, InDegree: 5, OutCount: 1}}

	svc := NewService(
		reader,
		WithGoASTExactProven(true),
		WithClock(fixedClock()),
		WithGitRunner(func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			return []byte("diff --git a/web/app.ts b/web/app.ts\n--- a/web/app.ts\n+++ b/web/app.ts\n@@ -2,1 +2,2 @@\n+x\n"), nil
		}),
	)

	check := func(tool string, env apicontract.ResponseEnvelope, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		assertTruthInvariants(t, env, tool)
		if env.Truth.Level != apicontract.TruthLevelDerived {
			t.Errorf("%s truth.level = %q, want derived", tool, env.Truth.Level)
		}
		if env.Truth.Basis != apicontract.TruthBasisSemanticFacts {
			t.Errorf("%s truth.basis = %q, want semantic_facts", tool, env.Truth.Basis)
		}
		if !strings.Contains(env.Truth.Reason, "tree-sitter") {
			t.Errorf("%s truth.reason %q missing tree-sitter", tool, env.Truth.Reason)
		}
		if strings.Contains(env.Truth.Reason, "pure-Go go/ast") {
			t.Errorf("%s truth.reason %q must not falsely claim pure-Go go/ast", tool, env.Truth.Reason)
		}
	}

	env, err := svc.GetCallers(context.Background(), TraversalRequest{Symbol: "render"})
	check(ToolGetCallers, env, err)

	env, err = svc.GetCallees(context.Background(), TraversalRequest{Symbol: "boot"})
	check(ToolGetCallees, env, err)

	env, err = svc.FindFunctionCallChain(context.Background(), FindFunctionCallChainRequest{
		StartEntityID: tsCaller.UID,
		EndEntityID:   tsTarget.UID,
	})
	check(ToolFindFunctionCallChain, env, err)

	env, err = svc.FindDeadCode(context.Background(), FindDeadCodeRequest{})
	check(ToolFindDeadCode, env, err)

	env, err = svc.DetectChanges(context.Background(), DetectChangesRequest{})
	check(ToolDetectChanges, env, err)

	env, err = svc.GetRepoMap(context.Background(), RepoMapRequest{})
	check(ToolGetRepoMap, env, err)
}

func TestGetRepoMapPolyglotTruthHonestyWithGoOnlyHubs(t *testing.T) {
	goHub := localgraph.SymbolRecord{
		UID: "sym:go/core.go:Serve", Path: "go/core.go", Name: "Serve", Qualified: "core.Serve",
		Kind: "function", Language: "go", Extractor: localgraph.ExtractorGoAST,
		Exported: true, StartLine: 10, EndLine: 30, ModulePath: "go",
	}

	t.Run("go_ast_hubs_with_go_ast_and_tree_sitter_worktree", func(t *testing.T) {
		reader := newDefaultMockReader()
		reader.status.Languages = []string{"go", "typescript"}
		reader.status.Extractors = []string{localgraph.ExtractorGoAST, localgraph.ExtractorTreeSitter}
		reader.hubs = []localgraph.HubRecord{{Symbol: goHub, InDegree: 12, OutCount: 2}}

		svc := NewService(reader, WithGoASTExactProven(true), WithClock(fixedClock()))
		env, err := svc.GetRepoMap(context.Background(), RepoMapRequest{})
		if err != nil {
			t.Fatalf("GetRepoMap: %v", err)
		}
		assertTruthInvariants(t, env, ToolGetRepoMap)
		if env.Truth.Level != apicontract.TruthLevelDerived {
			t.Errorf("truth.level = %q, want derived", env.Truth.Level)
		}
		if env.Truth.Basis != apicontract.TruthBasisSemanticFacts {
			t.Errorf("truth.basis = %q, want semantic_facts", env.Truth.Basis)
		}
		if !strings.Contains(env.Truth.Reason, "tree-sitter") {
			t.Errorf("truth.reason %q must mention tree-sitter when worktree includes tree_sitter extractors", env.Truth.Reason)
		}
		if strings.Contains(env.Truth.Reason, "from pure-Go go/ast,") {
			t.Errorf("truth.reason %q must not claim pure-Go go/ast alone", env.Truth.Reason)
		}
	})

	t.Run("go_ast_hubs_with_go_ast_and_lexical_worktree", func(t *testing.T) {
		reader := newDefaultMockReader()
		reader.status.Languages = []string{"go", "python"}
		reader.status.Extractors = []string{localgraph.ExtractorGoAST, localgraph.ExtractorLexical}
		reader.hubs = []localgraph.HubRecord{{Symbol: goHub, InDegree: 12, OutCount: 2}}

		svc := NewService(reader, WithGoASTExactProven(true), WithClock(fixedClock()))
		env, err := svc.GetRepoMap(context.Background(), RepoMapRequest{})
		if err != nil {
			t.Fatalf("GetRepoMap: %v", err)
		}
		assertTruthInvariants(t, env, ToolGetRepoMap)
		if env.Truth.Level != apicontract.TruthLevelDerived {
			t.Errorf("truth.level = %q, want derived", env.Truth.Level)
		}
		if env.Truth.Basis != apicontract.TruthBasisHybrid {
			t.Errorf("truth.basis = %q, want hybrid (not semantic_facts)", env.Truth.Basis)
		}
		if !strings.Contains(env.Truth.Reason, "lexical") {
			t.Errorf("truth.reason %q must mention lexical extractor", env.Truth.Reason)
		}
	})
}
