// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package exactdeadcode

import (
	"encoding/json"
	"strings"
	"testing"
)

func exactGoSnapshot() Snapshot {
	return Snapshot{
		WorktreeID: "wt-1",
		Files: []FileRecord{
			{Path: "cmd/app/main.go", Language: "go", ContentHash: "hash-main", Extractor: "go_ast"},
			{Path: "internal/svc/svc.go", Language: "go", ContentHash: "hash-svc", Extractor: "go_ast"},
		},
		Coverage: []FileCoverage{
			{Path: "cmd/app/main.go", CoverageMethod: CoverageCompilerGo, ContentHash: "hash-main"},
			{Path: "internal/svc/svc.go", CoverageMethod: CoverageCompilerGo, ContentHash: "hash-svc"},
		},
		Nodes: []NodeRecord{
			{UID: "cmd/app/main.go:function:main", Path: "cmd/app/main.go", Name: "main", Kind: "function", Language: "go", StartLine: 5, EndLine: 10},
			{UID: "internal/svc/svc.go:function:Run", Path: "internal/svc/svc.go", Name: "Run", Kind: "function", Language: "go", Exported: true, StartLine: 5, EndLine: 12},
		},
	}
}

func TestCertifyScopePositiveCases(t *testing.T) {
	t.Parallel()

	t.Run("100 percent compiler_go coverage promotes to exact", func(t *testing.T) {
		t.Parallel()
		cert := CertifyScope(exactGoSnapshot(), Options{}, false)
		if !cert.Exact {
			t.Fatalf("expected Exact=true, got false (blockers=%+v, reason=%q)", cert.ObservedBlockers, cert.Truth.Reason)
		}
		if cert.Truth.Level != TruthExact {
			t.Fatalf("Truth.Level = %q, want %q", cert.Truth.Level, TruthExact)
		}
		if cert.Truth.Basis != TruthBasisSemanticFacts {
			t.Fatalf("Truth.Basis = %q, want %q", cert.Truth.Basis, TruthBasisSemanticFacts)
		}
		if cert.Truth.Profile != TruthProfileLocalLightweight {
			t.Fatalf("Truth.Profile = %q, want %q", cert.Truth.Profile, TruthProfileLocalLightweight)
		}
		if cert.Truth.Capability != TruthCapabilityFindDeadCode {
			t.Fatalf("Truth.Capability = %q, want %q", cert.Truth.Capability, TruthCapabilityFindDeadCode)
		}
		if len(cert.ObservedBlockers) != 0 {
			t.Fatalf("expected 0 blockers, got %+v", cert.ObservedBlockers)
		}
		if cert.Coverage.CompilerGoFiles != 2 || cert.Coverage.TotalFiles != 2 {
			t.Fatalf("unexpected coverage summary: %+v", cert.Coverage)
		}

		// Verify Truth JSON omits backend per Arbiter Fork 3 C3.1.
		raw, err := json.Marshal(cert.Truth)
		if err != nil {
			t.Fatalf("json.Marshal(Truth): %v", err)
		}
		if strings.Contains(string(raw), `"backend"`) {
			t.Fatalf("Truth JSON must not include backend field: %s", string(raw))
		}
	})

	t.Run("100 percent scip coverage on Go scope promotes to exact", func(t *testing.T) {
		t.Parallel()
		snap := exactGoSnapshot()
		snap.Coverage[0].CoverageMethod = CoverageSCIP
		snap.Coverage[1].CoverageMethod = CoverageSCIP
		cert := CertifyScope(snap, Options{}, false)
		if !cert.Exact || cert.Truth.Level != TruthExact {
			t.Fatalf("expected exact for SCIP-covered Go scope, got %+v", cert)
		}
		if cert.Coverage.SCIPFiles != 2 {
			t.Fatalf("SCIPFiles = %d, want 2", cert.Coverage.SCIPFiles)
		}
	})

	t.Run("mixed compiler_go and scip on Go scope promotes to exact", func(t *testing.T) {
		t.Parallel()
		snap := exactGoSnapshot()
		snap.Coverage[1].CoverageMethod = CoverageSCIP
		cert := CertifyScope(snap, Options{}, false)
		if !cert.Exact || cert.Truth.Level != TruthExact {
			t.Fatalf("expected exact for mixed compiler_go+scip Go scope, got %+v", cert)
		}
		if cert.Coverage.CompilerGoFiles != 1 || cert.Coverage.SCIPFiles != 1 {
			t.Fatalf("unexpected coverage summary: %+v", cert.Coverage)
		}
	})

	t.Run("narrowed internal scope with exact-grade sibling promotes to exact", func(t *testing.T) {
		t.Parallel()
		cert := CertifyScope(exactGoSnapshot(), Options{ScopePrefix: "internal/svc"}, false)
		if !cert.Exact || cert.Truth.Level != TruthExact {
			t.Fatalf("expected exact when sibling is exact-grade, got %+v", cert)
		}
	})

	t.Run("narrowed scope with only unexported symbols tolerates uncovered sibling without go_linkname", func(t *testing.T) {
		t.Parallel()
		snap := Snapshot{
			Files: []FileRecord{
				{Path: "internal/a/a.go", Language: "go", ContentHash: "ha"},
				{Path: "internal/b/b.go", Language: "go", ContentHash: "hb"},
			},
			Coverage: []FileCoverage{
				{Path: "internal/a/a.go", CoverageMethod: CoverageCompilerGo, ContentHash: "ha"},
			},
			Nodes: []NodeRecord{
				{UID: "internal/a/a.go:function:helper", Path: "internal/a/a.go", Name: "helper", Kind: "function", Language: "go", Exported: false},
			},
		}
		cert := CertifyScope(snap, Options{ScopePrefix: "internal/a"}, false)
		if !cert.Exact || cert.Truth.Level != TruthExact {
			t.Fatalf("unexported-only scope should certify exact, got %+v", cert)
		}
	})
}

