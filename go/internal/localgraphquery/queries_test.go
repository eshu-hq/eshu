// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

func TestFindSymbolTruthLadder(t *testing.T) {
	goSym := localgraph.SymbolRecord{
		UID: "sym:a.go:Foo", Path: "a.go", Name: "Foo", Qualified: "pkg.Foo",
		Kind: "function", Language: "go", Extractor: localgraph.ExtractorGoAST,
		StartLine: 10, EndLine: 20,
	}
	tsSym := localgraph.SymbolRecord{
		UID: "sym:b.ts:Foo", Path: "b.ts", Name: "Foo", Qualified: "b.Foo",
		Kind: "function", Language: "typescript", Extractor: localgraph.ExtractorLexical,
		StartLine: 5, EndLine: 15,
	}

	cases := []struct {
		name        string
		exactProven bool
		freshState  string
		symbols     []localgraph.SymbolRecord
		wantLevel   apicontract.TruthLevel
		wantBasis   apicontract.TruthBasis
	}{
		{
			name:        "go_ast_proven_fresh_is_exact",
			exactProven: true,
			freshState:  "fresh",
			symbols:     []localgraph.SymbolRecord{goSym},
			wantLevel:   apicontract.TruthLevelExact,
			wantBasis:   apicontract.TruthBasisSemanticFacts,
		},
		{
			name:        "go_ast_unproven_fresh_is_derived",
			exactProven: false,
			freshState:  "fresh",
			symbols:     []localgraph.SymbolRecord{goSym},
			wantLevel:   apicontract.TruthLevelDerived,
			wantBasis:   apicontract.TruthBasisSemanticFacts,
		},
		{
			name:        "lexical_even_when_go_proven_is_derived",
			exactProven: true,
			freshState:  "fresh",
			symbols:     []localgraph.SymbolRecord{tsSym},
			wantLevel:   apicontract.TruthLevelDerived,
			wantBasis:   apicontract.TruthBasisContentIndex,
		},
		{
			name:        "mixed_extractors_is_hybrid_derived",
			exactProven: true,
			freshState:  "fresh",
			symbols:     []localgraph.SymbolRecord{goSym, tsSym},
			wantLevel:   apicontract.TruthLevelDerived,
			wantBasis:   apicontract.TruthBasisHybrid,
		},
		{
			name:        "stale_index_is_fallback",
			exactProven: true,
			freshState:  "stale",
			symbols:     []localgraph.SymbolRecord{goSym},
			wantLevel:   apicontract.TruthLevelFallback,
			wantBasis:   apicontract.TruthBasisSemanticFacts,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reader := newDefaultMockReader()
			reader.freshness.State = tc.freshState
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
		})
	}
}

func TestFindSymbolRepoIDAndFields(t *testing.T) {
	reader := newDefaultMockReader()
	reader.symbols = []localgraph.SymbolRecord{
		{UID: "sym:1", Path: "a.go", Name: "Bar", Qualified: "pkg.Bar", Kind: "function", Language: "go", Extractor: localgraph.ExtractorGoAST, StartLine: 1, EndLine: 5},
	}
	svc := NewService(reader, WithRepoID("eshu-hq/eshu"), WithClock(fixedClock()))

	// Mismatched repo_id must be rejected.
	env, err := svc.FindSymbol(context.Background(), FindSymbolRequest{Symbol: "Bar", RepoID: "other/repo"})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if env.Error == nil || env.Error.Code != apicontract.ErrorCodeInvalidArgument {
		t.Fatalf("expected invalid_argument for wrong repo_id, got %+v", env.Error)
	}

	// Matching repo_id + fields projection succeeds and preserves pagination.
	env, err = svc.FindSymbol(context.Background(), FindSymbolRequest{
		Symbol: "Bar",
		RepoID: "eshu-hq/eshu",
		Fields: []string{"name", "path"},
	})
	if err != nil {
		t.Fatalf("FindSymbol: %v", err)
	}
	assertTruthInvariants(t, env, ToolFindSymbol)
	m, ok := env.Data.(map[string]any)
	if !ok {
		t.Fatalf("data type = %T, want map[string]any", env.Data)
	}
	if m["total"] == nil || m["limit"] == nil || m["offset"] == nil {
		t.Errorf("pagination metadata missing after fields projection: %+v", m)
	}
	items, ok := m["items"].([]map[string]any)
	if !ok || len(items) != 1 || len(items[0]) != 2 || items[0]["name"] != "Bar" {
		t.Errorf("projected items = %#v", m["items"])
	}
}

