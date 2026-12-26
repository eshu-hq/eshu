// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/fsmanifest"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

func TestFilesystemDeltaSingleFileEditPreservesUnchangedManagedFiles(t *testing.T) {
	t.Parallel()

	fsRoot := t.TempDir()
	reposDir := t.TempDir()
	repoDir := filepath.Join(fsRoot, "eshu-hq", "service-a")
	for _, rel := range []string{"a.go", "b.go", "c.go", "nested/d.go"} {
		writeSelectionTestFile(t, filepath.Join(repoDir, filepath.FromSlash(rel)), "package p\n// "+rel+"\n")
	}
	// Plant a legacy fixture manifest to verify migration removes it.
	legacyManifest := filepath.Join(reposDir, fsmanifest.LegacyFixtureManifestName)
	writeSelectionTestFile(t, legacyManifest, "old-hash")

	selector := NativeRepositorySelector{
		Config: RepoSyncConfig{
			ReposDir:       reposDir,
			SourceMode:     "filesystem",
			FilesystemRoot: fsRoot,
			RepoLimit:      4000,
			GitAuthMethod:  "none",
		},
	}

	// Cycle 1: initial full sync.
	first, err := selector.SelectRepositories(context.Background())
	if err != nil {
		t.Fatalf("cycle 1 SelectRepositories() error = %v", err)
	}
	if len(first.Repositories) != 1 || first.Repositories[0].Delta {
		t.Fatalf("cycle 1 = %+v, want 1 full repository", first.Repositories)
	}
	if _, err := os.Stat(legacyManifest); !os.IsNotExist(err) {
		t.Fatalf("legacy fixture manifest still present after v2 migration: err=%v", err)
	}
	managedRepo := first.Repositories[0].RepoPath
	unchangedTarget := filepath.Join(managedRepo, "b.go")
	unchangedBefore, err := os.Stat(unchangedTarget)
	if err != nil {
		t.Fatalf("stat unchanged managed file: %v", err)
	}

	// Cycle 2: unchanged poll returns empty batch.
	second, err := selector.SelectRepositories(context.Background())
	if err != nil {
		t.Fatalf("cycle 2 SelectRepositories() error = %v", err)
	}
	if len(second.Repositories) != 0 {
		t.Fatalf("cycle 2 returned %d repos, want 0 on unchanged poll", len(second.Repositories))
	}

	// Cycle 3: touch mtime on a.go without changing bytes -> omitted from batch.
	later := time.Now().Add(3 * time.Second)
	if err := os.Chtimes(filepath.Join(repoDir, "a.go"), later, later); err != nil {
		t.Fatal(err)
	}
	third, err := selector.SelectRepositories(context.Background())
	if err != nil {
		t.Fatalf("cycle 3 SelectRepositories() error = %v", err)
	}
	if len(third.Repositories) != 0 {
		t.Fatalf("cycle 3 returned %d repos, want 0 on mtime-only touch", len(third.Repositories))
	}

	// Cycle 4: modify 1 file -> incremental delta targeting only a.go; b.go untouched.
	writeSelectionTestFile(t, filepath.Join(repoDir, "a.go"), "package p\n// a.go v2\n")
	fourth, err := selector.SelectRepositories(context.Background())
	if err != nil {
		t.Fatalf("cycle 4 SelectRepositories() error = %v", err)
	}
	if len(fourth.Repositories) != 1 {
		t.Fatalf("cycle 4 len(Repositories) = %d, want 1", len(fourth.Repositories))
	}
	repo := fourth.Repositories[0]
	if !repo.Delta {
		t.Fatal("cycle 4 Delta = false, want true for 1-file edit")
	}
	wantTarget := filepath.Join(managedRepo, "a.go")
	if !slices.Equal(repo.FileTargets, []string{wantTarget}) {
		t.Fatalf("cycle 4 FileTargets = %v, want [%s]", repo.FileTargets, wantTarget)
	}
	if len(repo.DeletedRelativePaths) != 0 {
		t.Fatalf("cycle 4 DeletedRelativePaths = %v, want empty", repo.DeletedRelativePaths)
	}
	unchangedAfter, err := os.Stat(unchangedTarget)
	if err != nil {
		t.Fatalf("stat unchanged managed file after delta: %v", err)
	}
	if !os.SameFile(unchangedBefore, unchangedAfter) {
		t.Fatal("unchanged managed file was replaced/wiped during incremental delta sync")
	}

	// Cycle 5: delete nested/d.go -> deleted tombstone + emptied parent dir pruned.
	if err := os.Remove(filepath.Join(repoDir, "nested", "d.go")); err != nil {
		t.Fatal(err)
	}
	fifth, err := selector.SelectRepositories(context.Background())
	if err != nil {
		t.Fatalf("cycle 5 SelectRepositories() error = %v", err)
	}
	if len(fifth.Repositories) != 1 || !fifth.Repositories[0].Delta {
		t.Fatalf("cycle 5 = %+v, want 1 delta repo", fifth.Repositories)
	}
	if !slices.Equal(fifth.Repositories[0].DeletedRelativePaths, []string{"nested/d.go"}) {
		t.Fatalf("cycle 5 DeletedRelativePaths = %v, want [nested/d.go]", fifth.Repositories[0].DeletedRelativePaths)
	}
	if _, err := os.Stat(filepath.Join(managedRepo, "nested")); !os.IsNotExist(err) {
		t.Fatalf("emptied managed parent dir nested/ not pruned: err=%v", err)
	}
	if _, err := os.Stat(managedRepo); err != nil {
		t.Fatalf("managed repo root disappeared: %v", err)
	}

	// Cycle 6: ignore rules change -> falls back to full sync (Delta == false).
	writeSelectionTestFile(t, filepath.Join(repoDir, ".eshuignore"), "ignored.tmp\n")
	sixth, err := selector.SelectRepositories(context.Background())
	if err != nil {
		t.Fatalf("cycle 6 SelectRepositories() error = %v", err)
	}
	if len(sixth.Repositories) != 1 || sixth.Repositories[0].Delta {
		t.Fatalf("cycle 6 = %+v, want 1 full repo after ignore change", sixth.Repositories)
	}

	// Cycle 7: ForceReindex -> full sync with Reconcile=true.
	selector.Config.ForceReindex = true
	seventh, err := selector.SelectRepositories(context.Background())
	if err != nil {
		t.Fatalf("cycle 7 SelectRepositories() error = %v", err)
	}
	if len(seventh.Repositories) != 1 || seventh.Repositories[0].Delta || !seventh.Repositories[0].Reconcile {
		t.Fatalf("cycle 7 = %+v, want 1 full reconcile repo on ForceReindex", seventh.Repositories)
	}
}

