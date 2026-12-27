// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestBoundedCTEQueriesCyclesDeadCodeHubsAndFreshness(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()

	writeTestFile(t, repoDir, "cmd/app/main.go", `package main

import "example.com/demo/internal/core"

func init() {}

func main() {
	core.Alpha()
}
`)
	writeTestFile(t, repoDir, "internal/core/core.go", `package core

func Alpha() {
	Beta()
}

func Beta() {
	Gamma()
	// Mutual cycle back to Alpha to test recursive CTE cycle protection.
	Alpha()
}

func Gamma() {
	Delta()
}

func Delta() {}

func UnusedHelper() {}

// @route("/health")
func DecoratedHandler() {}
`)
	writeTestFile(t, repoDir, "internal/core/core_test.go", `package core

func TestAlpha() {
	Alpha()
}

func BenchmarkAlpha() {}
func FuzzAlpha() {}
func ExampleAlpha() {}
`)

	store, err := Open(ctx, filepath.Join(t.TempDir(), "queries.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	// Before indexing: CheckFreshness reports unavailable.
	freshBefore, err := store.CheckFreshness(ctx, repoDir)
	if err != nil || freshBefore.State != "unavailable" {
		t.Fatalf("expected unavailable before indexing, got %+v err=%v", freshBefore, err)
	}

	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}

	// After indexing: fresh.
	freshNow, err := store.CheckFreshness(ctx, repoDir)
	if err != nil || freshNow.State != "fresh" {
		t.Fatalf("expected fresh after indexing, got %+v err=%v", freshNow, err)
	}

	// SymbolsByFileRanges finds Alpha and Beta in lines 3..11.
	rangeSyms, err := store.SymbolsByFileRanges(ctx, "internal/core/core.go", []LineRange{{Start: 3, End: 11}})
	if err != nil || len(rangeSyms) < 2 {
		t.Fatalf("expected >=2 symbols in range 3..11, got %+v err=%v", rangeSyms, err)
	}

	// FindSymbols fuzzy search.
	fuzzySyms, fuzzyTotal, err := store.FindSymbols(ctx, SymbolQuery{Symbol: "Alph", MatchMode: "fuzzy"})
	if err != nil || fuzzyTotal < 2 || len(fuzzySyms) < 2 {
		t.Fatalf("expected fuzzy matches for Alph, got total=%d syms=%+v err=%v", fuzzyTotal, fuzzySyms, err)
	}

	// GetCallers on Delta with depth=2 vs depth=5 (cycle-safe!).
	deltaRecs, _, err := store.FindSymbols(ctx, SymbolQuery{Symbol: "Delta"})
	if err != nil || len(deltaRecs) != 1 {
		t.Fatalf("find Delta: %+v err=%v", deltaRecs, err)
	}
	callersD1, totalD1, err := store.GetCallers(ctx, deltaRecs[0].UID, 1, 20, 0)
	if err != nil || totalD1 != 1 || callersD1[0].Symbol.Name != "Gamma" {
		t.Fatalf("depth=1 callers of Delta should be [Gamma], got total=%d hits=%+v err=%v", totalD1, callersD1, err)
	}
	callersD5, totalD5, err := store.GetCallers(ctx, deltaRecs[0].UID, 5, 20, 0)
	if err != nil || totalD5 < 4 {
		t.Fatalf("depth=5 callers of Delta should include Gamma, Beta, Alpha, main/TestAlpha, got total=%d hits=%+v err=%v", totalD5, callersD5, err)
	}

	// FindCallChains main -> Delta terminates cleanly despite Alpha <-> Beta cycle.
	mainRecs, _, err := store.FindSymbols(ctx, SymbolQuery{Symbol: "main"})
	if err != nil || len(mainRecs) != 1 {
		t.Fatalf("find main: %+v err=%v", mainRecs, err)
	}
	chains, chainTotal, err := store.FindCallChains(ctx, mainRecs[0].UID, deltaRecs[0].UID, 6, 10, 0)
	if err != nil || chainTotal < 1 || len(chains) < 1 {
		t.Fatalf("expected call chain main -> Delta, got total=%d chains=%+v err=%v", chainTotal, chains, err)
	}
	if chains[0].Depth != 4 || chains[0].Nodes[0].Name != "main" || chains[0].Nodes[len(chains[0].Nodes)-1].Name != "Delta" {
		t.Fatalf("unexpected shortest call chain: %+v", chains[0])
	}

	// FindDeadCode excludes main, init, Test*, Benchmark*, Fuzz*, Example*, and ExcludeDecoratedWith.
	deadAll, deadTotal, err := store.FindDeadCode(ctx, DeadCodeQuery{Limit: 50})
	if err != nil {
		t.Fatalf("FindDeadCode: %v", err)
	}
	deadNames := make(map[string]bool, len(deadAll))
	for _, d := range deadAll {
		deadNames[d.Name] = true
	}
	if !deadNames["UnusedHelper"] || !deadNames["DecoratedHandler"] {
		t.Fatalf("expected UnusedHelper and DecoratedHandler in dead code, got %+v (total=%d)", deadNames, deadTotal)
	}
	for _, excluded := range []string{"main", "init", "TestAlpha", "BenchmarkAlpha", "FuzzAlpha", "ExampleAlpha", "Alpha", "Delta"} {
		if deadNames[excluded] {
			t.Fatalf("symbol %q must NOT appear in dead code", excluded)
		}
	}

	deadFiltered, _, err := store.FindDeadCode(ctx, DeadCodeQuery{
		ExcludeDecoratedWith: []string{"@route"},
		Limit:                50,
	})
	if err != nil {
		t.Fatalf("FindDeadCode ExcludeDecoratedWith: %v", err)
	}
	for _, d := range deadFiltered {
		if d.Name == "DecoratedHandler" {
			t.Fatalf("DecoratedHandler should be excluded by ExcludeDecoratedWith")
		}
	}

	// Max offset 2499 enforcement.
	if _, _, err := store.FindDeadCode(ctx, DeadCodeQuery{Offset: 2500}); err == nil {
		t.Fatal("expected error for FindDeadCode offset > 2499")
	}

	// TopHubs, ModuleClusters, Status.
	hubs, err := store.TopHubs(ctx, 10)
	if err != nil || len(hubs) == 0 {
		t.Fatalf("TopHubs: len=%d err=%v", len(hubs), err)
	}
	clusters, err := store.ModuleClusters(ctx, 10)
	if err != nil || len(clusters) != 2 {
		t.Fatalf("ModuleClusters: expected 2 modules, got %+v err=%v", clusters, err)
	}
	status, err := store.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.Store != "sqlite" || status.SchemaVersion != SchemaVersion || status.FileCount != 3 || status.NodeCount == 0 {
		t.Fatalf("unexpected Status: %+v", status)
	}

	// Editing a file makes CheckFreshness report stale.
	writeTestFile(t, repoDir, "internal/core/core.go", "package core\nfunc Alpha() {}\n")
	staleReport, err := store.CheckFreshness(ctx, repoDir)
	if err != nil || staleReport.State != "stale" || staleReport.ChangedFiles != 1 {
		t.Fatalf("expected stale with 1 changed file, got %+v err=%v", staleReport, err)
	}
}

