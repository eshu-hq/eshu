// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

func TestDetectChangesBlastRadiusAndRisk(t *testing.T) {
	reader := newDefaultMockReader()
	changedSym := localgraph.SymbolRecord{
		UID:        "sym:pkg/auth/Verify",
		Path:       "pkg/auth/verify.go",
		Name:       "Verify",
		Qualified:  "pkg/auth.Verify",
		Kind:       "function",
		Language:   "go",
		Extractor:  localgraph.ExtractorGoAST,
		Exported:   true,
		StartLine:  10,
		EndLine:    35,
		ModulePath: "pkg/auth",
	}
	reader.byFileRanges["pkg/auth/verify.go"] = []localgraph.SymbolRecord{changedSym}
	reader.callersByUID[changedSym.UID] = []localgraph.TraversalHit{
		{
			Symbol: localgraph.SymbolRecord{
				UID:        "sym:pkg/api/HandleLogin",
				Path:       "pkg/api/login.go",
				Name:       "HandleLogin",
				Qualified:  "pkg/api.HandleLogin",
				Kind:       "function",
				Language:   "go",
				Extractor:  localgraph.ExtractorGoAST,
				StartLine:  42,
				EndLine:    80,
				ModulePath: "pkg/api",
			},
			Depth:            1,
			ResolutionMethod: localgraph.ResolutionImportBinding,
			CallLine:         55,
		},
		{
			Symbol: localgraph.SymbolRecord{
				UID:        "sym:pkg/auth/TestVerify",
				Path:       "pkg/auth/verify_test.go",
				Name:       "TestVerify",
				Qualified:  "pkg/auth.TestVerify",
				Kind:       "function",
				Language:   "go",
				Extractor:  localgraph.ExtractorGoAST,
				IsTest:     true,
				StartLine:  12,
				EndLine:    28,
				ModulePath: "pkg/auth",
			},
			Depth:            1,
			ResolutionMethod: localgraph.ResolutionSameFile,
			CallLine:         18,
		},
	}

	diffText := strings.Join([]string{
		"diff --git a/pkg/auth/verify.go b/pkg/auth/verify.go",
		"--- a/pkg/auth/verify.go",
		"+++ b/pkg/auth/verify.go",
		"@@ -15,1 +15,2 @@ func Verify() {",
		"+\tcheck()",
	}, "\n") + "\n"
	var seenArgs [][]string
	runner := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		seenArgs = append(seenArgs, append([]string(nil), args...))
		if len(args) > 0 && args[0] == "diff" {
			return []byte(diffText), nil
		}
		if len(args) > 0 && args[0] == "status" {
			return []byte("?? pkg/auth/new_helper.go\n"), nil
		}
		return nil, nil
	}

	svc := NewService(reader, WithGitRunner(runner), WithClock(fixedClock()))
	env, err := svc.Execute(context.Background(), ToolDetectChanges, map[string]any{
		"base_ref":          "HEAD~1",
		"staged":            true,
		"include_untracked": true,
		"max_depth":         4,
	})
	if err != nil {
		t.Fatalf("Execute detect_changes: %v", err)
	}
	assertTruthInvariants(t, env, ToolDetectChanges)
	if env.Truth.Level != apicontract.TruthLevelDerived {
		t.Errorf("truth.level = %q, want derived", env.Truth.Level)
	}
	if env.Truth.Basis != apicontract.TruthBasisSemanticFacts {
		t.Errorf("truth.basis = %q, want semantic_facts", env.Truth.Basis)
	}
	if !strings.Contains(env.Truth.Reason, "pure-Go go/ast, no type checking") {
		t.Errorf("truth.reason missing go/ast limitation: %q", env.Truth.Reason)
	}

	data, ok := env.Data.(DetectChangesData)
	if !ok {
		t.Fatalf("data type = %T, want DetectChangesData", env.Data)
	}
	if data.FileListTruth != FileListTruthExact {
		t.Errorf("file_list_truth = %q, want exact", data.FileListTruth)
	}
	if data.Risk != RiskMedium {
		t.Errorf("risk = %q, want medium (exported + cross-module)", data.Risk)
	}
	if len(data.RiskReasons) == 0 {
		t.Errorf("expected non-empty risk_reasons")
	}
	if len(data.ChangedFiles) != 2 {
		t.Fatalf("changed_files len = %d, want 2", len(data.ChangedFiles))
	}
	if len(data.ChangedSymbols) != 1 {
		t.Fatalf("changed_symbols len = %d, want 1", len(data.ChangedSymbols))
	}
	if len(data.ChangedSymbols[0].Callers) != 1 {
		t.Errorf("non-test callers len = %d, want 1", len(data.ChangedSymbols[0].Callers))
	}
	if len(data.ChangedSymbols[0].AffectedTests) != 1 {
		t.Errorf("affected_tests len = %d, want 1", len(data.ChangedSymbols[0].AffectedTests))
	}
	if len(data.AffectedTests) != 1 || data.AffectedTests[0].Name != "TestVerify" {
		t.Errorf("top-level affected_tests = %+v", data.AffectedTests)
	}
	if data.Summary.ExportedTouched != 1 || data.Summary.CrossModuleCallers != 1 || data.Summary.DirectCallersCount != 1 {
		t.Errorf("unexpected summary: %+v", data.Summary)
	}
	if len(seenArgs) != 2 {
		t.Fatalf("expected 2 git invocations (diff + status), got %d", len(seenArgs))
	}
}