func TestFilesystemDeltaCleanGitFastPathAndFencedBaseline(t *testing.T) {
	t.Parallel()

	sourcePath := t.TempDir()
	reposDir := t.TempDir()
	mustInitGitRepo(t, sourcePath)
	for _, rel := range []string{"a.go", "b.go", "c.go", "d.go"} {
		writeSelectionTestFile(t, filepath.Join(sourcePath, rel), "package p\n// "+rel+" v1\n")
	}
	runGit(t, sourcePath, "add", "-A")
	runGit(t, sourcePath, "commit", "-qm", "c1")
	c1 := runGit(t, sourcePath, "rev-parse", "HEAD")

	resolver := &stubBaselineResolver{}
	selector := NativeRepositorySelector{
		Config: RepoSyncConfig{
			ReposDir:       reposDir,
			SourceMode:     "filesystem",
			FilesystemRoot: sourcePath,
			RepoLimit:      4000,
			GitAuthMethod:  "none",
		},
		BaselineResolver: resolver,
	}

	first, err := selector.SelectRepositories(context.Background())
	if err != nil {
		t.Fatalf("first SelectRepositories() error = %v", err)
	}
	if len(first.Repositories) != 1 || first.Repositories[0].Delta {
		t.Fatalf("first = %+v, want 1 full repo", first.Repositories)
	}
	if first.Repositories[0].SourceCommitSHA != c1 {
		t.Fatalf("first SourceCommitSHA = %q, want %q", first.Repositories[0].SourceCommitSHA, c1)
	}
	managedRepo := first.Repositories[0].RepoPath

	// Record c1 active in Postgres baseline; clean unchanged re-poll -> zero repos selected.
	base := scope.DeltaSyncBaseline{ActiveCommitSHA: c1, NewestActivatedFullCommitSHA: c1}
	resolver.baseline = &base
	unchanged, err := selector.SelectRepositories(context.Background())
	if err != nil {
		t.Fatalf("unchanged SelectRepositories() error = %v", err)
	}
	if len(unchanged.Repositories) != 0 {
		t.Fatalf("unchanged len = %d, want 0", len(unchanged.Repositories))
	}

	// Advance clean HEAD to c2 modifying a.go; baseline remains at c1.
	writeSelectionTestFile(t, filepath.Join(sourcePath, "a.go"), "package p\n// a.go v2\n")
	runGit(t, sourcePath, "add", "-A")
	runGit(t, sourcePath, "commit", "-qm", "c2")
	c2 := runGit(t, sourcePath, "rev-parse", "HEAD")

	second, err := selector.SelectRepositories(context.Background())
	if err != nil {
		t.Fatalf("second SelectRepositories() error = %v", err)
	}
	if len(second.Repositories) != 1 {
		t.Fatalf("second len = %d, want 1", len(second.Repositories))
	}
	got := second.Repositories[0]
	if !got.Delta {
		t.Fatal("second Delta = false, want true")
	}
	if got.SourceCommitSHA != c2 {
		t.Fatalf("second SourceCommitSHA = %q, want %q", got.SourceCommitSHA, c2)
	}
	if got.DeltaBaselineCommitSHA != c1 || got.DeltaUnionBaseCommitSHA != c1 {
		t.Fatalf("fenced commits = (%q, %q), want (%q, %q)", got.DeltaBaselineCommitSHA, got.DeltaUnionBaseCommitSHA, c1, c1)
	}
	if want := []string{filepath.Join(managedRepo, "a.go")}; !slices.Equal(got.FileTargets, want) {
		t.Fatalf("second FileTargets = %v, want %v", got.FileTargets, want)
	}
}