func TestGitignorePrunedDirsAndMaxFileBytes(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()

	writeTestFile(t, repoDir, ".gitignore", "ignored_dir/\n*.gen.go\n")
	writeTestFile(t, repoDir, "keep.go", "package keep\nfunc Keep() {}\n")
	writeTestFile(t, repoDir, "skip.gen.go", "package keep\nfunc SkipGen() {}\n")
	writeTestFile(t, repoDir, "ignored_dir/a.go", "package ign\nfunc Ign() {}\n")
	writeTestFile(t, repoDir, "node_modules/pkg/index.js", "export function nm() {}\n")
	writeTestFile(t, repoDir, "vendor/lib/lib.go", "package lib\nfunc Vend() {}\n")
	writeTestFile(t, repoDir, "big.go", "package keep\n// "+strings.Repeat("x", 4096)+"\nfunc Big() {}\n")

	store, err := Open(ctx, filepath.Join(t.TempDir(), "filter.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	stats, err := store.IndexWorktree(ctx, IndexOptions{
		WorktreeRoot: repoDir,
		MaxFileBytes: 1024,
	})
	if err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}
	if stats.FilesIndexed != 1 {
		t.Fatalf("expected only keep.go indexed, got %d", stats.FilesIndexed)
	}
	syms, total, err := store.FindSymbols(ctx, SymbolQuery{})
	if err != nil || total != 1 || syms[0].Name != "Keep" {
		t.Fatalf("expected only Keep symbol, got total=%d syms=%+v err=%v", total, syms, err)
	}
}