func TestDetectChangesHighRiskAndFieldsProjection(t *testing.T) {
	reader := newDefaultMockReader()
	sym := localgraph.SymbolRecord{
		UID: "sym:core/Run", Path: "core/run.go", Name: "Run",
		Kind: "function", Language: "go", Extractor: localgraph.ExtractorGoAST,
		Exported: true, StartLine: 1, EndLine: 20, ModulePath: "core",
	}
	reader.byFileRanges["core/run.go"] = []localgraph.SymbolRecord{sym}
	hits := make([]localgraph.TraversalHit, 0, 6)
	for i := 0; i < 6; i++ {
		hits = append(hits, localgraph.TraversalHit{
			Symbol: localgraph.SymbolRecord{
				UID:        "sym:mod/Caller" + string(rune('A'+i)),
				Path:       "mod/c.go",
				Name:       "Caller" + string(rune('A'+i)),
				Kind:       "function",
				Language:   "go",
				Extractor:  localgraph.ExtractorGoAST,
				StartLine:  i + 1,
				EndLine:    i + 5,
				ModulePath: "mod",
			},
			Depth:            1,
			ResolutionMethod: localgraph.ResolutionImportBinding,
		})
	}
	reader.callersByUID[sym.UID] = hits

	runner := func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte("diff --git a/core/run.go b/core/run.go\n--- a/core/run.go\n+++ b/core/run.go\n@@ -2,1 +2,2 @@\n+x\n"), nil
	}
	svc := NewService(reader, WithGitRunner(runner), WithClock(fixedClock()))
	env, err := svc.DetectChanges(context.Background(), DetectChangesRequest{
		Fields: []string{"symbol.name", "total_callers"},
	})
	if err != nil {
		t.Fatalf("DetectChanges: %v", err)
	}
	assertTruthInvariants(t, env, ToolDetectChanges)
	m, ok := env.Data.(map[string]any)
	if !ok {
		t.Fatalf("projected data type = %T, want map[string]any", env.Data)
	}
	if m["risk"] != RiskHigh {
		t.Errorf("risk = %v, want high", m["risk"])
	}
	if m["file_list_truth"] != FileListTruthExact {
		t.Errorf("file_list_truth = %v, want exact", m["file_list_truth"])
	}
	items, ok := m["changed_symbols"].([]map[string]any)
	if !ok || len(items) != 1 {
		t.Fatalf("projected changed_symbols = %#v", m["changed_symbols"])
	}
	if _, hasCallers := items[0]["callers"]; hasCallers {
		t.Errorf("unexpected unrequested field 'callers' in projected row: %+v", items[0])
	}
	symObj, _ := items[0]["symbol"].(map[string]any)
	if symObj["name"] != "Run" {
		t.Errorf("projected symbol.name = %v, want Run", symObj["name"])
	}
}

func TestDetectChangesValidationAndStoreErrorWrapping(t *testing.T) {
	reader := newDefaultMockReader()
	svc := NewService(reader, WithGitRunner(func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return nil, nil
	}))

	env, err := svc.DetectChanges(context.Background(), DetectChangesRequest{BaseRef: "--evil"})
	if err != nil {
		t.Fatalf("validation should return envelope error with nil Go err, got %v", err)
	}
	if env.Error == nil || env.Error.Code != apicontract.ErrorCodeInvalidArgument {
		t.Fatalf("expected invalid_argument envelope, got %+v", env.Error)
	}

	reader.statusErr = localgraph.ErrStoreBusy
	env, err = svc.DetectChanges(context.Background(), DetectChangesRequest{})
	if !errors.Is(err, localgraph.ErrStoreBusy) {
		t.Fatalf("expected wrapped ErrStoreBusy, got %v", err)
	}
	if env.Error == nil || env.Error.Code != apicontract.ErrorCodeOverloaded {
		t.Fatalf("expected overloaded error envelope, got %+v", env.Error)
	}
}