func TestFilesystemDeltaDirectModeSingleFileEdit(t *testing.T) {
	t.Parallel()

	sourcePath := t.TempDir()
	reposDir := t.TempDir()
	for _, rel := range []string{"a.go", "b.go", "c.go", "d.go"} {
		writeSelectionTestFile(t, filepath.Join(sourcePath, rel), "package p\n// "+rel+"\n")
	}
	selector := NativeRepositorySelector{
		Config: RepoSyncConfig{
			ReposDir:         reposDir,
			SourceMode:       "filesystem",
			FilesystemRoot:   sourcePath,
			FilesystemDirect: true,
			RepoLimit:        4000,
			GitAuthMethod:    "none",
		},
	}

	first, err := selector.SelectRepositories(context.Background())
	if err != nil || len(first.Repositories) != 1 || first.Repositories[0].Delta {
		t.Fatalf("first = (%+v, %v), want 1 full repo", first.Repositories, err)
	}
	writeSelectionTestFile(t, filepath.Join(sourcePath, "b.go"), "package p\n// b.go v2\n")
	second, err := selector.SelectRepositories(context.Background())
	if err != nil || len(second.Repositories) != 1 {
		t.Fatalf("second = (%+v, %v), want 1 delta repo", second.Repositories, err)
	}
	if !second.Repositories[0].Delta {
		t.Fatal("direct-mode 1-file edit Delta = false, want true")
	}
	wantTarget := filepath.Join(first.Repositories[0].RepoPath, "b.go")
	if !slices.Equal(second.Repositories[0].FileTargets, []string{wantTarget}) {
		t.Fatalf("direct-mode FileTargets = %v, want [%s]", second.Repositories[0].FileTargets, wantTarget)
	}
}

func TestFilesystemDeltaCleanGitMidCopyMutationClearsSourceCommitSHA(t *testing.T) {
	sourcePath := t.TempDir()
	reposDir := t.TempDir()
	mustInitGitRepo(t, sourcePath)
	for _, rel := range []string{"a.go", "b.go", "c.go", "d.go"} {
		writeSelectionTestFile(t, filepath.Join(sourcePath, rel), "package p\n// "+rel+" v1\n")
	}
	runGit(t, sourcePath, "add", "-A")
	runGit(t, sourcePath, "commit", "-qm", "c1")
	c1 := runGit(t, sourcePath, "rev-parse", "HEAD")

	resolver := &stubBaselineResolver{}
	selector := NativeRepositorySelector{
		Config: RepoSyncConfig{
			ReposDir:       reposDir,
			SourceMode:     "filesystem",
			FilesystemRoot: sourcePath,
			RepoLimit:      4000,
			GitAuthMethod:  "none",
		},
		BaselineResolver: resolver,
	}
	if _, err := selector.SelectRepositories(context.Background()); err != nil {
		t.Fatalf("first SelectRepositories() error = %v", err)
	}

	writeSelectionTestFile(t, filepath.Join(sourcePath, "a.go"), "package p\n// a.go v2\n")
	runGit(t, sourcePath, "add", "-A")
	runGit(t, sourcePath, "commit", "-qm", "c2")
	c2 := runGit(t, sourcePath, "rev-parse", "HEAD")
	base := scope.DeltaSyncBaseline{ActiveCommitSHA: c1, NewestActivatedFullCommitSHA: c1}
	resolver.baseline = &base

	// Simulate mid-copy mutation: first clean check returns c2, post-copy check returns "" (dirty).
	originalClean := gitCleanWorktreeCommitSHAFn
	calls := 0
	gitCleanWorktreeCommitSHAFn = func(ctx context.Context, path string) string {
		calls++
		if calls == 1 {
			return c2
		}
		return ""
	}
	t.Cleanup(func() { gitCleanWorktreeCommitSHAFn = originalClean })

	second, err := selector.SelectRepositories(context.Background())
	if err != nil {
		t.Fatalf("second SelectRepositories() error = %v", err)
	}
	if len(second.Repositories) != 1 {
		t.Fatalf("second len = %d, want 1", len(second.Repositories))
	}
	got := second.Repositories[0]
	if got.SourceCommitSHA != "" {
		t.Fatalf("SourceCommitSHA = %q, want empty on mid-copy mutation", got.SourceCommitSHA)
	}
	if got.DeltaBaselineCommitSHA != "" || got.DeltaUnionBaseCommitSHA != "" {
		t.Fatalf("mid-copy mutation should emit unfenced delta, got baseline=%q union=%q", got.DeltaBaselineCommitSHA, got.DeltaUnionBaseCommitSHA)
	}
}

