// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIncrementalExtractorChangeInvalidation(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()
	writeTestFile(t, repoDir, "web/app.ts", `export function greet(name: string): string {
  return "hi " + name;
}
`)

	// Set an mtime well outside racyGitWindow so the fast-path would skip
	// hashing unless extractor-change invalidation triggers a re-parse.
	oldTime := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	absPath := filepath.Join(repoDir, "web", "app.ts")
	if err := os.Chtimes(absPath, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	store, err := Open(ctx, filepath.Join(t.TempDir(), "inv.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	stats1, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir})
	if err != nil {
		t.Fatalf("initial IndexWorktree: %v", err)
	}
	if stats1.FilesIndexed != 1 {
		t.Fatalf("initial FilesIndexed = %d, want 1", stats1.FilesIndexed)
	}

	_, expectedExtractor, ok := classifySourceFile("web/app.ts")
	if !ok {
		t.Fatal("expected web/app.ts to be classified as supported")
	}
	otherExtractor := ExtractorTreeSitter
	if expectedExtractor == ExtractorTreeSitter {
		otherExtractor = ExtractorLexical
	}

	// Simulate the file having been indexed previously under the other extractor
	// with identical mtime, size, and content_hash.
	if _, err := store.writer.ExecContext(
		ctx,
		`UPDATE files SET extractor = ? WHERE worktree_id = ? AND path = ?`,
		otherExtractor, store.WorktreeID(), "web/app.ts",
	); err != nil {
		t.Fatalf("update files.extractor: %v", err)
	}
	if _, err := store.writer.ExecContext(
		ctx,
		`UPDATE nodes SET extractor = ? WHERE worktree_id = ? AND path = ?`,
		otherExtractor, store.WorktreeID(), "web/app.ts",
	); err != nil {
		t.Fatalf("update nodes.extractor: %v", err)
	}

	// Incremental IndexWorktree (Full: false) MUST detect the extractor change,
	// re-parse the unchanged file, and update both files.extractor and nodes.extractor.
	stats2, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir, Full: false})
	if err != nil {
		t.Fatalf("incremental IndexWorktree: %v", err)
	}
	if stats2.FilesIndexed != 1 {
		t.Fatalf("FilesIndexed on extractor change = %d, want 1", stats2.FilesIndexed)
	}

	var fileExt string
	if err := store.reader.QueryRowContext(
		ctx,
		`SELECT extractor FROM files WHERE worktree_id = ? AND path = ?`,
		store.WorktreeID(), "web/app.ts",
	).Scan(&fileExt); err != nil {
		t.Fatalf("query files.extractor: %v", err)
	}
	if fileExt != expectedExtractor {
		t.Fatalf("files.extractor = %q, want %q", fileExt, expectedExtractor)
	}

	syms, _, err := store.FindSymbols(ctx, SymbolQuery{Symbol: "greet"})
	if err != nil || len(syms) != 1 {
		t.Fatalf("FindSymbols(greet): len=%d err=%v", len(syms), err)
	}
	if syms[0].Extractor != expectedExtractor {
		t.Fatalf("nodes.extractor = %q, want %q", syms[0].Extractor, expectedExtractor)
	}
}

