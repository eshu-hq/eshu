// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommitSCIPEdgesTxRejectsDeletedOrModifiedTargetTOCTOU(t *testing.T) {
	ctx := context.Background()
	repoDir, scipIdx := buildTestSCIPFixtureRepo(t)
	store, err := Open(ctx, filepath.Join(t.TempDir(), "scip-toctou.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree initial: %v", err)
	}

	wtID := testWorktreeID(store)
	validDocs, docPaths := normalizeSCIPDocuments(scipIdx.Documents)

	// Snapshot before target modification.
	snapshotHashes, nodesByPath, err := store.loadSCIPNodesForPaths(ctx, wtID, docPaths)
	if err != nil {
		t.Fatalf("loadSCIPNodesForPaths: %v", err)
	}
	coveredFiles, edges, _ := resolveSCIPDocuments(validDocs, snapshotHashes, nodesByPath)
	if len(edges) != 2 {
		t.Fatalf("resolved edges = %d, want 2", len(edges))
	}

	// Simulate concurrent edit of target file pkg/b.go between read and commit.
	writeTestFile(t, repoDir, "pkg/b.go", strings.Join([]string{
		"package pkg",
		"",
		"type Config struct { Name string }",
		"",
		"func RenamedTarget() {}",
	}, "\n")+"\n")
	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree after target edit: %v", err)
	}

	written, committedCovered, err := store.commitSCIPEdgesTx(
		ctx, wtID, coveredFiles, snapshotHashes, edges, "sha-mod", "2026-01-01T00:00:00Z", "scip-go",
	)
	if err != nil {
		t.Fatalf("commitSCIPEdgesTx after edit: %v", err)
	}
	if written != 0 {
		t.Errorf("commitSCIPEdgesTx wrote %d stale edges after target content_hash changed, want 0", written)
	}
	for _, p := range committedCovered {
		if p == "pkg/b.go" {
			t.Errorf("modified target pkg/b.go should not be in committedCovered: %v", committedCovered)
		}
	}

	// Now delete pkg/b.go and verify zero dangling edges are written either.
	if err := os.Remove(filepath.Join(repoDir, "pkg", "b.go")); err != nil {
		t.Fatalf("remove pkg/b.go: %v", err)
	}
	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree after target delete: %v", err)
	}

	writtenDel, committedDel, err := store.commitSCIPEdgesTx(
		ctx, wtID, coveredFiles, snapshotHashes, edges, "sha-del", "2026-01-01T00:00:01Z", "scip-go",
	)
	if err != nil {
		t.Fatalf("commitSCIPEdgesTx after delete: %v", err)
	}
	if writtenDel != 0 {
		t.Errorf("commitSCIPEdgesTx wrote %d dangling edges after target deleted, want 0", writtenDel)
	}
	for _, p := range committedDel {
		if p == "pkg/b.go" {
			t.Errorf("deleted target pkg/b.go should not be in committedCovered: %v", committedDel)
		}
	}
}
