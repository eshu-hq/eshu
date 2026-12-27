// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package exactdeadcode

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestEvaluateImplementsNeverSuppressesDeadCandidate(t *testing.T) {
	t.Parallel()

	snap := Snapshot{
		WorktreeID: "wt-impl",
		Files: []FileRecord{
			{Path: "cmd/app/main.go", Language: "go", ContentHash: "h1", Extractor: "go_ast"},
			{Path: "internal/svc/svc.go", Language: "go", ContentHash: "h2", Extractor: "go_ast"},
		},
		Coverage: []FileCoverage{
			{Path: "cmd/app/main.go", CoverageMethod: CoverageCompilerGo, ContentHash: "h1"},
			{Path: "internal/svc/svc.go", CoverageMethod: CoverageCompilerGo, ContentHash: "h2"},
		},
		Nodes: []NodeRecord{
			{UID: "cmd/app/main.go:function:main", Path: "cmd/app/main.go", Name: "main", Kind: "function", Language: "go", StartLine: 5},
			{UID: "internal/svc/svc.go:interface:Runner", Path: "internal/svc/svc.go", Name: "Runner", Kind: "interface", Language: "go", Exported: true, StartLine: 3},
			{UID: "internal/svc/svc.go:struct:DeadSvc", Path: "internal/svc/svc.go", Name: "DeadSvc", Kind: "struct", Language: "go", Exported: true, StartLine: 7},
			{UID: "internal/svc/svc.go:method:DeadSvc.Run", Path: "internal/svc/svc.go", Name: "Run", Receiver: "DeadSvc", Kind: "method", Language: "go", Exported: true, StartLine: 9},
			{UID: "internal/svc/svc.go:method:LiveSvc.Run", Path: "internal/svc/svc.go", Name: "Run", Receiver: "LiveSvc", Kind: "method", Language: "go", Exported: true, StartLine: 15},
		},
		Edges: []EdgeRecord{
			// Blank `var _ Runner = (*DeadSvc)(nil)` produces IMPLEMENTS only — must NOT keep DeadSvc.Run live!
			{SourceUID: "internal/svc/svc.go:struct:DeadSvc", TargetUID: "internal/svc/svc.go:interface:Runner", EdgeKind: EdgeKindImplements, SourcePath: "internal/svc/svc.go", ResolutionMethod: CoverageCompilerGo},
			{SourceUID: "internal/svc/svc.go:method:DeadSvc.Run", TargetUID: "internal/svc/svc.go:interface:Runner", EdgeKind: EdgeKindImplements, SourcePath: "internal/svc/svc.go", ResolutionMethod: CoverageCompilerGo},
			// LiveSvc.Run has a real CALLS edge from main.
			{SourceUID: "cmd/app/main.go:function:main", TargetUID: "internal/svc/svc.go:method:LiveSvc.Run", EdgeKind: EdgeKindCalls, SourcePath: "cmd/app/main.go", ResolutionMethod: CoverageCompilerGo},
		},
	}

	report := Evaluate(snap, Options{})
	if report.Truth.Level != TruthExact || !report.Analysis.ExactnessCertified {
		t.Fatalf("expected exact certification, got truth=%+v blockers=%+v", report.Truth, report.Analysis.ObservedBlockers)
	}
	if report.Store != StoreSQLite {
		t.Fatalf("Store = %q, want %q", report.Store, StoreSQLite)
	}
	if len(report.Dead) != 1 || report.Dead[0].UID != "internal/svc/svc.go:method:DeadSvc.Run" {
		t.Fatalf("expected Dead=[DeadSvc.Run], got %+v", report.Dead)
	}
	if report.Dead[0].Classification != ClassificationUnused {
		t.Fatalf("Dead classification = %q, want %q", report.Dead[0].Classification, ClassificationUnused)
	}
}