func TestFilesystemDeltaMultiShardPreservesCorpusChangedAndStaleRepoCleanup(t *testing.T) {
	t.Parallel()

	fsRoot := t.TempDir()
	reposDir := t.TempDir()
	makeCollidingRepo(t, fsRoot, "repo-a")
	makeCollidingRepo(t, fsRoot, "repo-b")

	// Find a repo name that hashes to shard 1 (not owned by shard 0) and collides with repo-a.
	shardCfg := RepoSyncConfig{
		ReposDir:       reposDir,
		SourceMode:     "filesystem",
		FilesystemRoot: fsRoot,
		RepoLimit:      4000,
		GitAuthMethod:  "none",
		RepoShardCount: 2,
		RepoShardIndex: 0,
	}
	var shard1Colliding string
	for _, candidate := range []string{"nest1/repo-a", "nest2/repo-a", "nest3/repo-a", "nest4/repo-a", "nest5/repo-a"} {
		if len(filterRepositoryIDsByShard([]string{candidate}, shardCfg)) == 0 {
			shard1Colliding = candidate
			break
		}
	}
	if shard1Colliding == "" {
		t.Fatal("failed to find candidate repo hashing to shard 1")
	}

	inst, reader := newCollisionTestInstruments(t)
	shard0 := NativeRepositorySelector{Config: shardCfg, Instruments: inst}
	if _, err := shard0.SelectRepositories(context.Background()); err != nil {
		t.Fatalf("initial shard0 SelectRepositories() error = %v", err)
	}
	if got := collectBasenameCollisionTotal(t, reader); got != 0 {
		t.Fatalf("initial collisions = %d, want 0", got)
	}

	// Add colliding repo owned by shard 1 only: shard 0 owns 0 changed repos,
	// yet its discovered-repos digest flips CorpusChanged=true (#3700 P2).
	makeCollidingRepo(t, fsRoot, shard1Colliding)
	batch, err := shard0.SelectRepositories(context.Background())
	if err != nil {
		t.Fatalf("second shard0 SelectRepositories() error = %v", err)
	}
	if len(batch.Repositories) != 0 {
		t.Fatalf("shard0 selected %d repos for shard-1 addition, want 0", len(batch.Repositories))
	}
	if got := collectBasenameCollisionTotal(t, reader); got != 1 {
		t.Fatalf("shard0 collision count = %d, want 1 (#3700 P2 CorpusChanged)", got)
	}

	// Single-shard stale repo removal preserves surviving repo's managed inode.
	single := NativeRepositorySelector{
		Config: RepoSyncConfig{
			ReposDir:       t.TempDir(),
			SourceMode:     "filesystem",
			FilesystemRoot: fsRoot,
			RepoLimit:      4000,
			GitAuthMethod:  "none",
		},
	}
	b1, err := single.SelectRepositories(context.Background())
	if err != nil || len(b1.Repositories) != 3 {
		t.Fatalf("single cycle 1 = (%d repos, %v), want 3", len(b1.Repositories), err)
	}
	repoAManagedFile := filepath.Join(single.Config.ReposDir, "repo-a", "main.go")
	beforeInfo, err := os.Stat(repoAManagedFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(fsRoot, "repo-b")); err != nil {
		t.Fatal(err)
	}
	b2, err := single.SelectRepositories(context.Background())
	if err != nil {
		t.Fatalf("single cycle 2 error = %v", err)
	}
	if len(b2.Repositories) != 0 {
		t.Fatalf("single cycle 2 selected %d unchanged repos, want 0", len(b2.Repositories))
	}
	if _, err := os.Stat(filepath.Join(single.Config.ReposDir, "repo-b")); !os.IsNotExist(err) {
		t.Fatalf("stale repo-b still present in ReposDir: err=%v", err)
	}
	afterInfo, err := os.Stat(repoAManagedFile)
	if err != nil || !os.SameFile(beforeInfo, afterInfo) {
		t.Fatalf("surviving repo-a managed file replaced during stale repo cleanup")
	}
}

