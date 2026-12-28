// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/exactdeadcode"
)

func suppressedRootByName(suppressed []exactdeadcode.SuppressedSymbol, name string) (exactdeadcode.SuppressedSymbol, bool) {
	for _, s := range suppressed {
		if s.Name == name {
			return s, true
		}
	}
	return exactdeadcode.SuppressedSymbol{}, false
}

// TestIncrementalReindexPreservesGoMainRootAndDowngradesTruth reproduces #13445:
// editing a root-level package-main file and running a plain incremental
// IndexWorktree (without GoTypeCheck) must preserve the go.main_function
// symbol root so main and its callees are not falsely flagged dead, while still
// cascade-deleting file_exactness so truth honestly downgrades to derived with
// missing_compiler_coverage.
func TestIncrementalReindexPreservesGoMainRootAndDowngradesTruth(t *testing.T) {
	root := t.TempDir()
	appSrc := `package main

func main() {
	live()
}

func live() {}

func deadFunc() {}
`
	writeGoFiles(t, root, map[string]string{
		"go.mod": "module example.com/incmain\n\ngo 1.24\n",
		"app.go": appSrc,
		"app_test.go": `package main

import "testing"

func TestLive(t *testing.T) {
	live()
}
`,
	})

	store := newGoFixtureStore(t)
	indexOnly(t, store, root, IndexOptions{GoTypeCheck: true})

	before := evaluateOnly(t, store, root, exactdeadcode.Options{})
	if before.Truth.Level != exactdeadcode.TruthExact || !before.Analysis.ExactnessCertified {
		t.Fatalf("pre-edit truth = %+v certified=%t blockers=%+v, want exact",
			before.Truth, before.Analysis.ExactnessCertified, before.Analysis.ObservedBlockers)
	}
	beforeDead := deadNameSet(before.Dead)
	if !beforeDead["deadFunc"] {
		t.Errorf("pre-edit expected deadFunc in Dead, got %+v", before.Dead)
	}
	if beforeDead["main"] || beforeDead["live"] {
		t.Errorf("pre-edit main and live must not be dead, got %+v", before.Dead)
	}
	if _, ok := suppressedRootByName(before.Suppressed, "main"); !ok {
		t.Errorf("pre-edit expected main in Suppressed, got %+v", before.Suppressed)
	}

	// Edit app.go and run plain incremental index without GoTypeCheck.
	if err := os.WriteFile(filepath.Join(root, "app.go"), []byte(appSrc+"\n// edit\n"), 0o600); err != nil {
		t.Fatalf("append edit to app.go: %v", err)
	}
	indexOnly(t, store, root, IndexOptions{})

	// Critical invariant: file_exactness for the edited file must be cascade-deleted.
	if method, ok := fileExactnessMethod(t, store, "app.go"); ok {
		t.Errorf("edited app.go retained file_exactness %q after non-typechecked incremental index, want cascade delete", method)
	}

	after := evaluateOnly(t, store, root, exactdeadcode.Options{})
	if after.Truth.Level != exactdeadcode.TruthDerived || after.Analysis.ExactnessCertified {
		t.Errorf("post-edit truth = %+v certified=%t, want derived / exactness_certified=false",
			after.Truth, after.Analysis.ExactnessCertified)
	}
	if !blockerKindSet(after)[exactdeadcode.BlockerMissingCompilerCoverage] {
		t.Errorf("post-edit ObservedBlockers = %+v, want %s",
			after.Analysis.ObservedBlockers, exactdeadcode.BlockerMissingCompilerCoverage)
	}
	mainRoot, ok := suppressedRootByName(after.Suppressed, "main")
	if !ok {
		t.Errorf("post-edit expected main in Suppressed, got %+v", after.Suppressed)
	} else if mainRoot.RootKind != "go.main_function" || mainRoot.RootCategory != "language_entrypoints" {
		t.Errorf("post-edit main suppressed root = %+v, want language_entrypoints/go.main_function", mainRoot)
	}
	afterDead := deadNameSet(after.Dead)
	if !afterDead["deadFunc"] {
		t.Errorf("post-edit expected deadFunc in Dead, got %+v", after.Dead)
	}
	if afterDead["main"] || afterDead["live"] {
		t.Errorf("post-edit main and live must not be dead, got %+v", after.Dead)
	}
	if deadNameSet(after.TestOnlyConsumers)["live"] {
		t.Errorf("post-edit live must stay reachable from main rather than test_only_consumers, got %+v", after.TestOnlyConsumers)
	}
}