func TestEvaluateFileInitializerReferencesAreLiveRoots(t *testing.T) {
	t.Parallel()

	snap := Snapshot{
		Files: []FileRecord{
			{Path: "internal/reg/reg.go", Language: "go", ContentHash: "h1", Extractor: "go_ast"},
			{Path: "internal/reg/reg_test.go", Language: "go", ContentHash: "h2", Extractor: "go_ast", IsTest: true},
		},
		Coverage: []FileCoverage{
			{Path: "internal/reg/reg.go", CoverageMethod: CoverageCompilerGo, ContentHash: "h1"},
			{Path: "internal/reg/reg_test.go", CoverageMethod: CoverageCompilerGo, ContentHash: "h2"},
		},
		Nodes: []NodeRecord{
			{UID: "internal/reg/reg.go:function:varInitTarget", Path: "internal/reg/reg.go", Name: "varInitTarget", Kind: "function", Language: "go", StartLine: 5},
			{UID: "internal/reg/reg.go:function:testVarInitTarget", Path: "internal/reg/reg.go", Name: "testVarInitTarget", Kind: "function", Language: "go", StartLine: 10},
			{UID: "internal/reg/reg.go:function:trulyDead", Path: "internal/reg/reg.go", Name: "trulyDead", Kind: "function", Language: "go", StartLine: 15},
		},
		Edges: []EdgeRecord{
			{SourceUID: "file:internal/reg/reg.go", TargetUID: "internal/reg/reg.go:function:varInitTarget", EdgeKind: EdgeKindReferences, SourcePath: "internal/reg/reg.go", ResolutionMethod: CoverageCompilerGo},
			{SourceUID: "file:internal/reg/reg_test.go", TargetUID: "internal/reg/reg.go:function:testVarInitTarget", EdgeKind: EdgeKindReferences, SourcePath: "internal/reg/reg_test.go", ResolutionMethod: CoverageCompilerGo},
		},
	}

	report := Evaluate(snap, Options{})
	if report.Truth.Level != TruthExact {
		t.Fatalf("expected exact truth, got %+v", report.Truth)
	}
	if len(report.Dead) != 1 || report.Dead[0].UID != "internal/reg/reg.go:function:trulyDead" {
		t.Fatalf("expected Dead=[trulyDead], got %+v", report.Dead)
	}
	if len(report.TestOnlyConsumers) != 1 || report.TestOnlyConsumers[0].UID != "internal/reg/reg.go:function:testVarInitTarget" {
		t.Fatalf("expected TestOnlyConsumers=[testVarInitTarget], got %+v", report.TestOnlyConsumers)
	}
	if !report.TestOnlyConsumers[0].TestOnlyConsumers {
		t.Fatalf("expected TestOnlyConsumers=true on test-var-referenced symbol")
	}
	if !slices.Equal(report.TestOnlyConsumers[0].TestConsumerPaths, []string{"internal/reg/reg_test.go"}) {
		t.Fatalf("TestConsumerPaths = %v, want [internal/reg/reg_test.go]", report.TestOnlyConsumers[0].TestConsumerPaths)
	}
}