func TestFilesystemDeltaForceTrackedGitignoredFileAndHalfChurnFallback(t *testing.T) {
	t.Parallel()

	sourcePath := t.TempDir()
	reposDir := t.TempDir()
	mustInitGitRepo(t, sourcePath)
	writeSelectionTestFile(t, filepath.Join(sourcePath, ".gitignore"), "*.secret\n")
	writeSelectionTestFile(t, filepath.Join(sourcePath, "a.go"), "package p\n")
	writeSelectionTestFile(t, filepath.Join(sourcePath, "b.go"), "package p\n")
	writeSelectionTestFile(t, filepath.Join(sourcePath, "c.go"), "package p\n")
	writeSelectionTestFile(t, filepath.Join(sourcePath, "tracked.secret"), "v1\n")
	runGit(t, sourcePath, "add", ".gitignore", "a.go", "b.go", "c.go")
	runGit(t, sourcePath, "add", "-f", "tracked.secret")
	runGit(t, sourcePath, "commit", "-qm", "init")

	selector := NativeRepositorySelector{
		Config: RepoSyncConfig{
			ReposDir:       reposDir,
			SourceMode:     "filesystem",
			FilesystemRoot: sourcePath,
			RepoLimit:      4000,
			GitAuthMethod:  "none",
		},
	}
	b1, err := selector.SelectRepositories(context.Background())
	if err != nil || len(b1.Repositories) != 1 {
		t.Fatalf("cycle 1 = (%d, %v), want 1", len(b1.Repositories), err)
	}
	managedRepo := b1.Repositories[0].RepoPath

	// Mutate only force-tracked gitignored file (worktree is now dirty -> stat-first walk).
	writeSelectionTestFile(t, filepath.Join(sourcePath, "tracked.secret"), "v2\n")
	b2, err := selector.SelectRepositories(context.Background())
	if err != nil || len(b2.Repositories) != 1 || !b2.Repositories[0].Delta {
		t.Fatalf("cycle 2 = (%+v, %v), want 1 delta repo", b2.Repositories, err)
	}
	wantTarget := filepath.Join(managedRepo, "tracked.secret")
	if !slices.Equal(b2.Repositories[0].FileTargets, []string{wantTarget}) {
		t.Fatalf("cycle 2 FileTargets = %v, want [%s]", b2.Repositories[0].FileTargets, wantTarget)
	}

	// Mutate 2 of 4 files (>= 50%) -> falls back to full sync (Delta == false).
	writeSelectionTestFile(t, filepath.Join(sourcePath, "a.go"), "package p\n// mod\n")
	writeSelectionTestFile(t, filepath.Join(sourcePath, "b.go"), "package p\n// mod\n")
	b3, err := selector.SelectRepositories(context.Background())
	if err != nil || len(b3.Repositories) != 1 || b3.Repositories[0].Delta {
		t.Fatalf("cycle 3 = (%+v, %v), want 1 full repo on >=50%% churn", b3.Repositories, err)
	}
}

func TestFilesystemDeltaCleanGitBaselineHeadMismatchForcesFullSync(t *testing.T) {
	t.Parallel()

	sourcePath := t.TempDir()
	reposDir := t.TempDir()
	mustInitGitRepo(t, sourcePath)
	for _, rel := range []string{"a.go", "b.go", "c.go", "d.go", "obsolete.go"} {
		writeSelectionTestFile(t, filepath.Join(sourcePath, rel), "package p\n// "+rel+" v1\n")
	}
	runGit(t, sourcePath, "add", "-A")
	runGit(t, sourcePath, "commit", "-qm", "c0")
	c0 := runGit(t, sourcePath, "rev-parse", "HEAD")

	// c1 deletes obsolete.go; local manifest syncs at c1 while Postgres stays at c0.
	if err := os.Remove(filepath.Join(sourcePath, "obsolete.go")); err != nil {
		t.Fatal(err)
	}
	runGit(t, sourcePath, "add", "-A")
	runGit(t, sourcePath, "commit", "-qm", "c1")

	resolver := &stubBaselineResolver{}
	selector := NativeRepositorySelector{
		Config: RepoSyncConfig{
			ReposDir:       reposDir,
			SourceMode:     "filesystem",
			FilesystemRoot: sourcePath,
			RepoLimit:      4000,
			GitAuthMethod:  "none",
		},
		BaselineResolver: resolver,
	}
	if _, err := selector.SelectRepositories(context.Background()); err != nil {
		t.Fatalf("cycle 1 SelectRepositories() error = %v", err)
	}

	// c2 edits a.go; BaselineResolver still reports active = c0 != prior.HeadCommitSHA (c1).
	writeSelectionTestFile(t, filepath.Join(sourcePath, "a.go"), "package p\n// a.go v2\n")
	runGit(t, sourcePath, "add", "-A")
	runGit(t, sourcePath, "commit", "-qm", "c2")
	c2 := runGit(t, sourcePath, "rev-parse", "HEAD")
	base := scope.DeltaSyncBaseline{ActiveCommitSHA: c0, NewestActivatedFullCommitSHA: c0}
	resolver.baseline = &base

	second, err := selector.SelectRepositories(context.Background())
	if err != nil {
		t.Fatalf("cycle 2 SelectRepositories() error = %v", err)
	}
	if len(second.Repositories) != 1 {
		t.Fatalf("cycle 2 len(Repositories) = %d, want 1", len(second.Repositories))
	}
	got := second.Repositories[0]
	if got.Delta {
		t.Fatalf("cycle 2 Delta = true (deleted=%v), want false (clean full sync when active != prior.HeadCommitSHA)", got.DeletedRelativePaths)
	}
	if got.SourceCommitSHA != c2 {
		t.Fatalf("cycle 2 SourceCommitSHA = %q, want %q", got.SourceCommitSHA, c2)
	}
}

