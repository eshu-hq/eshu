// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"path/filepath"
	"testing"
)

func TestDefaultPathsLiveUnderTheWorktreeGitDirPerBranch(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)

	paths, err := DefaultPaths(f.root)
	if err != nil {
		t.Fatalf("DefaultPaths: %v", err)
	}
	wantDir := filepath.Join(f.root, ".git", "eshu-review", "feat", "example")
	if paths.Dir != wantDir {
		t.Fatalf("Dir = %q, want %q", paths.Dir, wantDir)
	}
	for name, got := range map[string]string{
		"receipt.json": paths.Receipt,
		"claims.md":    paths.Claims,
		"packet.txt":   paths.Packet,
		"verdict.md":   paths.Verdict,
	} {
		if want := filepath.Join(wantDir, name); got != want {
			t.Fatalf("%s path = %q, want %q", name, got, want)
		}
	}
}

func TestDefaultPathsUseTheLinkedWorktreeOwnGitDir(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	f.git(t, "checkout", "-q", "main")
	linked := filepath.Join(filepath.Dir(f.root), "linked")
	f.git(t, "worktree", "add", "-q", "-b", "feat/linked", linked)

	paths, err := DefaultPaths(linked)
	if err != nil {
		t.Fatalf("DefaultPaths: %v", err)
	}
	gitDir := gitIn(t, linked, "rev-parse", "--path-format=absolute", "--absolute-git-dir")
	if want := filepath.Join(gitDir, "eshu-review", "feat", "linked"); paths.Dir != want {
		t.Fatalf("Dir = %q, want %q (the linked worktree's own git dir)", paths.Dir, want)
	}
}

func TestDefaultPathsRejectDetachedHead(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	f.git(t, "checkout", "-q", "--detach")

	if _, err := DefaultPaths(f.root); err == nil {
		t.Fatal("DefaultPaths on a detached HEAD must fail: there is no branch directory")
	}
}