func TestEvaluateTestOnlyConsumersNeverReportedAsDead(t *testing.T) {
	t.Parallel()

	snap := Snapshot{
		Files: []FileRecord{
			{Path: "internal/math/math.go", Language: "go", ContentHash: "h1", Extractor: "go_ast"},
			{Path: "internal/math/math_test.go", Language: "go", ContentHash: "h2", Extractor: "go_ast", IsTest: true},
			{Path: "internal/math/extra_test.go", Language: "go", ContentHash: "h3", Extractor: "go_ast", IsTest: true},
		},
		Coverage: []FileCoverage{
			{Path: "internal/math/math.go", CoverageMethod: CoverageCompilerGo, ContentHash: "h1"},
			{Path: "internal/math/math_test.go", CoverageMethod: CoverageCompilerGo, ContentHash: "h2"},
			{Path: "internal/math/extra_test.go", CoverageMethod: CoverageCompilerGo, ContentHash: "h3"},
		},
		Nodes: []NodeRecord{
			{UID: "internal/math/math.go:function:prodHelper", Path: "internal/math/math.go", Name: "prodHelper", Kind: "function", Language: "go", StartLine: 5},
			{UID: "internal/math/math.go:function:leafHelper", Path: "internal/math/math.go", Name: "leafHelper", Kind: "function", Language: "go", StartLine: 10},
			{UID: "internal/math/math.go:function:deadHelper", Path: "internal/math/math.go", Name: "deadHelper", Kind: "function", Language: "go", StartLine: 15},
			{UID: "internal/math/math_test.go:function:TestMath", Path: "internal/math/math_test.go", Name: "TestMath", Kind: "function", Language: "go", IsTest: true, StartLine: 5},
			{UID: "internal/math/math_test.go:function:testUtil", Path: "internal/math/math_test.go", Name: "testUtil", Kind: "function", Language: "go", IsTest: true, StartLine: 12},
			{UID: "internal/math/extra_test.go:function:TestLeaf", Path: "internal/math/extra_test.go", Name: "TestLeaf", Kind: "function", Language: "go", IsTest: true, StartLine: 5},
		},
		Edges: []EdgeRecord{
			{SourceUID: "internal/math/math_test.go:function:TestMath", TargetUID: "internal/math/math_test.go:function:testUtil", EdgeKind: EdgeKindCalls, SourcePath: "internal/math/math_test.go"},
			{SourceUID: "internal/math/math_test.go:function:testUtil", TargetUID: "internal/math/math.go:function:prodHelper", EdgeKind: EdgeKindCalls, SourcePath: "internal/math/math_test.go"},
			{SourceUID: "internal/math/math.go:function:prodHelper", TargetUID: "internal/math/math.go:function:leafHelper", EdgeKind: EdgeKindCalls, SourcePath: "internal/math/math.go"},
			{SourceUID: "internal/math/extra_test.go:function:TestLeaf", TargetUID: "internal/math/math.go:function:leafHelper", EdgeKind: EdgeKindCalls, SourcePath: "internal/math/extra_test.go"},
		},
	}

	report := Evaluate(snap, Options{})
	if report.Truth.Level != TruthExact {
		t.Fatalf("expected exact truth, got %+v", report.Truth)
	}
	if len(report.Dead) != 1 || report.Dead[0].Name != "deadHelper" {
		t.Fatalf("expected Dead=[deadHelper], got %+v", report.Dead)
	}
	if len(report.TestOnlyConsumers) != 2 {
		t.Fatalf("expected 2 TestOnlyConsumers, got %+v", report.TestOnlyConsumers)
	}
	if report.TestOnlyConsumers[0].Name != "prodHelper" || !report.TestOnlyConsumers[0].TestOnlyConsumers {
		t.Fatalf("unexpected first test-only candidate: %+v", report.TestOnlyConsumers[0])
	}
	if !slices.Equal(report.TestOnlyConsumers[0].TestConsumerPaths, []string{"internal/math/math_test.go"}) {
		t.Fatalf("prodHelper TestConsumerPaths = %v", report.TestOnlyConsumers[0].TestConsumerPaths)
	}
	wantLeafPaths := []string{"internal/math/extra_test.go", "internal/math/math_test.go"}
	if !slices.Equal(report.TestOnlyConsumers[1].TestConsumerPaths, wantLeafPaths) {
		t.Fatalf("leafHelper TestConsumerPaths = %v, want %v", report.TestOnlyConsumers[1].TestConsumerPaths, wantLeafPaths)
	}
}

