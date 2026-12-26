// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

type graphSnapshot struct {
	Files   []string
	Nodes   []string
	Edges   []string
	RawRefs []string
}

func snapshotStore(t *testing.T, s *Store) graphSnapshot {
	t.Helper()
	ctx := context.Background()
	wid := s.WorktreeID()

	queryLines := func(q string, cols int) []string {
		rows, err := s.reader.QueryContext(ctx, q, wid)
		if err != nil {
			t.Fatalf("snapshot query %q: %v", q, err)
		}
		defer func() { _ = rows.Close() }()
		var lines []string
		for rows.Next() {
			vals := make([]any, cols)
			ptrs := make([]any, cols)
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatalf("snapshot scan: %v", err)
			}
			lines = append(lines, fmt.Sprint(vals...))
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("snapshot rows err: %v", err)
		}
		sort.Strings(lines)
		return lines
	}

	return graphSnapshot{
		Files: queryLines(
			`SELECT path, content_hash, language, extractor, line_count, size_bytes FROM files WHERE worktree_id = ?`, 6,
		),
		Nodes: queryLines(
			`SELECT uid, path, name, qualified, kind, language, extractor, exported, is_test, start_line, end_line, signature, receiver, module_path, content_hash FROM nodes WHERE worktree_id = ?`, 15,
		),
		Edges: queryLines(
			`SELECT source_uid, target_uid, edge_kind, source_path, line, resolution_method FROM edges WHERE worktree_id = ?`, 6,
		),
		RawRefs: queryLines(
			`SELECT source_uid, source_path, edge_kind, target_name, qualifier, line FROM raw_refs WHERE worktree_id = ?`, 6,
		),
	}
}

func assertEquivalenceWithColdIndex(t *testing.T, repoDir string, incStore *Store) {
	t.Helper()
	ctx := context.Background()
	coldDB := filepath.Join(t.TempDir(), "cold.sqlite")
	coldStore, err := Open(ctx, coldDB)
	if err != nil {
		t.Fatalf("Open cold store: %v", err)
	}
	defer func() { _ = coldStore.Close() }()

	if _, err := coldStore.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir, Full: true}); err != nil {
		t.Fatalf("cold IndexWorktree: %v", err)
	}

	got := snapshotStore(t, incStore)
	want := snapshotStore(t, coldStore)

	if !reflect.DeepEqual(got.Files, want.Files) {
		t.Fatalf("files mismatch:\n got=%v\nwant=%v", got.Files, want.Files)
	}
	if !reflect.DeepEqual(got.Nodes, want.Nodes) {
		t.Fatalf("nodes mismatch:\n got=%v\nwant=%v", got.Nodes, want.Nodes)
	}
	if !reflect.DeepEqual(got.RawRefs, want.RawRefs) {
		t.Fatalf("raw_refs mismatch:\n got=%v\nwant=%v", got.RawRefs, want.RawRefs)
	}
	if !reflect.DeepEqual(got.Edges, want.Edges) {
		t.Fatalf("edges mismatch:\n got=%v\nwant=%v", got.Edges, want.Edges)
	}
}