func TestMultiLanguageExtractionGoTSPythonAndOthers(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()

	writeTestFile(t, repoDir, "go/svc.go", `package svc
type Base struct{}
type Service struct {
	Base
}
func (s *Service) Handle() { s.helper() }
func (s *Service) helper() {}
`)
	writeTestFile(t, repoDir, "web/utils.ts", `export function formatPrice(n: number): string {
  return String(n);
}
export class BaseWidget {}
export class PriceWidget extends BaseWidget {
  render() {
    return formatPrice(10);
  }
}
`)
	writeTestFile(t, repoDir, "web/app.ts", `import { formatPrice } from './utils';
export function renderApp() {
  return formatPrice(99);
}
`)
	writeTestFile(t, repoDir, "ml/core.py", `class BaseModel:
    pass

class Predictor(BaseModel):
    @app.route("/predict")
    def predict(self):
        return helper_score()

def helper_score():
    return 1.0
`)
	writeTestFile(t, repoDir, "native/lib.rs", `pub trait Runner {}
pub struct Engine;
impl Runner for Engine {
    pub fn start(&self) {
        boot_engine();
    }
}
pub fn boot_engine() {}
`)
	writeTestFile(t, repoDir, "jvm/App.java", `public class App extends BaseApp {
    public void execute() {
        runTask();
    }
    private void runTask() {}
}
`)
	writeTestFile(t, repoDir, "scripts/worker.rb", `class Worker < BaseWorker
  def perform
    step_one()
  end
  def step_one
    1
  end
end
`)
	writeTestFile(t, repoDir, "php/Handler.php", `<?php
class Handler extends BaseHandler {
    public function handle() {
        process_item();
    }
}
function process_item() {}
`)
	writeTestFile(t, repoDir, "native/calc.cpp", `class Calc {
public:
    int compute() {
        return add_vals();
    }
};
int add_vals() { return 1; }
`)
	writeTestFile(t, repoDir, "dotnet/Svc.cs", `public class Svc {
    public void Run() {
        DoWork();
    }
    private void DoWork() {}
}
`)
	writeTestFile(t, repoDir, "kt/Service.kt", `class KtService {
    fun launch() {
        ktHelper()
    }
    fun ktHelper() {}
}
`)
	writeTestFile(t, repoDir, "ios/App.swift", `class SwiftApp {
    func startApp() {
        swiftHelper()
    }
    func swiftHelper() {}
}
`)

	store, err := Open(ctx, filepath.Join(t.TempDir(), "multi.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	stats, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir})
	if err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}
	if stats.FilesIndexed != 12 {
		t.Fatalf("expected 12 files indexed, got %d", stats.FilesIndexed)
	}

	// TS import_binding: renderApp -> formatPrice.
	fpRecs, _, err := store.FindSymbols(ctx, SymbolQuery{Symbol: "formatPrice", Language: "typescript"})
	if err != nil || len(fpRecs) != 1 {
		t.Fatalf("expected formatPrice symbol, got %+v err=%v", fpRecs, err)
	}
	fpCallers, total, err := store.GetCallers(ctx, fpRecs[0].UID, 2, 10, 0)
	if err != nil || total < 2 {
		t.Fatalf("expected >=2 callers for formatPrice (render + renderApp), got total=%d hits=%+v err=%v", total, fpCallers, err)
	}

	// Python same_file call: predict -> helper_score.
	hsRecs, _, err := store.FindSymbols(ctx, SymbolQuery{Symbol: "helper_score", Language: "python"})
	if err != nil || len(hsRecs) != 1 {
		t.Fatalf("expected helper_score symbol, got %+v err=%v", hsRecs, err)
	}
	hsCallers, totalHS, err := store.GetCallers(ctx, hsRecs[0].UID, 2, 10, 0)
	if err != nil || totalHS != 1 || hsCallers[0].Symbol.Name != "predict" {
		t.Fatalf("expected predict to call helper_score, got total=%d hits=%+v err=%v", totalHS, hsCallers, err)
	}

	// Rust method call: start -> boot_engine.
	beRecs, _, err := store.FindSymbols(ctx, SymbolQuery{Symbol: "boot_engine", Language: "rust"})
	if err != nil || len(beRecs) != 1 {
		t.Fatalf("expected boot_engine symbol, got %+v err=%v", beRecs, err)
	}
	beCallers, totalBE, err := store.GetCallers(ctx, beRecs[0].UID, 2, 10, 0)
	if err != nil || totalBE != 1 || beCallers[0].Symbol.Name != "start" {
		t.Fatalf("expected start to call boot_engine, got total=%d hits=%+v err=%v", totalBE, beCallers, err)
	}

	// Java method call: execute -> runTask.
	rtRecs, _, err := store.FindSymbols(ctx, SymbolQuery{Symbol: "runTask", Language: "java"})
	if err != nil || len(rtRecs) != 1 {
		t.Fatalf("expected runTask symbol, got %+v err=%v", rtRecs, err)
	}
	rtCallers, totalRT, err := store.GetCallers(ctx, rtRecs[0].UID, 2, 10, 0)
	if err != nil || totalRT != 1 || rtCallers[0].Symbol.Name != "execute" {
		t.Fatalf("expected execute to call runTask, got total=%d hits=%+v err=%v", totalRT, rtCallers, err)
	}
}