// TestInsertParsedFilesGoMainRootFiltering verifies that only non-test top-level
// zero-arg Go func main() declarations in package main are seeded into
// symbol_roots during plain parsing, while zero-arg func main() in non-main
// library packages, non-zero-arg main(x int), methods named main, and _test.go
// main functions are excluded.
func TestInsertParsedFilesGoMainRootFiltering(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeGoFiles(t, root, map[string]string{
		"go.mod": "module example.com/mainfilter\n\ngo 1.24\n",
		"pkg/lib/lib.go": `package lib

type runner struct{}

func (runner) main() {}

func main(x int) {}
`,
		"pkg/libmain/helper.go": `package libmain

func main() {}

func ExportedHelper() {}
`,
		"pkg/lib/lib_test.go": `package lib

func main() {}
`,
		"cmd/tool/entry.go": `package main

//go:noinline
func main() {}
`,
	})

	store := newGoFixtureStore(t)
	indexOnly(t, store, root, IndexOptions{})

	rows, err := store.reader.QueryContext(
		ctx,
		`SELECT path, root_category, root_kind, framework, detail FROM symbol_roots WHERE worktree_id = ? ORDER BY path ASC`,
		testWorktreeID(store),
	)
	if err != nil {
		t.Fatalf("query symbol_roots: %v", err)
	}
	defer func() { _ = rows.Close() }()

	type rootRow struct {
		path, category, kind, framework, detail string
	}
	var got []rootRow
	for rows.Next() {
		var r rootRow
		if err := rows.Scan(&r.path, &r.category, &r.kind, &r.framework, &r.detail); err != nil {
			t.Fatalf("scan symbol_roots: %v", err)
		}
		got = append(got, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate symbol_roots: %v", err)
	}

	want := []rootRow{
		{
			path:      "cmd/tool/entry.go",
			category:  "language_entrypoints",
			kind:      "go.main_function",
			framework: "",
			detail:    "func main()",
		},
	}
	if len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("symbol_roots = %+v, want %+v", got, want)
	}
}

// TestEvaluateDeadCodeOffsetAppliesUniformlyAcrossBuckets proves the
// compiled binary uses runtimecontract v0.3.1 (#13445): Options
// {Limit: 1, Offset: 1} must slice every result bucket (dead,
// test_only_consumers, and suppressed) from index 1 while preserving the
// pre-slice totals. Under v0.3.0 the suppressed bucket ignored Offset.
func TestEvaluateDeadCodeOffsetAppliesUniformlyAcrossBuckets(t *testing.T) {
	root := t.TempDir()
	writeGoFiles(t, root, map[string]string{
		"go.mod": "module example.com/offsetmod\n\ngo 1.24\n",
		"pkg/svc/svc.go": `package svc

func PublicA() {}

func PublicB() {}

func PublicC() {}

func testOnlyA() {}

func testOnlyB() {}

func testOnlyC() {}

func deadA() {}

func deadB() {}

func deadC() {}
`,
		"pkg/svc/svc_test.go": `package svc

import "testing"

func TestSvc(t *testing.T) {
	testOnlyA()
	testOnlyB()
	testOnlyC()
}
`,
	})

	store := newGoFixtureStore(t)
	indexOnly(t, store, root, IndexOptions{})
	analyzeOnly(t, store, root)

	base := evaluateOnly(t, store, root, exactdeadcode.Options{})
	if len(base.Dead) < 3 || len(base.TestOnlyConsumers) < 3 || len(base.Suppressed) < 3 {
		t.Fatalf("baseline buckets dead=%+v testOnly=%+v suppressed=%+v, want >=3 each",
			base.Dead, base.TestOnlyConsumers, base.Suppressed)
	}
	for _, name := range []string{"deadA", "deadB", "deadC"} {
		if !deadNameSet(base.Dead)[name] {
			t.Errorf("baseline expected %s in Dead, got %+v", name, base.Dead)
		}
	}
	for _, name := range []string{"testOnlyA", "testOnlyB", "testOnlyC"} {
		if !deadNameSet(base.TestOnlyConsumers)[name] {
			t.Errorf("baseline expected %s in TestOnlyConsumers, got %+v", name, base.TestOnlyConsumers)
		}
	}
	for _, name := range []string{"PublicA", "PublicB", "PublicC"} {
		supp, ok := suppressedRootByName(base.Suppressed, name)
		if !ok || supp.RootCategory != exactdeadcode.RootCategoryLibraryPublicAPI {
			t.Errorf("baseline expected %s suppressed as library_public_api, got %+v ok=%t", name, supp, ok)
		}
	}

	paged := evaluateOnly(t, store, root, exactdeadcode.Options{Limit: 1, Offset: 1})
	if paged.TotalDead != base.TotalDead || paged.TotalTestOnly != base.TotalTestOnly {
		t.Errorf("paged totals dead=%d testOnly=%d, want pre-slice totals dead=%d testOnly=%d",
			paged.TotalDead, paged.TotalTestOnly, base.TotalDead, base.TotalTestOnly)
	}
	if len(paged.Dead) != 1 || paged.Dead[0].UID != base.Dead[1].UID {
		t.Errorf("paged Dead = %+v, want exactly baseline Dead[1] (%+v)", paged.Dead, base.Dead[1])
	}
	if len(paged.TestOnlyConsumers) != 1 || paged.TestOnlyConsumers[0].UID != base.TestOnlyConsumers[1].UID {
		t.Errorf("paged TestOnlyConsumers = %+v, want exactly baseline TestOnlyConsumers[1] (%+v)",
			paged.TestOnlyConsumers, base.TestOnlyConsumers[1])
	}
	if len(paged.Suppressed) != 1 || paged.Suppressed[0].UID != base.Suppressed[1].UID {
		t.Errorf("paged Suppressed = %+v, want exactly baseline Suppressed[1] (%+v); "+
			"suppressed ignoring Offset means runtimecontract < v0.3.1", paged.Suppressed, base.Suppressed[1])
	}
}

