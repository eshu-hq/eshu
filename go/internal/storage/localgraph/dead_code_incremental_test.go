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
