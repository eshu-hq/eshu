// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githost

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setupSyntheticLinkedWorktree(t *testing.T) (root, commonDir, wtGitDir, wtDir string) {
	t.Helper()

	root = t.TempDir()
	commonDir = filepath.Join(root, "main", ".git")
	wtGitDir = filepath.Join(commonDir, "worktrees", "wt1")
	wtDir = filepath.Join(root, "wt1")
	if err := os.MkdirAll(filepath.Join(commonDir, "refs", "remotes", "origin"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wtGitDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wtDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "commondir"), []byte("../..\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, ".git"), []byte("gitdir: "+wtGitDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return root, commonDir, wtGitDir, wtDir
}

func TestLinkedWorktreeResetRecoversStaleIndexLock(t *testing.T) {
	t.Parallel()

	_, _, cloneDir, _ := setupStaleLockTestRepo(t)
	wtDir := filepath.Join(t.TempDir(), "wt")
	runHostGit(t, cloneDir, "worktree", "add", "--detach", wtDir, "refs/remotes/origin/main")

	roots, ok := resolveGitDirRoots(wtDir)
	if !ok {
		t.Fatalf("resolveGitDirRoots(%q) = false, want true for linked worktree", wtDir)
	}
	indexLock := filepath.Join(roots.gitDir, "index.lock")
	seedLockFile(t, indexLock, staleGitLockMinAge+time.Minute)

	err := runWithStaleGitLockRecovery(context.Background(), wtDir, nil, gitSyncLogEvent{}, func() error {
		_, runErr := gitRun(context.Background(), wtDir, RepoSyncConfig{}, "", "reset", "--hard", "refs/remotes/origin/main")
		return runErr
	})
	if err != nil {
		t.Fatalf("linked worktree reset error = %v, want nil after stale lock recovery", err)
	}
	if _, statErr := os.Lstat(indexLock); !os.IsNotExist(statErr) {
		t.Fatalf("expected worktree stale index.lock %s to be removed, stat err = %v", indexLock, statErr)
	}
}

func TestLinkedWorktreeRecoversStaleCommonDirLocks(t *testing.T) {
	t.Parallel()

	t.Run("stale shared ref lock blocks linked-worktree fetch", func(t *testing.T) {
		t.Parallel()

		_, _, cloneDir, wantSHA := setupStaleLockTestRepo(t)
		wtDir := filepath.Join(t.TempDir(), "wt")
		runHostGit(t, cloneDir, "worktree", "add", "--detach", wtDir, "refs/remotes/origin/main")

		refLock := filepath.Join(cloneDir, ".git", "refs", "remotes", "origin", "main.lock")
		seedLockFile(t, refLock, staleGitLockMinAge+2*time.Minute)

		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
		event := gitSyncLogEventFor("github/acme/demo", 1, 1).withOperation("fetch")
		event.Branch = "main"

		err := gitFetchBranch(context.Background(), RepoSyncConfig{CloneDepth: 1}, wtDir, "main", "", logger, event, "")
		if err != nil {
			t.Fatalf("gitFetchBranch() on linked worktree error = %v, want nil after commondir stale lock recovery", err)
		}
		if _, statErr := os.Lstat(refLock); !os.IsNotExist(statErr) {
			t.Fatalf("expected stale commondir lock %s to be removed, stat err = %v", refLock, statErr)
		}
		if got := runHostGit(t, wtDir, "rev-parse", "refs/remotes/origin/main"); got != wantSHA {
			t.Fatalf("refs/remotes/origin/main = %s, want %s", got, wantSHA)
		}
		for _, want := range []string{
			"level=WARN",
			"git stale lock removed",
			"lock_path=refs/remotes/origin/main.lock",
			"lock_age_seconds=",
			"repository_id=github/acme/demo",
		} {
			if !strings.Contains(logBuf.String(), want) {
				t.Fatalf("expected %q in WARN log, got:\n%s", want, logBuf.String())
			}
		}
	})

	t.Run("stale shared packed-refs lock blocks linked-worktree pack-refs", func(t *testing.T) {
		t.Parallel()

		_, _, cloneDir, _ := setupStaleLockTestRepo(t)
		wtDir := filepath.Join(t.TempDir(), "wt")
		runHostGit(t, cloneDir, "worktree", "add", "--detach", wtDir, "refs/remotes/origin/main")

		packedRefsLock := filepath.Join(cloneDir, ".git", "packed-refs.lock")
		seedLockFile(t, packedRefsLock, staleGitLockMinAge+time.Minute)

		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
		event := gitSyncLogEventFor("github/acme/demo", 1, 1).withOperation("pack-refs")

		err := runWithStaleGitLockRecovery(context.Background(), wtDir, logger, event, func() error {
			_, runErr := gitRun(context.Background(), wtDir, RepoSyncConfig{}, "", "pack-refs", "--all")
			return runErr
		})
		if err != nil {
			t.Fatalf("linked worktree pack-refs error = %v, want nil after commondir packed-refs.lock recovery", err)
		}
		if _, statErr := os.Lstat(packedRefsLock); !os.IsNotExist(statErr) {
			t.Fatalf("expected stale commondir lock %s to be removed, stat err = %v", packedRefsLock, statErr)
		}
		if !strings.Contains(logBuf.String(), "lock_path=packed-refs.lock") {
			t.Fatalf("expected lock_path=packed-refs.lock in WARN log, got:\n%s", logBuf.String())
		}
	})

	t.Run("fresh shared ref lock in commondir is preserved", func(t *testing.T) {
		t.Parallel()

		_, _, cloneDir, _ := setupStaleLockTestRepo(t)
		wtDir := filepath.Join(t.TempDir(), "wt")
		runHostGit(t, cloneDir, "worktree", "add", "--detach", wtDir, "refs/remotes/origin/main")

		refLock := filepath.Join(cloneDir, ".git", "refs", "remotes", "origin", "main.lock")
		seedLockFile(t, refLock, 5*time.Second)

		err := gitFetchBranch(context.Background(), RepoSyncConfig{CloneDepth: 1}, wtDir, "main", "", nil, gitSyncLogEvent{}, "")
		if err == nil {
			t.Fatal("gitFetchBranch() error = nil, want failure when commondir lock is fresh")
		}
		if _, statErr := os.Lstat(refLock); statErr != nil {
			t.Fatalf("fresh commondir lock %s must remain intact, stat err = %v", refLock, statErr)
		}
	})
}

func TestRecoverStaleGitLockRejectsUnsafeCommonDirPaths(t *testing.T) {
	t.Parallel()

	staleAge := staleGitLockMinAge + 10*time.Minute

	t.Run("path escaping commondir via traversal", func(t *testing.T) {
		t.Parallel()
		root, commonDir, _, wtDir := setupSyntheticLinkedWorktree(t)
		outsideLock := filepath.Join(root, "main", "outside.lock")
		seedLockFile(t, outsideLock, staleAge)

		escaped := filepath.Join(commonDir, "refs", "..", "..", "outside.lock")
		gitErr := fmt.Errorf("fatal: Unable to create '%s': File exists.", escaped)
		if recoverStaleGitLock(context.Background(), wtDir, gitErr, nil, gitSyncLogEvent{}) {
			t.Fatal("recoverStaleGitLock() = true for path escaping commondir, want false")
		}
		if _, err := os.Lstat(outsideLock); err != nil {
			t.Fatalf("outside lock %s was touched: %v", outsideLock, err)
		}
	})

	t.Run("symlink lock file inside commondir", func(t *testing.T) {
		t.Parallel()
		root, commonDir, _, wtDir := setupSyntheticLinkedWorktree(t)
		outsideTarget := filepath.Join(root, "victim.lock")
		seedLockFile(t, outsideTarget, staleAge)
		symlinkLock := filepath.Join(commonDir, "packed-refs.lock")
		if err := os.Symlink(outsideTarget, symlinkLock); err != nil {
			t.Fatal(err)
		}

		gitErr := fmt.Errorf("fatal: Unable to create '%s': File exists.", symlinkLock)
		if recoverStaleGitLock(context.Background(), wtDir, gitErr, nil, gitSyncLogEvent{}) {
			t.Fatal("recoverStaleGitLock() = true for symlinked lock in commondir, want false")
		}
		if _, err := os.Lstat(symlinkLock); err != nil {
			t.Fatalf("symlink %s was removed: %v", symlinkLock, err)
		}
		if _, err := os.Lstat(outsideTarget); err != nil {
			t.Fatalf("symlink target %s was removed: %v", outsideTarget, err)
		}
	})

	t.Run("symlink intermediate dir inside commondir", func(t *testing.T) {
		t.Parallel()
		root, commonDir, _, wtDir := setupSyntheticLinkedWorktree(t)
		outsideDir := filepath.Join(root, "outside-refs")
		outsideLock := filepath.Join(outsideDir, "main.lock")
		seedLockFile(t, outsideLock, staleAge)
		symlinkDir := filepath.Join(commonDir, "refs", "evil")
		if err := os.Symlink(outsideDir, symlinkDir); err != nil {
			t.Fatal(err)
		}

		gitErr := fmt.Errorf("fatal: Unable to create '%s': File exists.", filepath.Join(symlinkDir, "main.lock"))
		if recoverStaleGitLock(context.Background(), wtDir, gitErr, nil, gitSyncLogEvent{}) {
			t.Fatal("recoverStaleGitLock() = true for symlink dir inside commondir, want false")
		}
		if _, err := os.Lstat(outsideLock); err != nil {
			t.Fatalf("outside target %s was removed through symlink dir: %v", outsideLock, err)
		}
	})

	t.Run("symlinked commondir pointer file fails closed", func(t *testing.T) {
		t.Parallel()
		root, commonDir, wtGitDir, wtDir := setupSyntheticLinkedWorktree(t)
		packedLock := filepath.Join(commonDir, "packed-refs.lock")
		seedLockFile(t, packedLock, staleAge)

		pointerTarget := filepath.Join(root, "real-commondir-pointer")
		if err := os.WriteFile(pointerTarget, []byte("../..\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		commonDirFile := filepath.Join(wtGitDir, "commondir")
		if err := os.Remove(commonDirFile); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(pointerTarget, commonDirFile); err != nil {
			t.Fatal(err)
		}

		gitErr := fmt.Errorf("fatal: Unable to create '%s': File exists.", packedLock)
		if recoverStaleGitLock(context.Background(), wtDir, gitErr, nil, gitSyncLogEvent{}) {
			t.Fatal("recoverStaleGitLock() = true for symlinked commondir pointer file, want false")
		}
		if _, err := os.Lstat(packedLock); err != nil {
			t.Fatalf("lock %s was removed via symlinked commondir pointer: %v", packedLock, err)
		}
	})

	t.Run("escaping commondir pointer file fails closed", func(t *testing.T) {
		t.Parallel()
		root, _, wtGitDir, wtDir := setupSyntheticLinkedWorktree(t)
		outsideDir := filepath.Join(root, "outside")
		outsideLock := filepath.Join(outsideDir, "packed-refs.lock")
		seedLockFile(t, outsideLock, staleAge)

		if err := os.WriteFile(filepath.Join(wtGitDir, "commondir"), []byte(outsideDir+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		gitErr := fmt.Errorf("fatal: Unable to create '%s': File exists.", outsideLock)
		if recoverStaleGitLock(context.Background(), wtDir, gitErr, nil, gitSyncLogEvent{}) {
			t.Fatal("recoverStaleGitLock() = true for escaping commondir pointer, want false")
		}
		if _, err := os.Lstat(outsideLock); err != nil {
			t.Fatalf("outside lock %s was removed via escaping commondir pointer: %v", outsideLock, err)
		}
	})

	t.Run("symlinked .git pointer file fails closed", func(t *testing.T) {
		t.Parallel()
		root, commonDir, wtGitDir, wtDir := setupSyntheticLinkedWorktree(t)
		indexLock := filepath.Join(wtGitDir, "index.lock")
		seedLockFile(t, indexLock, staleAge)
		packedLock := filepath.Join(commonDir, "packed-refs.lock")
		seedLockFile(t, packedLock, staleAge)

		realPointer := filepath.Join(root, "dotgit-pointer")
		if err := os.WriteFile(realPointer, []byte("gitdir: "+wtGitDir+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		dotGit := filepath.Join(wtDir, ".git")
		if err := os.Remove(dotGit); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realPointer, dotGit); err != nil {
			t.Fatal(err)
		}

		for _, target := range []string{indexLock, packedLock} {
			gitErr := fmt.Errorf("fatal: Unable to create '%s': File exists.", target)
			if recoverStaleGitLock(context.Background(), wtDir, gitErr, nil, gitSyncLogEvent{}) {
				t.Fatalf("recoverStaleGitLock() = true for symlinked .git pointer (%s), want false", target)
			}
			if _, err := os.Lstat(target); err != nil {
				t.Fatalf("lock %s was removed via symlinked .git pointer: %v", target, err)
			}
		}
	})

	t.Run("sibling worktree and main per-worktree locks rejected via commondir", func(t *testing.T) {
		t.Parallel()
		_, commonDir, _, wtDir := setupSyntheticLinkedWorktree(t)
		siblingLock := filepath.Join(commonDir, "worktrees", "wt2", "index.lock")
		mainIndexLock := filepath.Join(commonDir, "index.lock")
		mainHeadLock := filepath.Join(commonDir, "HEAD.lock")
		for _, target := range []string{siblingLock, mainIndexLock, mainHeadLock} {
			seedLockFile(t, target, staleAge)
			gitErr := fmt.Errorf("fatal: Unable to create '%s': File exists.", target)
			if recoverStaleGitLock(context.Background(), wtDir, gitErr, nil, gitSyncLogEvent{}) {
				t.Fatalf("recoverStaleGitLock() = true for non-shared lock %s, want false", target)
			}
			if _, err := os.Lstat(target); err != nil {
				t.Fatalf("non-shared lock %s must remain intact: %v", target, err)
			}
		}
	})

	t.Run("symlinked worktrees directory between commondir and gitdir fails closed", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		commonDir := filepath.Join(root, "main", ".git")
		realWorktrees := filepath.Join(root, "real-worktrees")
		wtGitDir := filepath.Join(commonDir, "worktrees", "wt1")
		wtDir := filepath.Join(root, "wt1")
		if err := os.MkdirAll(commonDir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(realWorktrees, "wt1"), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realWorktrees, filepath.Join(commonDir, "worktrees")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(wtDir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wtGitDir, "commondir"), []byte("../..\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wtDir, ".git"), []byte("gitdir: "+wtGitDir+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		packedLock := filepath.Join(commonDir, "packed-refs.lock")
		seedLockFile(t, packedLock, staleAge)
		gitErr := fmt.Errorf("fatal: Unable to create '%s': File exists.", packedLock)
		if recoverStaleGitLock(context.Background(), wtDir, gitErr, nil, gitSyncLogEvent{}) {
			t.Fatal("recoverStaleGitLock() = true when worktrees dir is a symlink, want false")
		}
		if _, err := os.Lstat(packedLock); err != nil {
			t.Fatalf("lock %s was removed through symlinked worktrees dir: %v", packedLock, err)
		}
	})
}

func TestRemoveKilledAttemptGitLocks(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repoDir := filepath.Join(root, "repo")
	attemptStarted := time.Now().Add(-5 * time.Second)

	newLocks := []string{
		filepath.Join(repoDir, ".git", "shallow.lock"),
		filepath.Join(repoDir, ".git", "index.lock"),
		filepath.Join(repoDir, ".git", "HEAD.lock"),
		filepath.Join(repoDir, ".git", "packed-refs.lock"),
		filepath.Join(repoDir, ".git", "refs", "remotes", "origin", "main.lock"),
		filepath.Join(repoDir, ".git", "refs", "remotes", "origin", "feature", "nested.lock"),
		filepath.Join(repoDir, ".git", "refs", "eshu", "remote-head.lock"),
	}
	for _, p := range newLocks {
		seedLockFile(t, p, 1*time.Second)
	}

	olderRefLock := filepath.Join(repoDir, ".git", "refs", "heads", "main.lock")
	seedLockFile(t, olderRefLock, 2*time.Minute)
	regularRef := filepath.Join(repoDir, ".git", "refs", "remotes", "origin", "main")
	seedLockFile(t, regularRef, 1*time.Second)

	outsideTarget := filepath.Join(root, "outside.lock")
	seedLockFile(t, outsideTarget, 1*time.Second)
	symlinkLock := filepath.Join(repoDir, ".git", "symlink.lock")
	if err := os.Symlink(outsideTarget, symlinkLock); err != nil {
		t.Fatal(err)
	}
	outsideRefsDir := filepath.Join(root, "outside-refs")
	outsideSubLock := filepath.Join(outsideRefsDir, "sub.lock")
	seedLockFile(t, outsideSubLock, 1*time.Second)
	symlinkRefsDir := filepath.Join(repoDir, ".git", "refs", "linked")
	if err := os.Symlink(outsideRefsDir, symlinkRefsDir); err != nil {
		t.Fatal(err)
	}

	if err := removeKilledAttemptGitLocks(repoDir, attemptStarted); err != nil {
		t.Fatalf("removeKilledAttemptGitLocks() error = %v", err)
	}
	for _, p := range newLocks {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("expected newly created lock %s to be removed, stat err = %v", p, err)
		}
	}
	for _, preserved := range []string{olderRefLock, regularRef, symlinkLock, outsideTarget, outsideSubLock} {
		if _, err := os.Lstat(preserved); err != nil {
			t.Fatalf("expected %s to be preserved, stat err = %v", preserved, err)
		}
	}
}

func TestRemoveKilledAttemptGitLocksLinkedWorktree(t *testing.T) {
	t.Parallel()

	root, commonDir, wtGitDir, wtDir := setupSyntheticLinkedWorktree(t)
	attemptStarted := time.Now().Add(-5 * time.Second)

	newLocks := []string{
		filepath.Join(wtGitDir, "index.lock"),
		filepath.Join(wtGitDir, "HEAD.lock"),
		filepath.Join(commonDir, "shallow.lock"),
		filepath.Join(commonDir, "packed-refs.lock"),
		filepath.Join(commonDir, "refs", "remotes", "origin", "main.lock"),
	}
	for _, p := range newLocks {
		seedLockFile(t, p, 1*time.Second)
	}

	// Older commondir lock, sibling worktree lock, main per-worktree lock, and symlinks must stay intact.
	olderCommonLock := filepath.Join(commonDir, "refs", "heads", "main.lock")
	seedLockFile(t, olderCommonLock, 2*time.Minute)
	siblingLock := filepath.Join(commonDir, "worktrees", "wt2", "index.lock")
	seedLockFile(t, siblingLock, 1*time.Second)
	mainIndexLock := filepath.Join(commonDir, "index.lock")
	seedLockFile(t, mainIndexLock, 1*time.Second)
	randomCommonLock := filepath.Join(commonDir, "random.lock")
	seedLockFile(t, randomCommonLock, 1*time.Second)
	outsideTarget := filepath.Join(root, "outside.lock")
	seedLockFile(t, outsideTarget, 1*time.Second)
	symlinkCommonLock := filepath.Join(commonDir, "symlink.lock")
	if err := os.Symlink(outsideTarget, symlinkCommonLock); err != nil {
		t.Fatal(err)
	}

	if err := removeKilledAttemptGitLocks(wtDir, attemptStarted); err != nil {
		t.Fatalf("removeKilledAttemptGitLocks() error = %v", err)
	}

	for _, p := range newLocks {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("expected newly created lock %s to be removed, stat err = %v", p, err)
		}
	}
	for _, preserved := range []string{olderCommonLock, siblingLock, mainIndexLock, randomCommonLock, outsideTarget, symlinkCommonLock} {
		if _, err := os.Lstat(preserved); err != nil {
			t.Fatalf("expected %s to be preserved, stat err = %v", preserved, err)
		}
	}
}

func TestRecoverStaleGitLockCommonDirAllowlistAndAbsolutePointer(t *testing.T) {
	t.Parallel()
	const staleAge = 10 * time.Minute

	_, commonDir, wtGitDir, wtDir := setupSyntheticLinkedWorktree(t)
	disallowed := []string{
		filepath.Join(commonDir, "modules", "sub", "index.lock"),
		filepath.Join(commonDir, "logs", "HEAD.lock"),
		filepath.Join(commonDir, "objects", "pack", "tmp.lock"),
		filepath.Join(commonDir, "random.lock"),
	}
	for _, lockPath := range disallowed {
		seedLockFile(t, lockPath, staleAge)
		gitErr := fmt.Errorf("fatal: Unable to create '%s': File exists.", lockPath)
		if recoverStaleGitLock(context.Background(), wtDir, gitErr, nil, gitSyncLogEvent{}) {
			t.Fatalf("recoverStaleGitLock() = true for non-allowlisted commondir lock %s, want false", lockPath)
		}
		if _, err := os.Lstat(lockPath); err != nil {
			t.Fatalf("non-allowlisted lock %s was removed: %v", lockPath, err)
		}
	}

	// Absolute commondir pointer resolves and allows recovery of allowlisted shared locks.
	if err := os.WriteFile(filepath.Join(wtGitDir, "commondir"), []byte(commonDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"packed-refs.lock", "config.lock"} {
		var buf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
		lockPath := filepath.Join(commonDir, name)
		seedLockFile(t, lockPath, staleAge)
		if !recoverStaleGitLock(context.Background(), wtDir, fmt.Errorf("fatal: Unable to create '%s': File exists.", lockPath), logger, gitSyncLogEvent{Operation: "fetch"}) {
			t.Fatalf("recoverStaleGitLock() = false for %s, want true", name)
		}
		if _, err := os.Lstat(lockPath); !os.IsNotExist(err) {
			t.Fatalf("expected %s removed, stat err = %v", name, err)
		}
		if !strings.Contains(buf.String(), "git stale lock removed") || !strings.Contains(buf.String(), "lock_path="+name) {
			t.Fatalf("expected WARN log for %s, got %q", name, buf.String())
		}
	}
}