// TestLoadDeadCodeSnapshotPopulatesPackageNameAndLibMainNotRoot proves
// loadDeadCodeSnapshot fills FileRecord.PackageName from each Go file's
// package clause on disk, and that a zero-arg func main() in a non-main
// package (libmain) is NOT derived as a go.main_function root by
// exactdeadcode even after every persisted symbol_roots row is cleared.
func TestLoadDeadCodeSnapshotPopulatesPackageNameAndLibMainNotRoot(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeGoFiles(t, root, map[string]string{
		"go.mod": "module example.com/pkgname\n\ngo 1.24\n",
		"app.go": `package main

func main() {
	live()
}

func live() {}
`,
		"pkg/libmain/helper.go": `package libmain

func main() {}

func ExportedHelper() {}
`,
	})

	store := newGoFixtureStore(t)
	indexOnly(t, store, root, IndexOptions{})
	wid := testWorktreeID(store)

	snap, err := store.loadDeadCodeSnapshot(ctx, wid)
	if err != nil {
		t.Fatalf("loadDeadCodeSnapshot: %v", err)
	}
	pkgByPath := make(map[string]string, len(snap.Files))
	for _, f := range snap.Files {
		pkgByPath[f.Path] = f.PackageName
	}
	if got := pkgByPath["app.go"]; got != "main" {
		t.Errorf("PackageName[app.go] = %q, want %q (files=%+v)", got, "main", snap.Files)
	}
	if got := pkgByPath["pkg/libmain/helper.go"]; got != "libmain" {
		t.Errorf("PackageName[pkg/libmain/helper.go] = %q, want %q (files=%+v)", got, "libmain", snap.Files)
	}

	// Clear every persisted root so classification derives roots purely
	// from FileRecord.PackageName + node signatures.
	if _, err := store.writer.ExecContext(ctx, `DELETE FROM symbol_roots WHERE worktree_id = ?`, wid); err != nil {
		t.Fatalf("clear symbol_roots: %v", err)
	}

	report := evaluateOnly(t, store, root, exactdeadcode.Options{})
	for _, s := range report.Suppressed {
		if s.Path == "pkg/libmain/helper.go" && s.Name == "main" {
			t.Fatalf("libmain zero-arg func main() must not be suppressed as a root, got %+v", s)
		}
	}
	libMainDead := false
	for _, c := range report.Dead {
		if c.Path == "pkg/libmain/helper.go" && c.Name == "main" {
			libMainDead = true
		}
	}
	if !libMainDead {
		t.Errorf("libmain func main() must be dead (not a go.main_function root), dead=%+v suppressed=%+v",
			report.Dead, report.Suppressed)
	}
	if supp, ok := suppressedRootByName(report.Suppressed, "ExportedHelper"); !ok ||
		supp.RootCategory != exactdeadcode.RootCategoryLibraryPublicAPI {
		t.Errorf("ExportedHelper must stay suppressed as library_public_api, got %+v ok=%t", supp, ok)
	}
	mainSupp, ok := suppressedRootByName(report.Suppressed, "main")
	if !ok || mainSupp.Path != "app.go" || mainSupp.RootKind != "go.main_function" {
		t.Errorf("app.go main must stay suppressed as go.main_function, got %+v ok=%t", mainSupp, ok)
	}

	// Staleness guard: modifying pkg/libmain/helper.go on disk without
	// re-indexing must fail the ContentHash check and leave PackageName empty
	// rather than reading post-snapshot disk state into the snapshot.
	if err := os.WriteFile(filepath.Join(root, "pkg", "libmain", "helper.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatalf("overwrite pkg/libmain/helper.go: %v", err)
	}
	staleSnap, err := store.loadDeadCodeSnapshot(ctx, wid)
	if err != nil {
		t.Fatalf("loadDeadCodeSnapshot(stale): %v", err)
	}
	for _, f := range staleSnap.Files {
		if f.Path == "pkg/libmain/helper.go" && f.PackageName != "" {
			t.Fatalf("stale pkg/libmain/helper.go PackageName = %q, want empty on ContentHash mismatch", f.PackageName)
		}
	}
}