func TestEvaluatePublicAPIVsInternalAndExternalCallers(t *testing.T) {
	t.Parallel()

	snap := Snapshot{
		Files: []FileRecord{
			{Path: "pkg/api/api.go", Language: "go", ContentHash: "h1", Extractor: "go_ast"},
			{Path: "internal/core/core.go", Language: "go", ContentHash: "h2", Extractor: "go_ast"},
		},
		Coverage: []FileCoverage{
			{Path: "pkg/api/api.go", CoverageMethod: CoverageCompilerGo, ContentHash: "h1"},
			{Path: "internal/core/core.go", CoverageMethod: CoverageCompilerGo, ContentHash: "h2"},
		},
		Nodes: []NodeRecord{
			{UID: "pkg/api/api.go:function:ExportedPublic", Path: "pkg/api/api.go", Name: "ExportedPublic", Kind: "function", Language: "go", Exported: true, StartLine: 5},
			{UID: "pkg/api/api.go:function:unexportedDead", Path: "pkg/api/api.go", Name: "unexportedDead", Kind: "function", Language: "go", Exported: false, StartLine: 10},
			{UID: "internal/core/core.go:function:UsedFromPublic", Path: "internal/core/core.go", Name: "UsedFromPublic", Kind: "function", Language: "go", Exported: true, StartLine: 5},
			{UID: "internal/core/core.go:function:InternalExportedDead", Path: "internal/core/core.go", Name: "InternalExportedDead", Kind: "function", Language: "go", Exported: true, StartLine: 10},
		},
		Edges: []EdgeRecord{
			{SourceUID: "pkg/api/api.go:function:ExportedPublic", TargetUID: "internal/core/core.go:function:UsedFromPublic", EdgeKind: EdgeKindCalls, SourcePath: "pkg/api/api.go"},
		},
	}

	full := Evaluate(snap, Options{})
	if full.Truth.Level != TruthExact {
		t.Fatalf("expected exact truth on full module, got %+v", full.Truth)
	}
	if len(full.Suppressed) != 1 || full.Suppressed[0].UID != "pkg/api/api.go:function:ExportedPublic" || full.Suppressed[0].RootCategory != RootCategoryLibraryPublicAPI {
		t.Fatalf("expected ExportedPublic suppressed as library_public_api, got %+v", full.Suppressed)
	}
	deadUIDs := []string{full.Dead[0].UID, full.Dead[1].UID}
	wantDead := []string{"internal/core/core.go:function:InternalExportedDead", "pkg/api/api.go:function:unexportedDead"}
	if !slices.Equal(deadUIDs, wantDead) {
		t.Fatalf("Dead = %v, want %v", deadUIDs, wantDead)
	}

	// Scoped query on internal/core: UsedFromPublic stays live via external non-test caller!
	scoped := Evaluate(snap, Options{ScopePrefix: "internal/core"})
	if scoped.Truth.Level != TruthExact {
		t.Fatalf("expected exact truth on internal/core with covered sibling, got %+v", scoped.Truth)
	}
	if len(scoped.Dead) != 1 || scoped.Dead[0].UID != "internal/core/core.go:function:InternalExportedDead" {
		t.Fatalf("scoped Dead = %+v, want [InternalExportedDead]", scoped.Dead)
	}
}

func TestEvaluateModeledFrameworksPopulateRecognizedAndSuppressHandlers(t *testing.T) {
	t.Parallel()

	nodes := []NodeRecord{
		{UID: "internal/srv/srv.go:function:liveGin", Path: "internal/srv/srv.go", Name: "liveGin", Kind: "function", Language: "go", StartLine: 6},
		{UID: "internal/srv/srv.go:function:liveHTTP", Path: "internal/srv/srv.go", Name: "liveHTTP", Kind: "function", Language: "go", StartLine: 7},
		{UID: "internal/srv/srv.go:function:deadFunc", Path: "internal/srv/srv.go", Name: "deadFunc", Kind: "function", Language: "go", StartLine: 8},
		{UID: "internal/srv/srv.go:function:wire", Path: "internal/srv/srv.go", Name: "wire", Kind: "function", Language: "go", StartLine: 9},
		{UID: "cmd/srv/main.go:function:main", Path: "cmd/srv/main.go", Name: "main", Kind: "function", Language: "go", StartLine: 3},
	}
	frameworkRoots := []SymbolRootRecord{
		{UID: "internal/srv/srv.go:function:liveGin", Path: "internal/srv/srv.go", Category: RootCategoryHTTPAndRPCRoots, Kind: "go.gin_handler", Framework: FrameworkGin},
		{UID: "internal/srv/srv.go:function:liveHTTP", Path: "internal/srv/srv.go", Category: RootCategoryHTTPAndRPCRoots, Kind: "go.net_http_handler", Framework: FrameworkNetHTTP},
	}

	snap := Snapshot{
		Files: []FileRecord{
			{Path: "cmd/srv/main.go", Language: "go", ContentHash: "hm", Extractor: "go_ast"},
			{Path: "internal/srv/srv.go", Language: "go", ContentHash: "hs", Extractor: "go_ast"},
		},
		Coverage: []FileCoverage{
			{Path: "cmd/srv/main.go", CoverageMethod: CoverageCompilerGo, ContentHash: "hm"},
			{Path: "internal/srv/srv.go", CoverageMethod: CoverageCompilerGo, ContentHash: "hs"},
		},
		Nodes: nodes,
		Edges: []EdgeRecord{
			{SourceUID: "cmd/srv/main.go:function:main", TargetUID: "internal/srv/srv.go:function:wire", EdgeKind: EdgeKindCalls, SourcePath: "cmd/srv/main.go"},
		},
		Roots: frameworkRoots,
	}

	report := Evaluate(snap, Options{})
	if report.Truth.Level != TruthExact {
		t.Fatalf("expected exact truth, got %+v", report.Truth)
	}
	if len(report.Dead) != 1 || report.Dead[0].Name != "deadFunc" {
		t.Fatalf("expected Dead=[deadFunc], got %+v", report.Dead)
	}
	wantFrameworks := []string{FrameworkGin, FrameworkNetHTTP}
	if !slices.Equal(report.Analysis.FrameworksRecognized, wantFrameworks) {
		t.Fatalf("FrameworksRecognized = %v, want %v", report.Analysis.FrameworksRecognized, wantFrameworks)
	}
}

