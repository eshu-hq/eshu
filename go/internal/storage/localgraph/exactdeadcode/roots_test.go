// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package exactdeadcode

import (
	"slices"
	"testing"
)

func TestClassifyGoRootsEntrypointsPublicAPITestsAndDedup(t *testing.T) {
	t.Parallel()

	snap := Snapshot{
		Files: []FileRecord{
			{Path: "cmd/app/main.go", Language: "go", ContentHash: "h1"},
			{Path: "pkg/lib/lib.go", Language: "go", ContentHash: "h2"},
			{Path: "internal/core/core.go", Language: "go", ContentHash: "h3"},
			{Path: "pkg/lib/lib_test.go", Language: "go", ContentHash: "h4", IsTest: true},
			{Path: "pkg/lib/gen.go", Language: "go", ContentHash: "h5", IsGenerated: true},
		},
		Nodes: []NodeRecord{
			{UID: "cmd/app/main.go:function:main", Path: "cmd/app/main.go", Name: "main", Kind: "function", Language: "go"},
			{UID: "cmd/app/main.go:function:init", Path: "cmd/app/main.go", Name: "init", Kind: "function", Language: "go"},
			{UID: "cmd/app/main.go:function:ExportedInCmd", Path: "cmd/app/main.go", Name: "ExportedInCmd", Kind: "function", Language: "go", Exported: true},
			{UID: "pkg/lib/lib.go:function:PublicAPI", Path: "pkg/lib/lib.go", Name: "PublicAPI", Kind: "function", Language: "go", Exported: true},
			{UID: "pkg/lib/lib.go:function:privateHelper", Path: "pkg/lib/lib.go", Name: "privateHelper", Kind: "function", Language: "go"},
			{UID: "pkg/lib/lib.go:method:unexportedType.Run", Path: "pkg/lib/lib.go", Name: "Run", Receiver: "unexportedType", Kind: "method", Language: "go", Exported: true},
			{UID: "pkg/lib/lib.go:function:decoratedFn", Path: "pkg/lib/lib.go", Name: "decoratedFn", Kind: "function", Language: "go", Signature: "@keep func decoratedFn()"},
			{UID: "internal/core/core.go:function:InternalExported", Path: "internal/core/core.go", Name: "InternalExported", Kind: "function", Language: "go", Exported: true},
			{UID: "pkg/lib/lib_test.go:function:TestPublicAPI", Path: "pkg/lib/lib_test.go", Name: "TestPublicAPI", Kind: "function", Language: "go", IsTest: true},
			{UID: "pkg/lib/lib_test.go:function:BenchmarkPublicAPI", Path: "pkg/lib/lib_test.go", Name: "BenchmarkPublicAPI", Kind: "function", Language: "go", IsTest: true},
			{UID: "pkg/lib/lib_test.go:function:FuzzPublicAPI", Path: "pkg/lib/lib_test.go", Name: "FuzzPublicAPI", Kind: "function", Language: "go", IsTest: true},
			{UID: "pkg/lib/lib_test.go:function:ExamplePublicAPI", Path: "pkg/lib/lib_test.go", Name: "ExamplePublicAPI", Kind: "function", Language: "go", IsTest: true},
			{UID: "pkg/lib/lib_test.go:function:TestMain", Path: "pkg/lib/lib_test.go", Name: "TestMain", Kind: "function", Language: "go", IsTest: true},
			{UID: "pkg/lib/lib_test.go:function:TestlowercaseNotRoot", Path: "pkg/lib/lib_test.go", Name: "TestlowercaseNotRoot", Kind: "function", Language: "go", IsTest: true},
			{UID: "pkg/lib/gen.go:function:GenHelper", Path: "pkg/lib/gen.go", Name: "GenHelper", Kind: "function", Language: "go", Exported: true},
		},
		Roots: []SymbolRootRecord{
			// Duplicate of derived main root to verify deduplication.
			{UID: "cmd/app/main.go:function:main", Path: "cmd/app/main.go", Category: RootCategoryLanguageEntrypoints, Kind: "go.main_function"},
		},
	}

	roots := ClassifyGoRoots(snap, Options{ExcludeDecorated: []string{"@keep"}})
	rootUIDs := make([]string, 0, len(roots))
	byUID := make(map[string]SymbolRootRecord, len(roots))
	for _, r := range roots {
		rootUIDs = append(rootUIDs, r.UID)
		byUID[r.UID] = r
	}

	// Verify main was deduplicated (appears exactly once).
	mainCount := 0
	for _, uid := range rootUIDs {
		if uid == "cmd/app/main.go:function:main" {
			mainCount++
		}
	}
	if mainCount != 1 {
		t.Fatalf("main root count = %d, want 1", mainCount)
	}

	wantRoot := map[string]string{
		"cmd/app/main.go:function:main":                   RootCategoryLanguageEntrypoints,
		"cmd/app/main.go:function:init":                   RootCategoryLanguageEntrypoints,
		"pkg/lib/lib.go:function:PublicAPI":               RootCategoryLibraryPublicAPI,
		"pkg/lib/lib.go:function:decoratedFn":             RootCategoryFrameworkCallbackRoots,
		"pkg/lib/lib_test.go:function:TestPublicAPI":      RootCategoryTestRoots,
		"pkg/lib/lib_test.go:function:BenchmarkPublicAPI": RootCategoryTestRoots,
		"pkg/lib/lib_test.go:function:FuzzPublicAPI":      RootCategoryTestRoots,
		"pkg/lib/lib_test.go:function:ExamplePublicAPI":   RootCategoryTestRoots,
		"pkg/lib/lib_test.go:function:TestMain":           RootCategoryTestRoots,
		"pkg/lib/gen.go:function:GenHelper":               RootCategoryGeneratedAndToolOwned,
	}
	for uid, wantCat := range wantRoot {
		r, ok := byUID[uid]
		if !ok {
			t.Errorf("expected root for %q (category %q)", uid, wantCat)
			continue
		}
		if r.Category != wantCat {
			t.Errorf("root %q category = %q, want %q", uid, r.Category, wantCat)
		}
	}

	notRoot := []string{
		"cmd/app/main.go:function:ExportedInCmd",
		"pkg/lib/lib.go:function:privateHelper",
		"pkg/lib/lib.go:method:unexportedType.Run",
		"internal/core/core.go:function:InternalExported",
		"pkg/lib/lib_test.go:function:TestlowercaseNotRoot",
	}
	for _, uid := range notRoot {
		if slices.Contains(rootUIDs, uid) {
			t.Errorf("symbol %q should NOT be classified as a root: %+v", uid, byUID[uid])
		}
	}

	// ClosedWorld must disable library_public_api.
	closedRoots := ClassifyGoRoots(snap, Options{ClosedWorld: true})
	for _, r := range closedRoots {
		if r.UID == "pkg/lib/lib.go:function:PublicAPI" && r.Category == RootCategoryLibraryPublicAPI {
			t.Fatalf("ClosedWorld=true must not classify %q as library_public_api", r.UID)
		}
	}
}