func TestCallersCalleesAndAmbiguity(t *testing.T) {
	reader := newDefaultMockReader()
	reader.symbols = []localgraph.SymbolRecord{
		{UID: "sym:1", Path: "a.go", Name: "Run", Qualified: "a.Run", Kind: "function", Language: "go", Extractor: localgraph.ExtractorGoAST, StartLine: 1, EndLine: 5},
		{UID: "sym:2", Path: "b.go", Name: "Run", Qualified: "b.Run", Kind: "function", Language: "go", Extractor: localgraph.ExtractorGoAST, StartLine: 1, EndLine: 5},
		{UID: "sym:3", Path: "c.ts", Name: "Exec", Qualified: "c.Exec", Kind: "function", Language: "typescript", Extractor: localgraph.ExtractorLexical, StartLine: 1, EndLine: 5},
	}
	reader.callersByUID["sym:1"] = []localgraph.TraversalHit{
		{
			Symbol:           localgraph.SymbolRecord{UID: "sym:caller", Path: "main.go", Name: "main", Kind: "function", Language: "go", Extractor: localgraph.ExtractorGoAST, StartLine: 1, EndLine: 5},
			Depth:            1,
			ResolutionMethod: localgraph.ResolutionScopeUniqueName,
		},
	}
	reader.calleesByUID["sym:3"] = []localgraph.TraversalHit{
		{
			Symbol:           localgraph.SymbolRecord{UID: "sym:callee", Path: "d.ts", Name: "helper", Kind: "function", Language: "typescript", Extractor: localgraph.ExtractorLexical, StartLine: 1, EndLine: 5},
			Depth:            1,
			ResolutionMethod: localgraph.ResolutionSameFile,
		},
	}

	svc := NewService(reader, WithGoASTExactProven(true), WithClock(fixedClock()))

	// Ambiguous symbol name returns ambiguous envelope with candidates.
	env, err := svc.GetCallers(context.Background(), TraversalRequest{Symbol: "Run"})
	if err != nil {
		t.Fatalf("GetCallers: %v", err)
	}
	if env.Error == nil || env.Error.Code != apicontract.ErrorCodeAmbiguous {
		t.Fatalf("expected ambiguous error, got %+v", env.Error)
	}

	// Explicit entity_id succeeds and is always derived (never exact).
	env, err = svc.GetCallers(context.Background(), TraversalRequest{EntityID: "sym:1"})
	if err != nil {
		t.Fatalf("GetCallers by entity_id: %v", err)
	}
	assertTruthInvariants(t, env, ToolGetCallers)
	if env.Truth.Level != apicontract.TruthLevelDerived {
		t.Errorf("get_callers truth.level = %q, want derived", env.Truth.Level)
	}
	if !strings.Contains(env.Truth.Reason, "pure-Go go/ast, no type checking") {
		t.Errorf("unexpected get_callers reason: %q", env.Truth.Reason)
	}

	// Lexical get_callees names lexical extractor and content_index basis.
	env, err = svc.GetCallees(context.Background(), TraversalRequest{Symbol: "Exec"})
	if err != nil {
		t.Fatalf("GetCallees: %v", err)
	}
	assertTruthInvariants(t, env, ToolGetCallees)
	if env.Truth.Basis != apicontract.TruthBasisContentIndex {
		t.Errorf("get_callees basis = %q, want content_index", env.Truth.Basis)
	}
	if !strings.Contains(env.Truth.Reason, "lexical extractor") {
		t.Errorf("unexpected get_callees reason: %q", env.Truth.Reason)
	}
}