func TestIncrementalEquivalenceAndCrossFileCallerPreservation(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()

	writeTestFile(t, repoDir, "pkg/callee/callee.go", `package callee

type Worker struct{}

func Compute(x int) int {
	return x + 1
}

func (w *Worker) Run() int {
	return Compute(1)
}
`)
	writeTestFile(t, repoDir, "pkg/caller/caller.go", `package caller

import "example.com/demo/pkg/callee"

func Entry() int {
	return callee.Compute(42)
}
`)

	incStore, err := Open(ctx, filepath.Join(t.TempDir(), "inc.sqlite"))
	if err != nil {
		t.Fatalf("Open inc store: %v", err)
	}
	defer func() { _ = incStore.Close() }()

	// Step 1: Initial index.
	stats1, err := incStore.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir})
	if err != nil {
		t.Fatalf("initial IndexWorktree: %v", err)
	}
	if stats1.FilesIndexed != 2 {
		t.Fatalf("expected 2 files indexed initially, got %d", stats1.FilesIndexed)
	}

	// Verify cross-file caller edge Entry -> Compute exists.
	computeRecs, _, err := incStore.FindSymbols(ctx, SymbolQuery{Symbol: "Compute"})
	if err != nil || len(computeRecs) != 1 {
		t.Fatalf("expected 1 Compute symbol, got %d (err=%v)", len(computeRecs), err)
	}
	callers, totalCallers, err := incStore.GetCallers(ctx, computeRecs[0].UID, 3, 10, 0)
	if err != nil || totalCallers != 2 {
		t.Fatalf("expected 2 callers of Compute (Entry + Run), got %d (err=%v, hits=%+v)", totalCallers, err, callers)
	}

	// Step 2: Edit ONLY callee.go (shift Compute lines & add ExtraHelper).
	// Unchanged caller.go MUST keep its cross-file CALLS edge to Compute!
	writeTestFile(t, repoDir, "pkg/callee/callee.go", `package callee

// Leading comment shifts line numbers.
// Another comment line.

type Worker struct{}

func ExtraHelper() int {
	return 7
}

func Compute(x int) int {
	return x + ExtraHelper()
}

func (w *Worker) Run() int {
	return Compute(1)
}
`)
	stats2, err := incStore.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir})
	if err != nil {
		t.Fatalf("incremental edit IndexWorktree: %v", err)
	}
	if stats2.FilesIndexed != 1 {
		t.Fatalf("expected ONLY 1 changed file parsed, got %d", stats2.FilesIndexed)
	}
	if stats2.AffectedFiles < 2 {
		t.Fatalf("expected >=2 affected caller files (callee + unchanged caller), got %d", stats2.AffectedFiles)
	}

	callersAfterEdit, totalAfterEdit, err := incStore.GetCallers(ctx, computeRecs[0].UID, 3, 10, 0)
	if err != nil || totalAfterEdit != 2 {
		t.Fatalf("cross-file caller lost after callee edit: total=%d err=%v hits=%+v", totalAfterEdit, err, callersAfterEdit)
	}
	assertEquivalenceWithColdIndex(t, repoDir, incStore)

	// Step 3: Add a new file pkg/other/other.go calling ExtraHelper.
	writeTestFile(t, repoDir, "pkg/other/other.go", `package other

import "example.com/demo/pkg/callee"

func UseExtra() int {
	return callee.ExtraHelper()
}
`)
	if _, err := incStore.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("incremental add IndexWorktree: %v", err)
	}
	assertEquivalenceWithColdIndex(t, repoDir, incStore)

	// Step 4: Rename Compute -> ComputeV2 in callee.go.
	writeTestFile(t, repoDir, "pkg/callee/callee.go", `package callee

type Worker struct{}

func ExtraHelper() int { return 7 }

func ComputeV2(x int) int { return x + ExtraHelper() }
`)
	if _, err := incStore.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("incremental rename IndexWorktree: %v", err)
	}
	assertEquivalenceWithColdIndex(t, repoDir, incStore)

	// Step 5: Delete pkg/other/other.go.
	if err := os.Remove(filepath.Join(repoDir, "pkg/other/other.go")); err != nil {
		t.Fatalf("remove other.go: %v", err)
	}
	stats5, err := incStore.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir})
	if err != nil {
		t.Fatalf("incremental delete IndexWorktree: %v", err)
	}
	if stats5.FilesDeleted != 1 {
		t.Fatalf("expected 1 deleted file, got %d", stats5.FilesDeleted)
	}
	assertEquivalenceWithColdIndex(t, repoDir, incStore)
}

