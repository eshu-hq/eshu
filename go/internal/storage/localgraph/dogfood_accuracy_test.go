// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/exactdeadcode"
)

// copyDogfoodPackage copies real .go sources from srcDir into the bounded
// dogfood module, returning the number of files copied.
func copyDogfoodPackage(t *testing.T, srcDir, destDir string, includeTests bool) int {
	t.Helper()
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		t.Fatalf("read dogfood source dir %s: %v", srcDir, err)
	}
	copied := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		if !includeTests && strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(srcDir, e.Name()))
		if err != nil {
			t.Fatalf("read dogfood source %s: %v", e.Name(), err)
		}
		writeTestFile(t, destDir, e.Name(), string(data))
		copied++
	}
	if copied == 0 {
		t.Fatalf("no Go files copied from %s", srcDir)
	}
	return copied
}

// scopeHasDynamicSource independently scans copied sources for dynamic
// dispatch imports/directives that must withhold exact truth.
func scopeHasDynamicSource(t *testing.T, root, scope string) bool {
	t.Helper()
	dir := filepath.Join(root, filepath.FromSlash(scope))
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read copied scope dir %s: %v", dir, err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("read copied source %s: %v", e.Name(), err)
		}
		text := string(data)
		for _, marker := range []string{`"reflect"`, `"unsafe"`, `"plugin"`, "//go:linkname"} {
			if strings.Contains(text, marker) {
				return true
			}
		}
	}
	return false
}

// textualFalsePositives independently checks dead functions: a
// same-package call `name(` in a different file would contradict the dead
// verdict without consulting the graph under test. Exported candidates
// are checked only for closed-world reports, where the copied module is
// the whole world by construction.
func textualFalsePositives(t *testing.T, root string, dead []exactdeadcode.Candidate, includeExported bool) (checked, flagged int) {
	t.Helper()
	for _, c := range dead {
		if c.Kind != "function" || (c.Exported && !includeExported) {
			continue
		}
		checked++
		dir := filepath.Join(root, filepath.FromSlash(filepath.Dir(c.Path)))
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read candidate dir %s: %v", dir, err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
				continue
			}
			if filepath.ToSlash(filepath.Join(filepath.Dir(c.Path), e.Name())) == c.Path {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatalf("read sibling source %s: %v", e.Name(), err)
			}
			if strings.Contains(string(data), c.Name+"(") {
				flagged++
				t.Logf("dogfood potential false positive: %s (in %s) textually called from %s",
					c.Qualified, c.Path, e.Name())
				break
			}
		}
	}
	return checked, flagged
}