func TestFilesystemDeltaCleanGitMidCopyMutationDoesNotPoisonManifest(t *testing.T) {
	sourcePath := t.TempDir()
	reposDir := t.TempDir()
	mustInitGitRepo(t, sourcePath)
	for _, rel := range []string{"a.go", "b.go", "c.go", "d.go", "f.go"} {
		writeSelectionTestFile(t, filepath.Join(sourcePath, rel), "package p\n// "+rel+" v1\n")
	}
	runGit(t, sourcePath, "add", "-A")
	runGit(t, sourcePath, "commit", "-qm", "c1")
	c1 := runGit(t, sourcePath, "rev-parse", "HEAD")

	resolver := &stubBaselineResolver{}
	selector := NativeRepositorySelector{
		Config: RepoSyncConfig{
			ReposDir:       reposDir,
			SourceMode:     "filesystem",
			FilesystemRoot: sourcePath,
			RepoLimit:      4000,
			GitAuthMethod:  "none",
		},
		BaselineResolver: resolver,
	}
	first, err := selector.SelectRepositories(context.Background())
	if err != nil || len(first.Repositories) != 1 {
		t.Fatalf("cycle 1 = (%+v, %v), want 1 repo", first.Repositories, err)
	}
	managedRepo := first.Repositories[0].RepoPath

	writeSelectionTestFile(t, filepath.Join(sourcePath, "a.go"), "package p\n// a.go v2\n")
	runGit(t, sourcePath, "add", "-A")
	runGit(t, sourcePath, "commit", "-qm", "c2")
	c2 := runGit(t, sourcePath, "rev-parse", "HEAD")
	base := scope.DeltaSyncBaseline{ActiveCommitSHA: c1, NewestActivatedFullCommitSHA: c1}
	resolver.baseline = &base

	// On post-copy clean check, mutate a.go to v3 and add untracked e.go so the worktree is dirty.
	originalClean := gitCleanWorktreeCommitSHAFn
	calls := 0
	gitCleanWorktreeCommitSHAFn = func(ctx context.Context, path string) string {
		calls++
		if calls == 1 {
			return c2
		}
		if calls == 2 {
			writeSelectionTestFile(t, filepath.Join(sourcePath, "a.go"), "package p\n// a.go v3 mutated mid-copy\n")
			writeSelectionTestFile(t, filepath.Join(sourcePath, "e.go"), "package p\n// e.go added mid-copy\n")
		}
		return ""
	}
	t.Cleanup(func() { gitCleanWorktreeCommitSHAFn = originalClean })

	second, err := selector.SelectRepositories(context.Background())
	if err != nil {
		t.Fatalf("cycle 2 SelectRepositories() error = %v", err)
	}
	if len(second.Repositories) != 1 {
		t.Fatalf("cycle 2 len = %d, want 1", len(second.Repositories))
	}
	got := second.Repositories[0]
	if got.SourceCommitSHA != "" || got.DeltaBaselineCommitSHA != "" {
		t.Fatalf("mid-copy mutation emitted fenced/commit-bound delta: source=%q baseline=%q", got.SourceCommitSHA, got.DeltaBaselineCommitSHA)
	}
	wantTargets := []string{filepath.Join(managedRepo, "a.go"), filepath.Join(managedRepo, "e.go")}
	if !slices.Equal(got.FileTargets, wantTargets) {
		t.Fatalf("FileTargets = %v, want %v (stat-first fallback must pick up mid-copy edits)", got.FileTargets, wantTargets)
	}
	managedAHash, err := fsmanifest.HashFileSHA256(filepath.Join(managedRepo, "a.go"))
	if err != nil {
		t.Fatal(err)
	}
	saved, ok, err := fsmanifest.LoadRepoManifest(reposDir, ".")
	if err != nil || !ok {
		t.Fatalf("LoadRepoManifest() = (%v, %v), want ok", ok, err)
	}
	if saved.HeadCommitSHA != "" {
		t.Fatalf("saved HeadCommitSHA = %q, want empty after dirty fallback", saved.HeadCommitSHA)
	}
	if saved.Files["a.go"].SHA256 != managedAHash {
		t.Fatalf("saved a.go SHA256 = %q, want managed copy hash %q", saved.Files["a.go"].SHA256, managedAHash)
	}
}

