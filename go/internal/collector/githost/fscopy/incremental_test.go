// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fscopy

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	fsmanifest "github.com/eshu-hq/eshu/go/internal/collector/discovery/manifest"
)

func commitPendingManifests(t *testing.T, reposDir string, synced SyncSelection) {
	t.Helper()
	for _, m := range synced.PendingManifestByRepoPath {
		if err := fsmanifest.SaveRepoManifest(reposDir, m); err != nil {
			t.Fatalf("SaveRepoManifest(%s) error = %v", m.RepoID, err)
		}
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestSyncRepositoriesIncrementalEditAndDelete(t *testing.T) {
	t.Parallel()

	fsRoot := t.TempDir()
	reposDir := t.TempDir()
	repoSrc := filepath.Join(fsRoot, "svc")
	if err := os.MkdirAll(repoSrc, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	for _, name := range []string{"a.go", "b.go", "c.go", "d.go"} {
		if err := os.WriteFile(filepath.Join(repoSrc, name), []byte("package svc // "+name+"\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	cfg := SyncConfig{
		ReposDir:       reposDir,
		FilesystemRoot: fsRoot,
		CheckoutName:   func(id string) (string, error) { return id, nil },
	}
	first, err := SyncRepositories(context.Background(), cfg, []string{"svc"}, SyncOptions{})
	if err != nil {
		t.Fatalf("first sync error = %v", err)
	}
	if len(first.DeltaByRepoPath) != 0 {
		t.Fatalf("first sync must be full, got delta %+v", first.DeltaByRepoPath)
	}
	commitPendingManifests(t, reposDir, first)
	managedPath := CanonicalLocalPath(first.SelectedRepoPaths[0])

	// Edit a.go only -> 1-file incremental delta.
	if err := os.WriteFile(filepath.Join(repoSrc, "a.go"), []byte("package svc // edited\n"), 0o600); err != nil {
		t.Fatalf("edit a.go: %v", err)
	}
	second, err := SyncRepositories(context.Background(), cfg, []string{"svc"}, SyncOptions{})
	if err != nil {
		t.Fatalf("second sync error = %v", err)
	}
	delta := second.DeltaByRepoPath[managedPath]
	if len(delta.ChangedFileTargets) != 1 || filepath.Base(delta.ChangedFileTargets[0]) != "a.go" {
		t.Fatalf("second delta changed = %v, want [a.go]", delta.ChangedFileTargets)
	}
	if len(delta.DeletedRelativePaths) != 0 {
		t.Fatalf("second delta deleted = %v, want empty", delta.DeletedRelativePaths)
	}
	gotBody, err := os.ReadFile(filepath.Join(managedPath, "a.go"))
	if err != nil || string(gotBody) != "package svc // edited\n" {
		t.Fatalf("managed a.go = (%q, %v), want edited body", string(gotBody), err)
	}
	commitPendingManifests(t, reposDir, second)

	// Delete b.go -> delete-only incremental delta removes managed b.go.
	if err := os.Remove(filepath.Join(repoSrc, "b.go")); err != nil {
		t.Fatalf("remove b.go: %v", err)
	}
	third, err := SyncRepositories(context.Background(), cfg, []string{"svc"}, SyncOptions{})
	if err != nil {
		t.Fatalf("third sync error = %v", err)
	}
	delDelta := third.DeltaByRepoPath[managedPath]
	if len(delDelta.ChangedFileTargets) != 0 || len(delDelta.DeletedRelativePaths) != 1 || delDelta.DeletedRelativePaths[0] != "b.go" {
		t.Fatalf("third delta = %+v, want deleted [b.go]", delDelta)
	}
	if _, err := os.Stat(filepath.Join(managedPath, "b.go")); !os.IsNotExist(err) {
		t.Fatalf("managed b.go still exists: %v", err)
	}
}

func TestSyncRepositoriesCleanGitFastPathAndChainCap(t *testing.T) {
	t.Parallel()

	fsRoot := t.TempDir()
	reposDir := t.TempDir()
	repoSrc := filepath.Join(fsRoot, "gitrepo")
	if err := os.MkdirAll(repoSrc, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	runGit(t, repoSrc, "init", "-b", "main")
	for _, name := range []string{"a.go", "b.go", "c.go", "d.go"} {
		if err := os.WriteFile(filepath.Join(repoSrc, name), []byte("package p // "+name+"\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	runGit(t, repoSrc, "add", "-A")
	runGit(t, repoSrc, "commit", "-m", "base")
	baseSHA := runGit(t, repoSrc, "rev-parse", "HEAD")

	cfg := SyncConfig{
		ReposDir:       reposDir,
		FilesystemRoot: fsRoot,
		CheckoutName:   func(id string) (string, error) { return id, nil },
	}
	first, err := SyncRepositories(context.Background(), cfg, []string{"gitrepo"}, SyncOptions{})
	if err != nil {
		t.Fatalf("first sync error = %v", err)
	}
	managedPath := CanonicalLocalPath(first.SelectedRepoPaths[0])
	if first.SourceCommitSHAByRepoPath[managedPath] != baseSHA {
		t.Fatalf("first copy commit = %q, want %q", first.SourceCommitSHAByRepoPath[managedPath], baseSHA)
	}
	commitPendingManifests(t, reposDir, first)

	// Commit D1 modifying a.go.
	if err := os.WriteFile(filepath.Join(repoSrc, "a.go"), []byte("package p // d1\n"), 0o600); err != nil {
		t.Fatalf("edit a.go: %v", err)
	}
	runGit(t, repoSrc, "add", "a.go")
	runGit(t, repoSrc, "commit", "-m", "d1")
	d1SHA := runGit(t, repoSrc, "rev-parse", "HEAD")

	activeSHA := baseSHA
	activeIsDelta := false
	chainDepth := 0
	opts := SyncOptions{
		AllDiscoveredRepoIDs: []string{"gitrepo"},
		ResolveBaseline: func(context.Context, string) (BaselineState, bool, error) {
			return BaselineState{
				ActiveCommitSHA:              activeSHA,
				NewestActivatedFullCommitSHA: baseSHA,
				ActiveIsDelta:                activeIsDelta,
				ChainDepth:                   chainDepth,
				HasChainDepth:                activeIsDelta,
			}, true, nil
		},
	}

	d1Sync, err := SyncRepositories(context.Background(), cfg, []string{"gitrepo"}, opts)
	if err != nil {
		t.Fatalf("d1 sync error = %v", err)
	}
	d1Delta := d1Sync.DeltaByRepoPath[managedPath]
	if d1Delta.BaselineCommitSHA != baseSHA || d1Delta.UnionBaseCommitSHA != baseSHA {
		t.Fatalf("d1 baseline/union = (%q, %q), want (%q, %q)", d1Delta.BaselineCommitSHA, d1Delta.UnionBaseCommitSHA, baseSHA, baseSHA)
	}
	if len(d1Delta.ChangedFileTargets) != 1 || filepath.Base(d1Delta.ChangedFileTargets[0]) != "a.go" {
		t.Fatalf("d1 changed = %v, want [a.go]", d1Delta.ChangedFileTargets)
	}
	commitPendingManifests(t, reposDir, d1Sync)

	// Commit D2 modifying b.go while chain depth hits 32 -> must fall back to full.
	if err := os.WriteFile(filepath.Join(repoSrc, "b.go"), []byte("package p // d2\n"), 0o600); err != nil {
		t.Fatalf("edit b.go: %v", err)
	}
	runGit(t, repoSrc, "add", "b.go")
	runGit(t, repoSrc, "commit", "-m", "d2")
	activeSHA = d1SHA
	activeIsDelta = true
	chainDepth = maxDeltaChainDepth

	d2Sync, err := SyncRepositories(context.Background(), cfg, []string{"gitrepo"}, opts)
	if err != nil {
		t.Fatalf("d2 sync error = %v", err)
	}
	if len(d2Sync.DeltaByRepoPath) != 0 {
		t.Fatalf("expected full fallback at chain depth %d, got delta %+v", chainDepth, d2Sync.DeltaByRepoPath)
	}
}
