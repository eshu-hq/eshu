// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build cgo

package localgraph

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

func TestTreeSitterMultiLanguageRichASTFixtures(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()
	writeTreeSitterRichFixtures(t, repoDir)

	store, err := Open(ctx, filepath.Join(t.TempDir(), "rich-ts.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	stats, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir})
	if err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}
	if stats.FilesIndexed != 17 {
		t.Fatalf("FilesIndexed = %d, want 17", stats.FilesIndexed)
	}

	m := store.Metrics()
	if m.GoASTFiles != 1 || m.TreeSitterFiles != 16 || m.LexicalFiles != 0 {
		t.Fatalf("unexpected StoreMetrics: %+v (want go_ast=1, tree_sitter=16, lexical=0)", m)
	}

	assertRichTreeSitterSymbols(t, ctx, store)
	assertRichTreeSitterEdges(t, ctx, store)
}

func assertRichTreeSitterSymbols(t *testing.T, ctx context.Context, store *Store) {
	t.Helper()

	mustFind := []struct {
		name      string
		lang      string
		kind      string
		receiver  string
		sigSubstr string
		wantTest  bool
	}{
		{name: "formatPrice", lang: "typescript", kind: "function", sigSubstr: "amount: Price"},
		{name: "padZero", lang: "typescript", kind: "function"},
		{name: "formatArrow", lang: "typescript", kind: "function"},
		{name: "PriceWidget", lang: "typescript", kind: "class", sigSubstr: "@Component"},
		{name: "render", lang: "typescript", kind: "method", receiver: "PriceWidget", sigSubstr: "@memoize"},
		{name: "innerFormat", lang: "javascript", kind: "function"},
		{name: "with_default_dict", lang: "python", kind: "function", sigSubstr: "def with_default_dict(x={}):"},
		{name: "inline_default_dict", lang: "python", kind: "function", sigSubstr: "def inline_default_dict(x={}):"},
		{name: "Config", lang: "python", kind: "class"},
		{name: "predict", lang: "python", kind: "method", receiver: "Predictor", sigSubstr: "@app.route"},
		{name: "inner_adjust", lang: "python", kind: "function"},
		{name: "start", lang: "rust", kind: "method", receiver: "Engine"},
		{name: "inner_boot", lang: "rust", kind: "function"},
		{name: "test_engine_boot", lang: "rust", kind: "function", sigSubstr: "#[test]", wantTest: true},
		{name: "execute", lang: "java", kind: "method", receiver: "App", sigSubstr: "@GetMapping"},
		{name: "verifyExecute", lang: "java", kind: "method", receiver: "App", wantTest: true},
		{name: "perform", lang: "ruby", kind: "method", receiver: "Worker"},
		{name: "Handler", lang: "php", kind: "class", sigSubstr: `#[Route("/items")]`},
		{name: "handle", lang: "php", kind: "method", receiver: "Handler"},
		{name: "compute_sum", lang: "c", kind: "function"},
		{name: "Vec2", lang: "c", kind: "struct"},
		{name: "Scalar", lang: "c", kind: "type"},
		{name: "compute", lang: "cpp", kind: "method", receiver: "Calc"},
		{name: "Run", lang: "csharp", kind: "method", receiver: "Svc", sigSubstr: "[Fact]", wantTest: true},
		{name: "LocalStep", lang: "csharp", kind: "function"},
		{name: "launch", lang: "kotlin", kind: "method", receiver: "KtService", sigSubstr: "@Route"},
		{name: "innerLaunch", lang: "kotlin", kind: "function"},
		{name: "SwiftApp", lang: "swift", kind: "class", sigSubstr: "@MainActor"},
		{name: "startApp", lang: "swift", kind: "method", receiver: "SwiftApp"},
		{name: "innerStart", lang: "swift", kind: "function"},
	}

	for _, want := range mustFind {
		syms, _, err := store.FindSymbols(ctx, SymbolQuery{Symbol: want.name, Language: want.lang})
		if err != nil || len(syms) == 0 {
			t.Fatalf("missing symbol %s (%s): len=%d err=%v", want.name, want.lang, len(syms), err)
		}
		var matched *SymbolRecord
		for i := range syms {
			if syms[i].Kind == want.kind && syms[i].Receiver == want.receiver {
				matched = &syms[i]
				break
			}
		}
		if matched == nil {
			t.Fatalf("symbol %s (%s): no match with kind=%q receiver=%q in %+v", want.name, want.lang, want.kind, want.receiver, syms)
		}
		if matched.Extractor != ExtractorTreeSitter {
			t.Errorf("symbol %s (%s) extractor = %q, want %q", want.name, want.lang, matched.Extractor, ExtractorTreeSitter)
		}
		if matched.StartLine < 1 || matched.EndLine < matched.StartLine {
			t.Errorf("symbol %s (%s) invalid lines %d..%d", want.name, want.lang, matched.StartLine, matched.EndLine)
		}
		if want.sigSubstr != "" && !strings.Contains(matched.Signature, want.sigSubstr) {
			t.Errorf("symbol %s (%s) signature %q missing %q", want.name, want.lang, matched.Signature, want.sigSubstr)
		}
		if want.wantTest && !matched.IsTest {
			t.Errorf("symbol %s (%s) expected IsTest=true", want.name, want.lang)
		}
	}

	goSyms, _, err := store.FindSymbols(ctx, SymbolQuery{Symbol: "GoEntry", Language: "go"})
	if err != nil || len(goSyms) != 1 || goSyms[0].Extractor != ExtractorGoAST {
		t.Fatalf("GoEntry should remain go_ast, got %+v err=%v", goSyms, err)
	}
}

func assertRichTreeSitterEdges(t *testing.T, ctx context.Context, store *Store) {
	t.Helper()

	mustHaveCaller := []struct {
		callee string
		lang   string
		caller string
	}{
		{callee: "formatPrice", lang: "typescript", caller: "render"},
		{callee: "formatPrice", lang: "typescript", caller: "formatArrow"},
		{callee: "formatPrice", lang: "typescript", caller: "innerFormat"},
		{callee: "normalize_score", lang: "python", caller: "inner_adjust"},
		{callee: "boot_engine", lang: "rust", caller: "inner_boot"},
		{callee: "runTask", lang: "java", caller: "execute"},
		{callee: "step_one", lang: "ruby", caller: "perform"},
		{callee: "process_item", lang: "php", caller: "handle"},
		{callee: "helper_add", lang: "c", caller: "compute_sum"},
		{callee: "add_vals", lang: "cpp", caller: "compute"},
		{callee: "DoWork", lang: "csharp", caller: "LocalStep"},
		{callee: "DoWork", lang: "csharp", caller: "RunExpress"},
		{callee: "ktHelper", lang: "kotlin", caller: "innerLaunch"},
		{callee: "swiftHelper", lang: "swift", caller: "innerStart"},
	}

	for _, edge := range mustHaveCaller {
		syms, _, err := store.FindSymbols(ctx, SymbolQuery{Symbol: edge.callee, Language: edge.lang})
		if err != nil || len(syms) == 0 {
			t.Fatalf("find callee %s (%s): err=%v", edge.callee, edge.lang, err)
		}
		callers, _, err := store.GetCallers(ctx, syms[0].UID, 2, 20, 0)
		if err != nil {
			t.Fatalf("GetCallers(%s): %v", edge.callee, err)
		}
		found := false
		for _, c := range callers {
			if c.Symbol.Name == edge.caller {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected caller %q for %s (%s), got %+v", edge.caller, edge.callee, edge.lang, callers)
		}
	}

	var reexportImports int
	if err := store.reader.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM edges WHERE worktree_id = ? AND edge_kind = ? AND source_path IN ('web/index.ts', 'native/lib.rs')`,
		store.WorktreeID(), EdgeKindImports,
	).Scan(&reexportImports); err != nil {
		t.Fatalf("query re-export imports: %v", err)
	}
	if reexportImports < 2 {
		t.Fatalf("expected >=2 re-export IMPORTS edges for web/index.ts and native/lib.rs, got %d", reexportImports)
	}

	var jsInheritsCount int
	if err := store.reader.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM edges e
		 JOIN nodes src ON src.worktree_id = e.worktree_id AND src.uid = e.source_uid
		 JOIN nodes dst ON dst.worktree_id = e.worktree_id AND dst.uid = e.target_uid
		 WHERE e.worktree_id = ? AND e.edge_kind = ?
		   AND e.source_path = 'web/legacy.js'
		   AND src.name = 'LegacyPrinter' AND dst.name = 'BasePrinter'`,
		store.WorktreeID(), EdgeKindInherits,
	).Scan(&jsInheritsCount); err != nil {
		t.Fatalf("query JS INHERITS edge: %v", err)
	}
	if jsInheritsCount != 1 {
		t.Fatalf("expected 1 JS INHERITS edge LegacyPrinter -> BasePrinter, got %d", jsInheritsCount)
	}

	var inheritsCount int
	if err := store.reader.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM edges WHERE worktree_id = ? AND edge_kind = ?`,
		store.WorktreeID(), EdgeKindInherits,
	).Scan(&inheritsCount); err != nil {
		t.Fatalf("query INHERITS edges: %v", err)
	}
	if inheritsCount < 6 {
		t.Fatalf("expected >=6 INHERITS edges across TSX/JS/Python/C++/C#/Swift, got %d", inheritsCount)
	}
}

func TestTreeSitterBoundedParserPoolAndConcurrentRace(t *testing.T) {
	pool := &tsParserPool{
		languages: make(map[string]*tree_sitter.Language),
		freeLists: make(map[string]chan *tree_sitter.Parser),
	}
	const totalBorrowed = tsParserFreeListCapacity + 8
	borrowed := make([]*tree_sitter.Parser, 0, totalBorrowed)
	for i := 0; i < totalBorrowed; i++ {
		p, err := pool.borrow("typescript")
		if err != nil {
			t.Fatalf("borrow #%d: %v", i, err)
		}
		borrowed = append(borrowed, p)
	}
	for _, p := range borrowed {
		pool.release("typescript", p)
	}
	if got := len(pool.freeList("typescript")); got != tsParserFreeListCapacity {
		t.Fatalf("freeList len = %d, want bounded cap %d", got, tsParserFreeListCapacity)
	}
	ch := pool.freeList("typescript")
	for len(ch) > 0 {
		p := <-ch
		p.Close()
	}

	samples := []struct {
		path string
		lang string
		src  string
	}{
		{"a.ts", "typescript", "export function f(x: number) { return g(x); }\nfunction g(x: number) { return x; }\n"},
		{"b.tsx", "typescript", "export const C = () => <span />;\n"},
		{"c.py", "python", "def alpha():\n    return beta()\ndef beta():\n    return 1\n"},
		{"d.rs", "rust", "pub fn alpha() { beta(); }\npub fn beta() {}\n"},
		{"e.java", "java", "class A { void f() { g(); } void g() {} }\n"},
		{"f.rb", "ruby", "class R\n  def f\n    g()\n  end\n  def g; 1; end\nend\n"},
		{"g.php", "php", "<?php\nfunction f() { g(); }\nfunction g() {}\n"},
		{"h.c", "c", "void g(void) {}\nvoid f(void) { g(); }\n"},
		{"i.cpp", "cpp", "class C { void f() { g(); } void g() {} };\n"},
		{"j.cs", "csharp", "class S { void F() { G(); } void G() {} }\n"},
		{"k.kt", "kotlin", "fun f() { g() }\nfun g() {}\n"},
		{"l.swift", "swift", "func f() { g() }\nfunc g() {}\n"},
	}

	var wg sync.WaitGroup
	for g := 0; g < 12; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for iter := 0; iter < 5; iter++ {
				s := samples[(id+iter)%len(samples)]
				ef := extractFileContent(s.path, "hash", s.lang, ExtractorTreeSitter, []byte(s.src))
				if ef.Extractor != ExtractorTreeSitter {
					t.Errorf("extractor = %q, want %q", ef.Extractor, ExtractorTreeSitter)
				}
				if len(ef.Nodes) == 0 {
					t.Errorf("expected AST nodes for %s (%s)", s.path, s.lang)
				}
			}
		}(g)
	}
	wg.Wait()

	ef := extractFileContent("unknown.xyz", "hash", "unknown_lang", ExtractorTreeSitter, []byte("function fake() {}"))
	if ef.Extractor != ExtractorTreeSitter || len(ef.Nodes) != 0 {
		t.Fatalf("unsupported grammar must not fall back to lexical under tree_sitter label: %+v", ef)
	}
}