func TestSyncFilesystemBatchErrorLeavesEarlierRepoManifestUntouched(t *testing.T) {
	t.Parallel()

	fsRoot := t.TempDir()
	reposDir := t.TempDir()
	repoA := filepath.Join(fsRoot, "repo-a")
	for _, rel := range []string{"a.go", "b.go", "c.go", "d.go"} {
		writeSelectionTestFile(t, filepath.Join(repoA, rel), "package p\n// "+rel+" v1\n")
	}
	cfg := RepoSyncConfig{
		ReposDir:       reposDir,
		SourceMode:     "filesystem",
		FilesystemRoot: fsRoot,
		RepoLimit:      4000,
		GitAuthMethod:  "none",
	}

	if _, err := syncFilesystemRepositories(context.Background(), cfg, []string{"repo-a"}); err != nil {
		t.Fatalf("cycle 1 syncFilesystemRepositories() error = %v", err)
	}
	beforeManifest, ok, err := fsmanifest.LoadRepoManifest(reposDir, "repo-a")
	if err != nil || !ok {
		t.Fatalf("LoadRepoManifest(repo-a) = (%v, %v), want ok", ok, err)
	}

	// Mutate repo-a, then run a batch where repo B fails validation.
	writeSelectionTestFile(t, filepath.Join(repoA, "a.go"), "package p\n// a.go v2\n")
	if _, err := syncFilesystemRepositories(context.Background(), cfg, []string{"repo-a", "../invalid-repo"}); err == nil {
		t.Fatal("syncFilesystemRepositories() error = nil, want error for invalid second repo")
	}

	afterManifest, ok, err := fsmanifest.LoadRepoManifest(reposDir, "repo-a")
	if err != nil || !ok {
		t.Fatalf("LoadRepoManifest(repo-a) after failed batch = (%v, %v), want ok", ok, err)
	}
	if afterManifest.Files["a.go"].SHA256 != beforeManifest.Files["a.go"].SHA256 {
		t.Fatalf("repo-a manifest advanced on failed batch: got %q, want unchanged %q",
			afterManifest.Files["a.go"].SHA256, beforeManifest.Files["a.go"].SHA256)
	}

	// Next healthy cycle must still observe and emit repo-a's edit.
	recovered, err := syncFilesystemRepositories(context.Background(), cfg, []string{"repo-a"})
	if err != nil {
		t.Fatalf("recovery syncFilesystemRepositories() error = %v", err)
	}
	if len(recovered.SelectedRepoPaths) != 1 {
		t.Fatalf("recovery selected %d repos, want 1", len(recovered.SelectedRepoPaths))
	}
}

func TestFilesystemDeltaCleanGitSameHeadNotOmittedWhenBaselineDiffers(t *testing.T) {
	t.Parallel()

	sourcePath := t.TempDir()
	reposDir := t.TempDir()
	mustInitGitRepo(t, sourcePath)
	for _, rel := range []string{"a.go", "b.go", "c.go", "d.go"} {
		writeSelectionTestFile(t, filepath.Join(sourcePath, rel), "package p\n// "+rel+" v1\n")
	}
	runGit(t, sourcePath, "add", "-A")
	runGit(t, sourcePath, "commit", "-qm", "c1")
	c1 := runGit(t, sourcePath, "rev-parse", "HEAD")

	resolver := &stubBaselineResolver{}
	selector := NativeRepositorySelector{
		Config: RepoSyncConfig{
			ReposDir:       reposDir,
			SourceMode:     "filesystem",
			FilesystemRoot: sourcePath,
			RepoLimit:      4000,
			GitAuthMethod:  "none",
		},
		BaselineResolver: resolver,
	}

	if _, err := selector.SelectRepositories(context.Background()); err != nil {
		t.Fatalf("cycle 1 SelectRepositories() error = %v", err)
	}

	// Prior cycle never committed to Postgres (resolver reports empty active commit):
	// clean-git same-HEAD poll must NOT omit the repository.
	retryEmpty, err := selector.SelectRepositories(context.Background())
	if err != nil {
		t.Fatalf("cycle 2 (empty baseline) error = %v", err)
	}
	if len(retryEmpty.Repositories) != 1 || retryEmpty.Repositories[0].Delta {
		t.Fatalf("cycle 2 (empty baseline) = %+v, want 1 full repo", retryEmpty.Repositories)
	}

	// Different active commit in Postgres must also NOT omit the repository.
	other := scope.DeltaSyncBaseline{ActiveCommitSHA: "0000000000000000000000000000000000000001"}
	resolver.baseline = &other
	retryOther, err := selector.SelectRepositories(context.Background())
	if err != nil {
		t.Fatalf("cycle 3 (mismatched baseline) error = %v", err)
	}
	if len(retryOther.Repositories) != 1 || retryOther.Repositories[0].Delta {
		t.Fatalf("cycle 3 (mismatched baseline) = %+v, want 1 full repo", retryOther.Repositories)
	}

	// Once Postgres reports c1 active, clean-git fast-skip omits the repository.
	matched := scope.DeltaSyncBaseline{ActiveCommitSHA: c1, NewestActivatedFullCommitSHA: c1}
	resolver.baseline = &matched
	skipped, err := selector.SelectRepositories(context.Background())
	if err != nil {
		t.Fatalf("cycle 4 (matching baseline) error = %v", err)
	}
	if len(skipped.Repositories) != 0 {
		t.Fatalf("cycle 4 (matching baseline) len = %d, want 0", len(skipped.Repositories))
	}
}