func TestCheckFreshnessCleanWorktreeWithTreeSitterDB(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()
	writeTestFile(t, repoDir, "web/app.ts", `export function render(): number { return 1; }
`)

	oldTime := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(filepath.Join(repoDir, "web", "app.ts"), oldTime, oldTime); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	store, err := Open(ctx, filepath.Join(t.TempDir(), "fresh.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}

	// Stamp the persisted DB row as tree_sitter (as if indexed by a CGO build)
	// and verify CheckFreshness reports "fresh" under both CGO_ENABLED=0 and CGO_ENABLED=1.
	for _, persistedExt := range []string{ExtractorTreeSitter, ExtractorLexical} {
		if _, err := store.writer.ExecContext(
			ctx,
			`UPDATE files SET extractor = ? WHERE worktree_id = ? AND path = ?`,
			persistedExt, store.WorktreeID(), "web/app.ts",
		); err != nil {
			t.Fatalf("stamp files.extractor=%s: %v", persistedExt, err)
		}

		// Check with old mtime (fast-path) AND recent mtime (hash-path).
		report, err := store.CheckFreshness(ctx, repoDir)
		if err != nil {
			t.Fatalf("CheckFreshness(%s, old mtime): %v", persistedExt, err)
		}
		if report.State != "fresh" || report.ChangedFiles != 0 || report.DeletedFiles != 0 {
			t.Fatalf("CheckFreshness(%s, old mtime) = %+v, want fresh with 0 changed/deleted", persistedExt, report)
		}

		// Now refresh mtime to trigger the hash comparison branch in CheckFreshness.
		now := time.Now().Truncate(time.Second)
		if err := os.Chtimes(filepath.Join(repoDir, "web", "app.ts"), now, now); err != nil {
			t.Fatalf("chtimes now: %v", err)
		}
		reportHash, err := store.CheckFreshness(ctx, repoDir)
		if err != nil {
			t.Fatalf("CheckFreshness(%s, hash path): %v", persistedExt, err)
		}
		if reportHash.State != "fresh" || reportHash.ChangedFiles != 0 || reportHash.DeletedFiles != 0 {
			t.Fatalf("CheckFreshness(%s, hash path) = %+v, want fresh with 0 changed/deleted", persistedExt, reportHash)
		}
	}

	// Also verify clean git worktree fast-path reports "fresh" with tree_sitter DB.
	gitDir := t.TempDir()
	runGitTestCmd(t, gitDir, "init")
	runGitTestCmd(t, gitDir, "config", "user.email", "test@eshu.local")
	runGitTestCmd(t, gitDir, "config", "user.name", "Eshu Test")
	writeTestFile(t, gitDir, "web/app.ts", "export function render(): number { return 1; }\n")
	runGitTestCmd(t, gitDir, "add", ".")
	runGitTestCmd(t, gitDir, "commit", "-m", "init")

	gitStore, err := Open(ctx, filepath.Join(t.TempDir(), "fresh-git.sqlite"))
	if err != nil {
		t.Fatalf("Open git store: %v", err)
	}
	defer func() { _ = gitStore.Close() }()

	if _, err := gitStore.IndexWorktree(ctx, IndexOptions{WorktreeRoot: gitDir}); err != nil {
		t.Fatalf("git IndexWorktree: %v", err)
	}
	if _, err := gitStore.writer.ExecContext(
		ctx,
		`UPDATE files SET extractor = ? WHERE worktree_id = ? AND path = ?`,
		ExtractorTreeSitter, gitStore.WorktreeID(), "web/app.ts",
	); err != nil {
		t.Fatalf("stamp git files.extractor=tree_sitter: %v", err)
	}
	gitReport, err := gitStore.CheckFreshness(ctx, gitDir)
	if err != nil {
		t.Fatalf("git CheckFreshness: %v", err)
	}
	if gitReport.State != "fresh" || gitReport.ChangedFiles != 0 || gitReport.DeletedFiles != 0 {
		t.Fatalf("git CheckFreshness = %+v, want fresh with 0 changed/deleted", gitReport)
	}
}

func TestStoreMetricsTreeSitterFilesCounter(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()
	writeTestFile(t, repoDir, "pkg/a.go", "package pkg\nfunc Alpha() {}\n")
	writeTestFile(t, repoDir, "web/b.ts", "export function beta() { return 1; }\n")
	writeTestFile(t, repoDir, "ml/c.py", "def gamma():\n    return 2\n")

	origBatch := parseBatchSize
	t.Cleanup(func() { parseBatchSize = origBatch })

	for _, batchSize := range []int{500, 1} {
		parseBatchSize = batchSize
		store, err := Open(ctx, filepath.Join(t.TempDir(), "metrics.sqlite"))
		if err != nil {
			t.Fatalf("Open(batch=%d): %v", batchSize, err)
		}

		if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
			_ = store.Close()
			t.Fatalf("IndexWorktree(batch=%d): %v", batchSize, err)
		}

		m := store.Metrics()
		_ = store.Close()

		_, tsExt, _ := classifySourceFile("web/b.ts")
		if m.GoASTFiles != 1 {
			t.Fatalf("batch=%d: GoASTFiles = %d, want 1", batchSize, m.GoASTFiles)
		}
		if tsExt == ExtractorTreeSitter {
			if m.TreeSitterFiles != 2 {
				t.Fatalf("batch=%d: TreeSitterFiles = %d, want 2", batchSize, m.TreeSitterFiles)
			}
			if m.LexicalFiles != 0 {
				t.Fatalf("batch=%d: LexicalFiles = %d, want 0 (tree_sitter files must not be counted as lexical)", batchSize, m.LexicalFiles)
			}
		} else {
			if m.TreeSitterFiles != 0 {
				t.Fatalf("batch=%d: TreeSitterFiles = %d, want 0 under !cgo", batchSize, m.TreeSitterFiles)
			}
			if m.LexicalFiles != 2 {
				t.Fatalf("batch=%d: LexicalFiles = %d, want 2 under !cgo", batchSize, m.LexicalFiles)
			}
		}
	}
}