// TestDogfoodAccuracyAuditBounded runs IndexWorktree + AnalyzeGo +
// EvaluateDeadCode over verbatim copies of real core Eshu Go packages,
// records exact measured metrics, and asserts zero false exact promotions
// plus zero textual false-positive dead functions.
func TestDogfoodAccuracyAuditBounded(t *testing.T) {
	ctx := context.Background()
	pkgDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	goRoot := filepath.Join(pkgDir, "..", "..", "..")

	resolveCtx, cancelResolve := context.WithTimeout(ctx, 30*time.Second)
	defer cancelResolve()
	var resolveStderr bytes.Buffer
	resolveCmd := exec.CommandContext(resolveCtx, "go", "list", "-f", "{{.Dir}}", "github.com/eshu-hq/eshu-sdk/runtimecontract/exactdeadcode")
	resolveCmd.Stderr = &resolveStderr
	exactDeadCodeDirBytes, err := resolveCmd.Output()
	if err != nil {
		t.Fatalf("resolve runtimecontract/exactdeadcode source dir: %v\nstderr: %s", err, strings.TrimSpace(resolveStderr.String()))
	}
	exactDeadCodeDir := strings.TrimSpace(string(exactDeadCodeDirBytes))

	root := t.TempDir()
	writeTestFile(t, root, "go.mod", "module example.com/dogfood\n\ngo 1.24\n")
	filesCopied := 0
	filesCopied += copyDogfoodPackage(t,
		exactDeadCodeDir, filepath.Join(root, "exactdeadcode"), true)
	filesCopied += copyDogfoodPackage(t,
		filepath.Join(goRoot, "internal", "eshulocal", "hooks"), filepath.Join(root, "localhooks"), true)
	filesCopied += copyDogfoodPackage(t,
		filepath.Join(goRoot, "internal", "facts", "encode"), filepath.Join(root, "encode"), true)
	// eshulocal cannot type-check standalone (external drivers); it is the
	// fail-closed control scope and must stay derived, never exact.
	filesCopied += copyDogfoodPackage(t,
		filepath.Join(goRoot, "internal", "eshulocal"), filepath.Join(root, "eshulocal"), false)

	store := newGoFixtureStore(t)

	indexStarted := time.Now()
	indexStats, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: root})
	if err != nil {
		t.Fatalf("dogfood IndexWorktree: %v", err)
	}
	indexMS := time.Since(indexStarted).Milliseconds()

	analyzeStarted := time.Now()
	goStats, err := store.AnalyzeGo(ctx, GoAnalyzeOptions{WorktreeRoot: root, IncludeTests: true})
	if err != nil {
		t.Fatalf("dogfood AnalyzeGo: %v", err)
	}
	analyzeMS := time.Since(analyzeStarted).Milliseconds()

	t.Logf("dogfood run files_copied=%d files_scanned=%d files_indexed=%d nodes=%d edges_total=%d "+
		"covered_files=%d scip_preserved=%d edges_written=%d calls=%d references=%d implements=%d "+
		"blockers_detected=%d roots_detected=%d packages_loaded=%d packages_failed=%d module_errors=%d "+
		"index_ms=%d analyze_ms=%d",
		filesCopied, indexStats.FilesScanned, indexStats.FilesIndexed, indexStats.NodesTotal,
		indexStats.EdgesTotal, goStats.CoveredFiles, goStats.SCIPPreservedFiles, goStats.EdgesWritten,
		goStats.CallsWritten, goStats.ReferencesWritten, goStats.ImplementsWritten,
		goStats.BlockersDetected, goStats.RootsDetected, goStats.PackagesLoaded,
		goStats.PackagesFailed, len(goStats.ModuleErrors), indexMS, analyzeMS)
	if goStats.CoveredFiles == 0 || goStats.EdgesWritten == 0 {
		t.Fatalf("dogfood AnalyzeGo produced no coverage/edges: %+v", goStats)
	}

	scopes := []string{"", "exactdeadcode/", "localhooks/", "encode/", "eshulocal/"}
	falseExact := 0
	totalChecked, totalFlagged := 0, 0
	for _, scope := range scopes {
		evalStarted := time.Now()
		report, err := store.EvaluateDeadCode(ctx, DeadCodeOptions{
			WorktreeRoot: root,
			Options:      exactdeadcode.Options{ScopePrefix: scope},
		})
		evalMS := time.Since(evalStarted).Milliseconds()
		if err != nil {
			t.Fatalf("dogfood EvaluateDeadCode scope=%q: %v", scope, err)
		}
		cov := report.Analysis.Coverage
		kinds := make([]string, 0, len(blockerKindSet(report)))
		for k := range blockerKindSet(report) {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)

		checked, flagged := 0, 0
		if scope != "" {
			checked, flagged = textualFalsePositives(t, root, report.Dead, false)
			totalChecked += checked
			totalFlagged += flagged
		}
		t.Logf("dogfood scope=%q files_in_scope=%d compiler_go=%d scip=%d uncovered=%d stale=%d skipped=%d "+
			"evaluate_ms=%d truth=%s certified=%t dead=%d test_only=%d suppressed=%d truncated=%t "+
			"blockers=%d kinds=%v dead_functions_checked=%d potential_false_positives=%d",
			scope, cov.TotalFiles, cov.CompilerGoFiles, cov.SCIPFiles, cov.UncoveredFiles,
			cov.StaleCoverageFiles, cov.SkippedFiles, evalMS, report.Truth.Level,
			report.Analysis.ExactnessCertified, report.TotalDead, report.TotalTestOnly,
			len(report.Suppressed), report.Truncated, len(report.Analysis.ObservedBlockers),
			kinds, checked, flagged)

		if report.Analysis.ExactnessCertified {
			if len(report.Analysis.ObservedBlockers) != 0 || cov.UncoveredFiles != 0 ||
				cov.StaleCoverageFiles != 0 || cov.TotalFiles == 0 || report.Truncated {
				falseExact++
				t.Errorf("FALSE EXACT scope=%q blockers=%+v coverage=%+v truncated=%t",
					scope, report.Analysis.ObservedBlockers, cov, report.Truncated)
			}
			if scope != "" && scopeHasDynamicSource(t, root, scope) {
				falseExact++
				t.Errorf("FALSE EXACT scope=%q has dynamic (reflect/unsafe/plugin/linkname) sources", scope)
			}
		}
	}

	// Closed-world passes surface dead exported functions in the clean
	// scopes so the textual precision oracle checks a meaningful set.
	for _, scope := range []string{"exactdeadcode/", "localhooks/"} {
		report := evaluateOnly(t, store, root, exactdeadcode.Options{
			ScopePrefix: scope, ClosedWorld: true,
		})
		checked, flagged := textualFalsePositives(t, root, report.Dead, true)
		totalChecked += checked
		totalFlagged += flagged
		if report.Analysis.ExactnessCertified && len(report.Analysis.ObservedBlockers) != 0 {
			falseExact++
		}
		t.Logf("dogfood closed_world scope=%q truth=%s dead=%d test_only=%d "+
			"dead_functions_checked=%d potential_false_positives=%d",
			scope, report.Truth.Level, report.TotalDead, report.TotalTestOnly, checked, flagged)
	}

	// Control scopes: encode imports reflect, eshulocal cannot type-check
	// standalone; both must stay derived with observed blockers.
	for _, scope := range []string{"encode/", "eshulocal/"} {
		report := evaluateOnly(t, store, root, exactdeadcode.Options{ScopePrefix: scope})
		if report.Truth.Level != exactdeadcode.TruthDerived || report.Analysis.ExactnessCertified {
			t.Errorf("control scope %q truth=%s certified=%t, want derived",
				scope, report.Truth.Level, report.Analysis.ExactnessCertified)
		}
		if len(report.Analysis.ObservedBlockers) == 0 {
			t.Errorf("control scope %q has no observed blockers", scope)
		}
	}
	if !scopeHasDynamicSource(t, root, "encode/") {
		t.Fatal("encode control scope lost its reflect usage; audit premise broken")
	}

	precision := 1.0
	if totalChecked > 0 {
		precision = 1.0 - float64(totalFlagged)/float64(totalChecked)
	}
	t.Logf("dogfood summary false_exact_promotions=%d dead_functions_checked=%d "+
		"potential_false_positives=%d textual_precision=%.4f wall_clock_ms index=%d analyze=%d",
		falseExact, totalChecked, totalFlagged, precision, indexMS, analyzeMS)
	if falseExact != 0 {
		t.Fatalf("dogfood recorded %d false exact promotions, want 0", falseExact)
	}
	if totalFlagged != 0 {
		t.Fatalf("dogfood recorded %d potential false-positive dead functions, want 0", totalFlagged)
	}
	if totalChecked == 0 {
		t.Fatal("dogfood checked zero dead functions; audit did not exercise dead-code output")
	}
}