func TestCertifyScopeAll15BlockersFailClosed(t *testing.T) {
	t.Parallel()

	allKinds := AllBlockerKinds()
	if len(allKinds) != 15 {
		t.Fatalf("AllBlockerKinds() len = %d, want 15", len(allKinds))
	}

	for _, kind := range allKinds {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			if !IsKnownBlockerKind(kind) {
				t.Fatalf("IsKnownBlockerKind(%q) = false", kind)
			}
			snap := exactGoSnapshot()
			snap.Blockers = []BlockerRecord{
				{Path: "internal/svc/svc.go", Kind: kind, Line: 7, Detail: "synthetic " + kind},
			}
			cert := CertifyScope(snap, Options{}, false)
			if cert.Exact || cert.Truth.Level != TruthDerived {
				t.Fatalf("blocker %q must keep truth derived, got %+v", kind, cert)
			}
			found := false
			for _, b := range cert.ObservedBlockers {
				if b.Kind == kind {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("expected blocker %q in ObservedBlockers=%+v", kind, cert.ObservedBlockers)
			}
			if !strings.Contains(cert.Truth.Reason, kind) {
				t.Errorf("Truth.Reason %q should mention blocker %q", cert.Truth.Reason, kind)
			}
		})
	}
}

func TestCertifyScopeSixClausesNegativeCases(t *testing.T) {
	t.Parallel()

	t.Run("clause 1 empty scope stays derived", func(t *testing.T) {
		t.Parallel()
		cert := CertifyScope(exactGoSnapshot(), Options{ScopePrefix: "does/not/exist"}, false)
		if cert.Exact || cert.Truth.Level != TruthDerived {
			t.Fatalf("empty scope must stay derived, got %+v", cert)
		}
	})

	t.Run("clause 2 stale content_hash synthesizes missing_compiler_coverage", func(t *testing.T) {
		t.Parallel()
		snap := exactGoSnapshot()
		snap.Coverage[1].ContentHash = "old-hash"
		cert := CertifyScope(snap, Options{}, false)
		if cert.Exact || cert.Truth.Level != TruthDerived {
			t.Fatalf("stale coverage hash must stay derived, got %+v", cert)
		}
		if cert.Coverage.StaleCoverageFiles != 1 || cert.Coverage.UncoveredFiles != 1 {
			t.Fatalf("unexpected coverage summary: %+v", cert.Coverage)
		}
		if len(cert.ObservedBlockers) != 1 || cert.ObservedBlockers[0].Kind != BlockerMissingCompilerCoverage {
			t.Fatalf("expected missing_compiler_coverage blocker, got %+v", cert.ObservedBlockers)
		}
	})

	t.Run("clause 2 heuristic coverage synthesizes missing_compiler_coverage", func(t *testing.T) {
		t.Parallel()
		snap := exactGoSnapshot()
		snap.Coverage[0].CoverageMethod = CoverageHeuristic
		cert := CertifyScope(snap, Options{}, false)
		if cert.Exact || cert.Truth.Level != TruthDerived {
			t.Fatalf("heuristic coverage must stay derived, got %+v", cert)
		}
		if cert.Coverage.HeuristicFiles != 1 {
			t.Fatalf("HeuristicFiles = %d, want 1", cert.Coverage.HeuristicFiles)
		}
	})

	t.Run("clause 3 skipped file synthesizes skipped_source_file", func(t *testing.T) {
		t.Parallel()
		snap := exactGoSnapshot()
		snap.SkippedFiles = []string{"internal/svc/huge.go"}
		cert := CertifyScope(snap, Options{ScopePrefix: "internal/svc"}, false)
		if cert.Exact || cert.Truth.Level != TruthDerived {
			t.Fatalf("skipped file must stay derived, got %+v", cert)
		}
		if cert.Coverage.SkippedFiles != 1 {
			t.Fatalf("SkippedFiles = %d, want 1", cert.Coverage.SkippedFiles)
		}
		if len(cert.ObservedBlockers) != 1 || cert.ObservedBlockers[0].Kind != BlockerSkippedSourceFile {
			t.Fatalf("expected skipped_source_file blocker, got %+v", cert.ObservedBlockers)
		}
	})

	t.Run("clause 3 blocker on test or generated file still blocks exactness", func(t *testing.T) {
		t.Parallel()
		snap := exactGoSnapshot()
		snap.Files = append(snap.Files,
			FileRecord{Path: "internal/svc/svc_test.go", Language: "go", ContentHash: "ht", IsTest: true},
			FileRecord{Path: "internal/svc/gen.go", Language: "go", ContentHash: "hg", IsGenerated: true},
		)
		snap.Coverage = append(snap.Coverage,
			FileCoverage{Path: "internal/svc/svc_test.go", CoverageMethod: CoverageCompilerGo, ContentHash: "ht"},
			FileCoverage{Path: "internal/svc/gen.go", CoverageMethod: CoverageCompilerGo, ContentHash: "hg"},
		)
		snap.Blockers = []BlockerRecord{
			{Path: "internal/svc/svc_test.go", Kind: BlockerReflectUsage, Line: 3},
			{Path: "internal/svc/gen.go", Kind: BlockerUnsafeUsage, Line: 4},
		}
		cert := CertifyScope(snap, Options{}, false)
		if cert.Exact || cert.Truth.Level != TruthDerived {
			t.Fatalf("blockers on test/generated files must keep truth derived, got %+v", cert)
		}
		if len(cert.ObservedBlockers) != 2 {
			t.Fatalf("expected 2 blockers, got %+v", cert.ObservedBlockers)
		}
	})

	t.Run("clause 4 non-Go file emits unsupported_exact_language even with SCIP", func(t *testing.T) {
		t.Parallel()
		snap := exactGoSnapshot()
		snap.Files = append(snap.Files, FileRecord{Path: "web/app.ts", Language: "typescript", ContentHash: "hts", Extractor: "tree_sitter"})
		snap.Coverage = append(snap.Coverage, FileCoverage{Path: "web/app.ts", CoverageMethod: CoverageSCIP, ContentHash: "hts"})
		cert := CertifyScope(snap, Options{}, false)
		if cert.Exact || cert.Truth.Level != TruthDerived {
			t.Fatalf("non-Go file must stay derived, got %+v", cert)
		}
		if len(cert.ObservedBlockers) != 1 || cert.ObservedBlockers[0].Kind != BlockerUnsupportedExactLanguage {
			t.Fatalf("expected unsupported_exact_language blocker, got %+v", cert.ObservedBlockers)
		}
	})

	t.Run("clause 5a module-wide go_linkname in sibling blocks narrow scope", func(t *testing.T) {
		t.Parallel()
		snap := exactGoSnapshot()
		snap.Blockers = []BlockerRecord{
			{Path: "cmd/app/main.go", Kind: BlockerGoLinkname, Line: 12, Detail: "runtime linkname"},
		}
		cert := CertifyScope(snap, Options{ScopePrefix: "internal/svc"}, false)
		if cert.Exact || cert.Truth.Level != TruthDerived {
			t.Fatalf("module-wide go_linkname must block narrow scope, got %+v", cert)
		}
		foundLinkname := false
		for _, b := range cert.ObservedBlockers {
			if b.Kind == BlockerGoLinkname {
				foundLinkname = true
			}
		}
		if !foundLinkname {
			t.Fatalf("expected go_linkname blocker in ObservedBlockers=%+v", cert.ObservedBlockers)
		}
	})

	t.Run("clause 5b partial_module_scope on internal exported candidate with uncovered sibling", func(t *testing.T) {
		t.Parallel()
		snap := exactGoSnapshot()
		// Remove coverage from cmd/app/main.go sibling while querying internal/svc (which has exported Run).
		snap.Coverage = snap.Coverage[1:]
		cert := CertifyScope(snap, Options{ScopePrefix: "internal/svc"}, false)
		if cert.Exact || cert.Truth.Level != TruthDerived {
			t.Fatalf("uncovered sibling with internal exported symbol must stay derived, got %+v", cert)
		}
		if len(cert.ObservedBlockers) != 1 || cert.ObservedBlockers[0].Kind != BlockerPartialModuleScope {
			t.Fatalf("expected partial_module_scope blocker, got %+v", cert.ObservedBlockers)
		}
	})

	t.Run("clause 5b single-file scope in multi-file package requires covered same-package sibling", func(t *testing.T) {
		t.Parallel()
		snap := Snapshot{
			Files: []FileRecord{
				{Path: "pkg/a/one.go", Language: "go", ContentHash: "h1"},
				{Path: "pkg/a/two.go", Language: "go", ContentHash: "h2"},
			},
			Coverage: []FileCoverage{
				{Path: "pkg/a/one.go", CoverageMethod: CoverageCompilerGo, ContentHash: "h1"},
			},
			Nodes: []NodeRecord{
				{UID: "pkg/a/one.go:function:helper", Path: "pkg/a/one.go", Name: "helper", Kind: "function", Language: "go"},
			},
		}
		cert := CertifyScope(snap, Options{ScopePrefix: "pkg/a/one.go"}, false)
		if cert.Exact || cert.Truth.Level != TruthDerived {
			t.Fatalf("uncovered same-package sibling must stay derived, got %+v", cert)
		}
		if len(cert.ObservedBlockers) != 1 || cert.ObservedBlockers[0].Kind != BlockerPartialModuleScope {
			t.Fatalf("expected partial_module_scope blocker, got %+v", cert.ObservedBlockers)
		}
	})

	t.Run("clause 6 truncated flag or offset>0 forces derived", func(t *testing.T) {
		t.Parallel()
		certTrunc := CertifyScope(exactGoSnapshot(), Options{}, true)
		if certTrunc.Exact || certTrunc.Truth.Level != TruthDerived {
			t.Fatalf("truncated=true must stay derived, got %+v", certTrunc)
		}
		certOff := CertifyScope(exactGoSnapshot(), Options{Offset: 1}, false)
		if certOff.Exact || certOff.Truth.Level != TruthDerived {
			t.Fatalf("offset>0 must stay derived, got %+v", certOff)
		}
	})
}