func TestEvaluateTruncationSourcesDowngradeExactToDerived(t *testing.T) {
	t.Parallel()

	snap := Snapshot{
		Files: []FileRecord{
			{Path: "internal/a/a.go", Language: "go", ContentHash: "h1", Extractor: "go_ast"},
		},
		Coverage: []FileCoverage{
			{Path: "internal/a/a.go", CoverageMethod: CoverageCompilerGo, ContentHash: "h1"},
		},
		Nodes: []NodeRecord{
			{UID: "internal/a/a.go:function:dead1", Path: "internal/a/a.go", Name: "dead1", Kind: "function", Language: "go", StartLine: 5},
			{UID: "internal/a/a.go:function:dead2", Path: "internal/a/a.go", Name: "dead2", Kind: "function", Language: "go", StartLine: 10},
			{UID: "internal/a/a.go:function:dead3", Path: "internal/a/a.go", Name: "dead3", Kind: "function", Language: "go", StartLine: 15},
		},
	}

	// Baseline untruncated is exact.
	base := Evaluate(snap, Options{})
	if base.Truth.Level != TruthExact || base.Truncated || base.TotalDead != 3 {
		t.Fatalf("baseline should be exact untruncated with 3 dead, got %+v", base)
	}

	t.Run("limit cut", func(t *testing.T) {
		t.Parallel()
		rep := Evaluate(snap, Options{Limit: 2})
		if !rep.Truncated || rep.Truth.Level != TruthDerived || rep.Analysis.ExactnessCertified {
			t.Fatalf("limit cut must set Truncated=true and downgrade to derived: %+v", rep)
		}
		if len(rep.Dead) != 2 || rep.TotalDead != 3 {
			t.Fatalf("len(Dead)=%d TotalDead=%d, want 2 and 3", len(rep.Dead), rep.TotalDead)
		}
	})

	t.Run("offset greater than zero", func(t *testing.T) {
		t.Parallel()
		rep := Evaluate(snap, Options{Offset: 1})
		if !rep.Truncated || rep.Truth.Level != TruthDerived || rep.Analysis.ExactnessCertified {
			t.Fatalf("offset>0 must set Truncated=true and downgrade to derived: %+v", rep)
		}
		if len(rep.Dead) != 2 || rep.Dead[0].Name != "dead2" {
			t.Fatalf("unexpected paged dead list: %+v", rep.Dead)
		}
	})

	t.Run("candidate scan cap", func(t *testing.T) {
		t.Parallel()
		rep := Evaluate(snap, Options{CandidateScanCap: 2})
		if !rep.Truncated || rep.Truth.Level != TruthDerived || rep.Analysis.ExactnessCertified {
			t.Fatalf("CandidateScanCap cut must set Truncated=true and downgrade to derived: %+v", rep)
		}
		if len(rep.Dead) != 2 {
			t.Fatalf("len(Dead)=%d, want 2", len(rep.Dead))
		}
	})

	t.Run("max_bytes budget cut", func(t *testing.T) {
		t.Parallel()
		fullBytes, err := json.Marshal(base)
		if err != nil {
			t.Fatalf("json.Marshal(base): %v", err)
		}
		budget := len(fullBytes) - 80
		rep := Evaluate(snap, Options{MaxBytes: budget})
		if !rep.Truncated || rep.Truth.Level != TruthDerived || rep.Analysis.ExactnessCertified {
			t.Fatalf("MaxBytes cut must set Truncated=true and downgrade to derived: %+v", rep)
		}
		gotBytes, err := json.Marshal(rep)
		if err != nil {
			t.Fatalf("json.Marshal(rep): %v", err)
		}
		if len(gotBytes) > budget {
			t.Fatalf("encoded report bytes = %d exceeds MaxBytes=%d", len(gotBytes), budget)
		}
		if len(rep.Dead) >= len(base.Dead) {
			t.Fatalf("expected Dead to be trimmed by MaxBytes budget, got len=%d", len(rep.Dead))
		}
	})
}