// TestAnalyzeGoScaledMultiPackageBudget provides scaled-performance proof for
// whole-worktree IndexWorktree + AnalyzeGo + EvaluateDeadCode on a generated
// 50-package / 251-file Go module (cross-package calls, interface dispatch,
// generics, and 50 known dead unexported functions) with explicit wall-time
// and heap budgets.
func TestAnalyzeGoScaledMultiPackageBudget(t *testing.T) {
	const (
		numPackages          = 50
		filesPerPackage      = 5
		indexBudgetMS        = 5000
		analyzeBudgetMS      = 15000
		evaluateBudgetMS     = 1000
		heapAllocBudgetMiB   = 512.0
		expectedDeadFuncs    = numPackages
		expectedIndexedFiles = 1 + numPackages*filesPerPackage
	)

	root := t.TempDir()
	files := make(map[string]string, expectedIndexedFiles+1)
	files["go.mod"] = "module example.com/scaledbench\n\ngo 1.24\n"

	var mainImports strings.Builder
	var mainBody strings.Builder
	for i := 0; i < numPackages; i++ {
		pkg := fmt.Sprintf("pkg%02d", i)
		fmt.Fprintf(&mainImports, "\t\"example.com/scaledbench/internal/%s\"\n", pkg)
		fmt.Fprintf(&mainBody, "\t_ = %s.Entry(%d)\n", pkg, i)

		files[fmt.Sprintf("internal/%s/entry.go", pkg)] = fmt.Sprintf(`package %s

type Runner interface {
	Run(v int) int
}

func Entry(v int) int {
	var r Runner = &impl{}
	return r.Run(transform(v))
}
`, pkg)
		files[fmt.Sprintf("internal/%s/impl.go", pkg)] = fmt.Sprintf(`package %s

type impl struct{}

func (i *impl) Run(v int) int {
	return helperA(v) + helperB(v)
}
`, pkg)
		files[fmt.Sprintf("internal/%s/generic.go", pkg)] = fmt.Sprintf(`package %s

func identity[T any](v T) T {
	return v
}

func transform(v int) int {
	return identity(v) + 1
}
`, pkg)
		files[fmt.Sprintf("internal/%s/helpers.go", pkg)] = fmt.Sprintf(`package %s

func helperA(v int) int { return v * 2 }
func helperB(v int) int { return v + 3 }
`, pkg)
		files[fmt.Sprintf("internal/%s/dead.go", pkg)] = fmt.Sprintf(`package %s

func deadUnexported%02d(v int) int {
	return v - 1
}
`, pkg, i)
	}
	files["cmd/app/main.go"] = fmt.Sprintf("package main\n\nimport (\n%s)\n\nfunc main() {\n%s}\n",
		mainImports.String(), mainBody.String())

	writeGoFiles(t, root, files)
	store := newGoFixtureStore(t)

	runtime.GC()
	var memBefore runtime.MemStats
	runtime.ReadMemStats(&memBefore)

	indexStart := time.Now()
	idxStats := indexOnly(t, store, root, IndexOptions{})
	indexMS := time.Since(indexStart).Milliseconds()

	analyzeStart := time.Now()
	goStats := analyzeOnly(t, store, root)
	analyzeMS := time.Since(analyzeStart).Milliseconds()

	evalStart := time.Now()
	report := evaluateOnly(t, store, root, exactdeadcode.Options{Limit: 200})
	evalMS := time.Since(evalStart).Milliseconds()

	var memAfter runtime.MemStats
	runtime.ReadMemStats(&memAfter)
	totalAllocMiB := float64(memAfter.TotalAlloc-memBefore.TotalAlloc) / (1024 * 1024)
	heapAllocMiB := float64(memAfter.HeapAlloc) / (1024 * 1024)

	t.Logf("scaled-perf packages=%d files=%d nodes=%d covered=%d compiler_go_edges=%d "+
		"calls=%d refs=%d implements=%d truth=%s certified=%t dead=%d "+
		"index_ms=%d analyze_ms=%d evaluate_ms=%d heap_alloc_mib=%.1f total_alloc_mib=%.1f",
		numPackages+1, idxStats.FilesIndexed, idxStats.NodesTotal, goStats.CoveredFiles,
		goStats.EdgesWritten, goStats.CallsWritten, goStats.ReferencesWritten, goStats.ImplementsWritten,
		report.Truth.Level, report.Analysis.ExactnessCertified, report.TotalDead,
		indexMS, analyzeMS, evalMS, heapAllocMiB, totalAllocMiB)

	if idxStats.FilesIndexed != expectedIndexedFiles {
		t.Fatalf("FilesIndexed = %d, want %d", idxStats.FilesIndexed, expectedIndexedFiles)
	}
	if goStats.CoveredFiles != expectedIndexedFiles {
		t.Fatalf("CoveredFiles = %d, want %d", goStats.CoveredFiles, expectedIndexedFiles)
	}
	if report.Truth.Level != exactdeadcode.TruthExact || !report.Analysis.ExactnessCertified {
		t.Fatalf("scaled truth = %+v certified=%t blockers=%+v, want exact",
			report.Truth, report.Analysis.ExactnessCertified, report.Analysis.ObservedBlockers)
	}
	if report.TotalDead != expectedDeadFuncs || len(report.Dead) != expectedDeadFuncs {
		t.Fatalf("scaled dead count = total=%d len=%d, want %d", report.TotalDead, len(report.Dead), expectedDeadFuncs)
	}
	if indexMS > indexBudgetMS {
		t.Errorf("index_ms = %d exceeds budget %d", indexMS, indexBudgetMS)
	}
	if analyzeMS > analyzeBudgetMS {
		t.Errorf("analyze_ms = %d exceeds budget %d", analyzeMS, analyzeBudgetMS)
	}
	if evalMS > evaluateBudgetMS {
		t.Errorf("evaluate_ms = %d exceeds budget %d", evalMS, evaluateBudgetMS)
	}
	if heapAllocMiB > heapAllocBudgetMiB {
		t.Errorf("heap_alloc_mib = %.1f exceeds budget %.1f", heapAllocMiB, heapAllocBudgetMiB)
	}
}