func TestAmbiguousCallEmitsZeroEdgesAndADR2222ClosedSet(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()

	// Two packages export Dup() and a third file makes an unqualified / unimported call.
	writeTestFile(t, repoDir, "pkg/a/a.go", `package a
func Dup() {}
func UniqueTarget() {}
`)
	writeTestFile(t, repoDir, "pkg/b/b.go", `package b
func Dup() {}
`)
	writeTestFile(t, repoDir, "pkg/c/c.go", `package c

import "example.com/demo/pkg/a"

func CallExplicit() {
	a.Dup()
}

func CallUnique() {
	UniqueTarget()
}
`)
	// Unqualified lexical call to an ambiguous symbol across Python files.
	writeTestFile(t, repoDir, "py/one.py", "def shared_fn():\n    return 1\n")
	writeTestFile(t, repoDir, "py/two.py", "def shared_fn():\n    return 2\n")
	writeTestFile(t, repoDir, "py/caller.py", "def run_ambig():\n    return shared_fn()\n")

	store, err := Open(ctx, filepath.Join(t.TempDir(), "ambig.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}

	// Ambiguous py/caller.py -> shared_fn() MUST emit 0 CALLS edges.
	runAmbig, _, err := store.FindSymbols(ctx, SymbolQuery{Symbol: "run_ambig"})
	if err != nil || len(runAmbig) != 1 {
		t.Fatalf("find run_ambig: len=%d err=%v", len(runAmbig), err)
	}
	callees, total, err := store.GetCallees(ctx, runAmbig[0].UID, 2, 10, 0)
	if err != nil || total != 0 || len(callees) != 0 {
		t.Fatalf("ambiguous call must emit 0 edges, got total=%d hits=%+v err=%v", total, callees, err)
	}

	// Explicit import_binding a.Dup() MUST resolve unambiguously to pkg/a/a.go:function:Dup.
	callExplicit, _, err := store.FindSymbols(ctx, SymbolQuery{Symbol: "CallExplicit"})
	if err != nil || len(callExplicit) != 1 {
		t.Fatalf("find CallExplicit: len=%d err=%v", len(callExplicit), err)
	}
	explicitCallees, _, err := store.GetCallees(ctx, callExplicit[0].UID, 1, 10, 0)
	if err != nil || len(explicitCallees) != 1 {
		t.Fatalf("expected 1 callee for a.Dup(), got %+v err=%v", explicitCallees, err)
	}
	if explicitCallees[0].ResolutionMethod != ResolutionImportBinding {
		t.Fatalf("expected import_binding, got %q", explicitCallees[0].ResolutionMethod)
	}

	// Incremental ambiguity: adding another UniqueTarget() MUST drop the repo_unique_name edge!
	callUnique, _, err := store.FindSymbols(ctx, SymbolQuery{Symbol: "CallUnique"})
	if err != nil || len(callUnique) != 1 {
		t.Fatalf("find CallUnique: %v", err)
	}
	before, _, err := store.GetCallees(ctx, callUnique[0].UID, 1, 10, 0)
	if err != nil || len(before) != 1 || before[0].ResolutionMethod != ResolutionRepoUniqueName {
		t.Fatalf("expected 1 repo_unique_name callee before dup, got %+v err=%v", before, err)
	}

	writeTestFile(t, repoDir, "pkg/d/d.go", `package d
func UniqueTarget() {}
`)
	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("re-index after adding duplicate: %v", err)
	}
	after, totalAfter, err := store.GetCallees(ctx, callUnique[0].UID, 1, 10, 0)
	if err != nil || totalAfter != 0 || len(after) != 0 {
		t.Fatalf("expected 0 callees after UniqueTarget became ambiguous, got total=%d hits=%+v err=%v", totalAfter, after, err)
	}
	assertEquivalenceWithColdIndex(t, repoDir, store)

	// Verify closed ADR #2222 resolution_method set across all edges.
	allowed := map[string]struct{}{
		ResolutionSameFile:        {},
		ResolutionImportBinding:   {},
		ResolutionScopeUniqueName: {},
		ResolutionRepoUniqueName:  {},
	}
	rows, err := store.reader.QueryContext(
		ctx,
		`SELECT e.resolution_method, f.extractor
		 FROM edges e
		 JOIN files f ON f.worktree_id = e.worktree_id AND f.path = e.source_path
		 WHERE e.worktree_id = ?`,
		store.WorktreeID(),
	)
	if err != nil {
		t.Fatalf("query all edges: %v", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var method, extractor string
		if err := rows.Scan(&method, &extractor); err != nil {
			t.Fatalf("scan edge method: %v", err)
		}
		if _, ok := allowed[method]; !ok {
			t.Fatalf("emitted non-ADR-2222 resolution_method: %q", method)
		}
		if method == ResolutionScopeUniqueName && extractor != ExtractorGoAST {
			t.Fatalf("scope_unique_name is Go AST only, got extractor %q", extractor)
		}
	}
}

func TestIncrementalAddFileInExistingPackageAvoidsWholeRepoReresolve(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	root := t.TempDir()
	writeTestFile(t, root, "pkg/alpha/a.go", `package alpha
import "example.com/mod/pkg/beta"
func Alpha() { beta.Beta() }
`)
	writeTestFile(t, root, "pkg/beta/b.go", `package beta
func Beta() {}
`)
	writeTestFile(t, root, "pkg/gamma/g.go", `package gamma
import "example.com/mod/pkg/beta"
func Gamma() { beta.Beta() }
`)

	dbPath := filepath.Join(t.TempDir(), "scoped.sqlite")
	store, err := Open(ctx, dbPath, WithWorktreeRoot(root))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: root}); err != nil {
		t.Fatalf("cold index: %v", err)
	}

	writeTestFile(t, root, "pkg/beta/extra.go", `package beta
func ExtraHelper() {}
`)
	stats, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: root})
	if err != nil {
		t.Fatalf("incremental add file: %v", err)
	}
	if stats.FilesIndexed != 1 {
		t.Fatalf("FilesIndexed = %d, want 1", stats.FilesIndexed)
	}
	if stats.AffectedFiles != 1 {
		t.Fatalf("AffectedFiles = %d, want 1 (adding file in existing package must not re-resolve unrelated importers)", stats.AffectedFiles)
	}
	assertEquivalenceWithColdIndex(t, root, store)
}