func TestFindFunctionCallChainRejectsUnsupportedHostedArgs(t *testing.T) {
	reader := newDefaultMockReader()
	reader.chains = []localgraph.CallChain{
		{
			Depth: 1,
			Nodes: []localgraph.SymbolRecord{
				{UID: "sym:a", Name: "A", Extractor: localgraph.ExtractorGoAST, Path: "a.go", StartLine: 1, EndLine: 5},
				{UID: "sym:b", Name: "B", Extractor: localgraph.ExtractorGoAST, Path: "b.go", StartLine: 1, EndLine: 5},
			},
			ResolutionMethods: []string{localgraph.ResolutionImportBinding},
		},
	}
	svc := NewService(reader, WithClock(fixedClock()))

	rejectedCases := []map[string]any{
		{"start_entity_id": "sym:a", "end_entity_id": "sym:b", "cross_repo": true},
		{"start_entity_id": "sym:a", "end_entity_id": "sym:b", "start_repo_id": "org/a"},
		{"start_entity_id": "sym:a", "end_entity_id": "sym:b", "end_repo_id": "org/b"},
		{"start_entity_id": "sym:a", "end_entity_id": "sym:b", "unknown_hosted_flag": true},
	}
	for i, args := range rejectedCases {
		env, err := svc.Execute(context.Background(), ToolFindFunctionCallChain, args)
		if err != nil {
			t.Fatalf("case %d unexpected Go err: %v", i, err)
		}
		if env.Error == nil || env.Error.Code != apicontract.ErrorCodeInvalidArgument {
			t.Errorf("case %d: want invalid_argument, got %+v", i, env.Error)
		}
	}

	// Passing cross_repo: false and empty repo IDs succeeds.
	env, err := svc.Execute(context.Background(), ToolFindFunctionCallChain, map[string]any{
		"start_entity_id": "sym:a",
		"end_entity_id":   "sym:b",
		"cross_repo":      false,
		"start_repo_id":   "",
		"end_repo_id":     "",
	})
	if err != nil {
		t.Fatalf("valid call chain err: %v", err)
	}
	assertTruthInvariants(t, env, ToolFindFunctionCallChain)
	if env.Truth.Level != apicontract.TruthLevelDerived {
		t.Errorf("truth.level = %q, want derived", env.Truth.Level)
	}
}

func TestFindDeadCodeBlindSpotsAndIndexStatus(t *testing.T) {
	reader := newDefaultMockReader()
	reader.deadCode = []localgraph.SymbolRecord{
		{UID: "sym:unused", Path: "u.go", Name: "unusedHelper", Kind: "function", Language: "go", Extractor: localgraph.ExtractorGoAST, StartLine: 1, EndLine: 5},
	}
	svc := NewService(reader, WithGoASTExactProven(true), WithClock(fixedClock()))

	env, err := svc.FindDeadCode(context.Background(), FindDeadCodeRequest{
		ExcludeDecoratedWith: []string{"route"},
	})
	if err != nil {
		t.Fatalf("FindDeadCode: %v", err)
	}
	assertTruthInvariants(t, env, ToolFindDeadCode)
	if env.Truth.Level != apicontract.TruthLevelDerived {
		t.Errorf("find_dead_code truth.level = %q, must never exceed derived", env.Truth.Level)
	}
	for _, blindSpot := range []string{
		"reflection",
		"interface satisfaction",
		"exported API",
		"build tags",
		"generated code",
	} {
		if !strings.Contains(env.Truth.Reason, blindSpot) {
			t.Errorf("find_dead_code truth.reason missing blind spot %q: %q", blindSpot, env.Truth.Reason)
		}
	}

	statusEnv, err := svc.GetIndexStatus(context.Background(), GetIndexStatusRequest{
		Fields: []string{"status.file_count", "freshness.state"},
	})
	if err != nil {
		t.Fatalf("GetIndexStatus: %v", err)
	}
	assertTruthInvariants(t, statusEnv, ToolGetIndexStatus)
	if statusEnv.Truth.Basis != apicontract.TruthBasisRuntimeState {
		t.Errorf("get_index_status basis = %q, want runtime_state", statusEnv.Truth.Basis)
	}
	if statusEnv.Truth.Level != apicontract.TruthLevelDerived {
		t.Errorf("get_index_status level = %q, want derived", statusEnv.Truth.Level)
	}
}

func TestServiceMetricsConcurrencyAndLogging(t *testing.T) {
	reader := newDefaultMockReader()
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	svc := NewService(reader, WithLogger(logger), WithClock(fixedClock()))

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%2 == 0 {
				_, _ = svc.Execute(context.Background(), ToolGetIndexStatus, nil)
			} else {
				_, _ = svc.Execute(context.Background(), "nonexistent_tool", nil)
			}
		}(i)
	}
	wg.Wait()

	snap := svc.MetricsSnapshot()
	if snap.TotalCalls != 8 {
		t.Errorf("TotalCalls = %d, want 8", snap.TotalCalls)
	}
	if snap.TotalErrors != 4 {
		t.Errorf("TotalErrors = %d, want 4", snap.TotalErrors)
	}
	if snap.ByTool[ToolGetIndexStatus].Calls != 4 {
		t.Errorf("get_index_status calls = %d, want 4", snap.ByTool[ToolGetIndexStatus].Calls)
	}
	if !strings.Contains(logBuf.String(), "localgraphquery.execute") {
		t.Errorf("expected structured slog output, got %q", logBuf.String())
	}
}