func TestWalkFilesystemRepositoryUnreadableDirReturnsError(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root bypasses chmod 0o000 directory permissions")
	}

	root := t.TempDir()
	lockedDir := filepath.Join(root, "pkg")
	writeSelectionTestFile(t, filepath.Join(lockedDir, "a.go"), "package pkg\n")
	if err := os.Chmod(lockedDir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lockedDir, 0o750) })

	if _, _, err := walkFilesystemRepository(context.Background(), root); err == nil {
		t.Fatal("walkFilesystemRepository() error = nil on unreadable directory, want error")
	}
}

func TestComputeGitIgnoreDigestMatchesWalkWithIgnoredSubdirGitignore(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	mustInitGitRepo(t, repoRoot)
	writeSelectionTestFile(t, filepath.Join(repoRoot, ".gitignore"), "node_modules/\n")
	writeSelectionTestFile(t, filepath.Join(repoRoot, "a.go"), "package p\n")
	writeSelectionTestFile(t, filepath.Join(repoRoot, "node_modules", "pkg", ".gitignore"), "*.log\n")
	runGit(t, repoRoot, "add", ".gitignore", "a.go")
	runGit(t, repoRoot, "commit", "-qm", "init")

	_, walkDigest, err := walkFilesystemRepository(context.Background(), repoRoot)
	if err != nil {
		t.Fatalf("walkFilesystemRepository() error = %v", err)
	}
	gitDigest, ok := computeGitIgnoreDigest(context.Background(), repoRoot)
	if !ok {
		t.Fatal("computeGitIgnoreDigest() ok = false, want true")
	}
	if gitDigest != walkDigest {
		t.Fatalf("computeGitIgnoreDigest() = %q, want walk digest %q (ignored subdir .gitignore must not mismatch)", gitDigest, walkDigest)
	}
}

func TestTryCleanGitFilesystemDeltaLstatPermissionErrorNeverEmitsTombstone(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root bypasses chmod 0o000 directory permissions")
	}

	sourcePath := t.TempDir()
	reposDir := t.TempDir()
	mustInitGitRepo(t, sourcePath)
	writeSelectionTestFile(t, filepath.Join(sourcePath, "pkg", "a.go"), "package pkg\n// v1\n")
	for _, rel := range []string{"b.go", "c.go", "d.go"} {
		writeSelectionTestFile(t, filepath.Join(sourcePath, rel), "package p\n// "+rel+"\n")
	}
	runGit(t, sourcePath, "add", "-A")
	runGit(t, sourcePath, "commit", "-qm", "c1")

	cfg := RepoSyncConfig{
		ReposDir:       reposDir,
		SourceMode:     "filesystem",
		FilesystemRoot: sourcePath,
		RepoLimit:      4000,
		GitAuthMethod:  "none",
	}
	if _, err := syncFilesystemRepositories(context.Background(), cfg, []string{"."}); err != nil {
		t.Fatalf("cycle 1 error = %v", err)
	}
	prior, ok, err := fsmanifest.LoadRepoManifest(reposDir, ".")
	if err != nil || !ok {
		t.Fatalf("LoadRepoManifest() = (%v, %v), want ok", ok, err)
	}

	writeSelectionTestFile(t, filepath.Join(sourcePath, "pkg", "a.go"), "package pkg\n// v2\n")
	runGit(t, sourcePath, "add", "-A")
	runGit(t, sourcePath, "commit", "-qm", "c2")
	c2 := runGit(t, sourcePath, "rev-parse", "HEAD")

	// Revoke traversal on pkg/ so os.Lstat(sourcePath/pkg/a.go) fails with EACCES, not ErrNotExist.
	lockedDir := filepath.Join(sourcePath, "pkg")
	if err := os.Chmod(lockedDir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lockedDir, 0o750) })

	_, targetPath, err := filesystemRepoPaths(cfg, ".")
	if err != nil {
		t.Fatal(err)
	}
	res, err := tryCleanGitFilesystemDelta(
		context.Background(), cfg, canonicalLocalPath(sourcePath), targetPath, targetPath, c2, prior, filesystemSyncOptions{},
	)
	if err != nil {
		t.Fatalf("tryCleanGitFilesystemDelta() error = %v", err)
	}
	if res.handled {
		t.Fatalf("res.handled = true (deleted=%v), want false on Lstat permission error", res.delta.DeletedRelativePaths)
	}
	if !res.forceFull || res.fallbackReason != "lstat_error" {
		t.Fatalf("res fallback = (%v, %q), want (true, %q)", res.forceFull, res.fallbackReason, "lstat_error")
	}
	if len(res.delta.DeletedRelativePaths) != 0 {
		t.Fatalf("DeletedRelativePaths = %v, want empty", res.delta.DeletedRelativePaths)
	}
}
