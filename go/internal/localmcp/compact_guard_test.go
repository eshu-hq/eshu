// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localmcp_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/apicontract/resultshape"
	"github.com/eshu-hq/eshu/go/internal/localgraphquery"
	"github.com/eshu-hq/eshu/go/internal/localmcp"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

// TestHermeticCompactBudgetAndIncrementalGuard runs unconditionally in default
// CI (no ESHU_DOGFOOD_BENCH env gate) on a deterministic 60-file multi-package
// Go repository to guard:
//  1. 1-file incremental re-index converges to the exact same graph counts as a
//     fresh full rebuild.
//  2. get_repo_map stays strictly <= 6,000 bytes under shape=structured and
//     smaller than shape=dual.
//  3. detect_changes attributes the edited symbol, upstream callers, and
//     affected test within the 64 KiB MCP response byte budget.
func TestHermeticCompactBudgetAndIncrementalGuard(t *testing.T) {
	t.Parallel()

	repoDir := t.TempDir()
	runGit(t, repoDir, "init")
	runGit(t, repoDir, "config", "user.email", "test@eshu.local")
	runGit(t, repoDir, "config", "user.name", "Eshu Test")

	if err := os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte("module example.com/guard\n\ngo 1.26\n"), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}

	// Build 12 packages * 5 files = 60 Go source files with cross-package calls.
	for p := range 12 {
		pkgName := fmt.Sprintf("pkg%02d", p)
		pkgDir := filepath.Join(repoDir, "internal", pkgName)
		if err := os.MkdirAll(pkgDir, 0o755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", pkgDir, err)
		}
		for f := range 5 {
			var body string
			if p == 0 && f == 0 {
				body = "package pkg00\n\nfunc CoreAnchor(v int) int {\n\treturn v + 1\n}\n"
			} else if f == 0 {
				body = fmt.Sprintf(
					"package %s\n\nimport \"example.com/guard/internal/pkg00\"\n\nfunc Entry%02d(v int) int {\n\treturn pkg00.CoreAnchor(v)\n}\n",
					pkgName, p,
				)
			} else if f == 4 {
				body = fmt.Sprintf(
					"package %s\n\nimport \"testing\"\n\nfunc TestEntry%02d(t *testing.T) {\n\t_ = Entry%02d(1)\n}\n",
					pkgName, p, p,
				)
			} else {
				body = fmt.Sprintf(
					"package %s\n\nfunc Helper%02d_%d(v int) int {\n\treturn Entry%02d(v + %d)\n}\n",
					pkgName, p, f, p, f,
				)
			}
			fileName := fmt.Sprintf("file_%d.go", f)
			if f == 4 {
				fileName = "entry_test.go"
			}
			if err := os.WriteFile(filepath.Join(pkgDir, fileName), []byte(body), 0o600); err != nil {
				t.Fatalf("write %s/%s: %v", pkgName, fileName, err)
			}
		}
	}
	runGit(t, repoDir, "add", ".")
	runGit(t, repoDir, "commit", "-m", "seed 60-file guard repo")

	ctx := context.Background()
	incDB := filepath.Join(t.TempDir(), "inc.sqlite")
	store, err := localgraph.Open(ctx, incDB, localgraph.WithWorktreeIdentity(localgraph.WorktreeIdentity{WorktreeRoot: repoDir}))
	if err != nil {
		t.Fatalf("Open(inc): %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	coldStats, err := store.IndexWorktree(ctx, localgraph.IndexOptions{WorktreeRoot: repoDir})
	if err != nil {
		t.Fatalf("cold IndexWorktree: %v", err)
	}
	if coldStats.FilesIndexed != 60 {
		t.Fatalf("cold FilesIndexed = %d, want 60", coldStats.FilesIndexed)
	}

	// Edit one central symbol file to trigger an incremental rebuild + git diff.
	editedAnchor := "package pkg00\n\nfunc CoreAnchor(v int) int {\n\treturn v * 2\n}\n"
	if err := os.WriteFile(filepath.Join(repoDir, "internal", "pkg00", "file_0.go"), []byte(editedAnchor), 0o600); err != nil {
		t.Fatalf("edit CoreAnchor: %v", err)
	}
	incStats, err := store.IndexWorktree(ctx, localgraph.IndexOptions{WorktreeRoot: repoDir})
	if err != nil {
		t.Fatalf("incremental IndexWorktree: %v", err)
	}
	if incStats.FilesIndexed != 1 {
		t.Fatalf("incremental FilesIndexed = %d, want 1", incStats.FilesIndexed)
	}

	// Compare incremental store counts against a fresh cold build on the edited tree.
	freshDB := filepath.Join(t.TempDir(), "fresh.sqlite")
	freshStore, err := localgraph.Open(ctx, freshDB, localgraph.WithWorktreeIdentity(localgraph.WorktreeIdentity{WorktreeRoot: repoDir}))
	if err != nil {
		t.Fatalf("Open(fresh): %v", err)
	}
	t.Cleanup(func() { _ = freshStore.Close() })
	freshStats, err := freshStore.IndexWorktree(ctx, localgraph.IndexOptions{WorktreeRoot: repoDir, Full: true})
	if err != nil {
		t.Fatalf("fresh full IndexWorktree: %v", err)
	}
	if incStats.NodesTotal != freshStats.NodesTotal || incStats.EdgesTotal != freshStats.EdgesTotal {
		t.Fatalf("incremental/full mismatch: inc=(%d nodes, %d edges) vs full=(%d nodes, %d edges)",
			incStats.NodesTotal, incStats.EdgesTotal, freshStats.NodesTotal, freshStats.EdgesTotal)
	}

	svc := localgraphquery.NewService(
		store,
		localgraphquery.WithWorktreeRoot(repoDir),
		localgraphquery.WithGoASTExactProven(true),
	)
	structuredSrv := localmcp.NewServer(svc, localmcp.WithShape(resultshape.Structured), localmcp.WithCompact(true))
	dualSrv := localmcp.NewServer(svc, localmcp.WithShape(resultshape.Dual), localmcp.WithCompact(true))

	mapStructured := sendStdioBatch(t, structuredSrv, []map[string]any{
		{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "get_repo_map", "arguments": map[string]any{}}},
	})
	mapDual := sendStdioBatch(t, dualSrv, []map[string]any{
		{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "get_repo_map", "arguments": map[string]any{}}},
	})
	if len(mapStructured[0].Result) > 6000 {
		t.Fatalf("get_repo_map structured result = %d bytes, want <= 6000", len(mapStructured[0].Result))
	}
	if len(mapStructured[0].Result) >= len(mapDual[0].Result) {
		t.Fatalf("structured (%d bytes) should be smaller than dual (%d bytes)",
			len(mapStructured[0].Result), len(mapDual[0].Result))
	}

	dcReplies := sendStdioBatch(t, structuredSrv, []map[string]any{
		{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": "detect_changes", "arguments": map[string]any{}}},
	})
	if len(dcReplies[0].Result) > localmcp.DefaultResponseByteBudget {
		t.Fatalf("detect_changes result = %d bytes, exceeds 64 KiB cap", len(dcReplies[0].Result))
	}
	var dc struct {
		StructuredContent struct {
			Data localgraphquery.DetectChangesData `json:"data"`
		} `json:"structuredContent"`
	}
	if err := json.Unmarshal(dcReplies[0].Result, &dc); err != nil {
		t.Fatalf("unmarshal detect_changes: %v", err)
	}
	if dc.StructuredContent.Data.Summary.ChangedSymbolsCount < 1 ||
		dc.StructuredContent.Data.Summary.TotalCallersCount < 1 ||
		dc.StructuredContent.Data.Summary.AffectedTestsCount < 1 {
		t.Fatalf("detect_changes missed blast radius: %+v", dc.StructuredContent.Data.Summary)
	}
}