func TestEvaluateDeterministicOrderingAndSortedBlockers(t *testing.T) {
	t.Parallel()

	snapA := Snapshot{
		Files: []FileRecord{
			{Path: "internal/z/z.go", Language: "go", ContentHash: "hz", Extractor: "go_ast"},
			{Path: "internal/a/a.go", Language: "go", ContentHash: "ha", Extractor: "go_ast"},
		},
		Coverage: []FileCoverage{
			{Path: "internal/z/z.go", CoverageMethod: CoverageCompilerGo, ContentHash: "hz"},
			{Path: "internal/a/a.go", CoverageMethod: CoverageCompilerGo, ContentHash: "ha"},
		},
		Nodes: []NodeRecord{
			{UID: "internal/z/z.go:function:z2", Path: "internal/z/z.go", Name: "z2", Kind: "function", Language: "go", StartLine: 20},
			{UID: "internal/a/a.go:function:a1", Path: "internal/a/a.go", Name: "a1", Kind: "function", Language: "go", StartLine: 5},
			{UID: "internal/z/z.go:function:z1", Path: "internal/z/z.go", Name: "z1", Kind: "function", Language: "go", StartLine: 10},
		},
		Blockers: []BlockerRecord{
			{Path: "internal/z/z.go", Kind: BlockerUnsafeUsage, Line: 15, Detail: "b"},
			{Path: "internal/a/a.go", Kind: BlockerReflectUsage, Line: 4, Detail: "a"},
			{Path: "internal/a/a.go", Kind: BlockerReflectUsage, Line: 4, Detail: "a"}, // duplicate
			{Path: "internal/z/z.go", Kind: BlockerGoEmbed, Line: 3, Detail: "embed"},
		},
	}

	snapB := Snapshot{
		Files:    []FileRecord{snapA.Files[1], snapA.Files[0]},
		Coverage: []FileCoverage{snapA.Coverage[1], snapA.Coverage[0]},
		Nodes:    []NodeRecord{snapA.Nodes[1], snapA.Nodes[2], snapA.Nodes[0]},
		Blockers: []BlockerRecord{snapA.Blockers[3], snapA.Blockers[0], snapA.Blockers[1]},
	}

	repA := Evaluate(snapA, Options{})
	repB := Evaluate(snapB, Options{})

	rawA, err := json.Marshal(repA)
	if err != nil {
		t.Fatalf("json.Marshal(repA): %v", err)
	}
	rawB, err := json.Marshal(repB)
	if err != nil {
		t.Fatalf("json.Marshal(repB): %v", err)
	}
	if string(rawA) != string(rawB) {
		t.Fatalf("non-deterministic output:\nA=%s\nB=%s", string(rawA), string(rawB))
	}
	if len(repA.Dead) != 3 || repA.Dead[0].Name != "a1" || repA.Dead[1].Name != "z1" || repA.Dead[2].Name != "z2" {
		t.Fatalf("unexpected Dead order: %+v", repA.Dead)
	}
	if len(repA.Analysis.ObservedBlockers) != 3 {
		t.Fatalf("expected 3 deduplicated blockers, got %+v", repA.Analysis.ObservedBlockers)
	}
	if repA.Analysis.ObservedBlockers[0].Path != "internal/a/a.go" ||
		repA.Analysis.ObservedBlockers[1].Line != 3 ||
		repA.Analysis.ObservedBlockers[2].Line != 15 {
		t.Fatalf("unexpected blocker sort order: %+v", repA.Analysis.ObservedBlockers)
	}
}
