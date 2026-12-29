// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setupStaleLockTestRepo(t *testing.T) (originDir, workDir, cloneDir, secondSHA string) {
	t.Helper()

	originDir = t.TempDir()
	runHostGit(t, originDir, "init", "--bare", "-b", "main")

	workDir = t.TempDir()
	runHostGit(t, workDir, "clone", originDir, ".")
	if err := os.WriteFile(filepath.Join(workDir, "a.go"), []byte("package p // v1\n"), 0o600); err != nil {
		t.Fatalf("write v1: %v", err)
	}
	runHostGit(t, workDir, "add", "a.go")
	runHostGit(t, workDir, "commit", "-m", "v1")
	runHostGit(t, workDir, "push", "-u", "origin", "main")

	cloneDir = t.TempDir()
	runHostGit(t, cloneDir, "clone", "--depth=1", originDir, ".")

	if err := os.WriteFile(filepath.Join(workDir, "a.go"), []byte("package p // v2\n"), 0o600); err != nil {
		t.Fatalf("write v2: %v", err)
	}
	runHostGit(t, workDir, "add", "a.go")
	runHostGit(t, workDir, "commit", "-m", "v2")
	runHostGit(t, workDir, "push", "origin", "main")
	secondSHA = runHostGit(t, workDir, "rev-parse", "HEAD")

	return originDir, workDir, cloneDir, secondSHA
}

func seedLockFile(t *testing.T, path string, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte("locked\n"), 0o600); err != nil {
		t.Fatalf("write lock %s: %v", path, err)
	}
	ts := time.Now().Add(-age)
	if err := os.Chtimes(path, ts, ts); err != nil {
		t.Fatalf("chtimes %s: %v", path, err)
	}
}

func TestGitFetchBranchRecoversStaleRefLock(t *testing.T) {
	t.Parallel()

	_, _, cloneDir, wantSHA := setupStaleLockTestRepo(t)
	lockPath := filepath.Join(cloneDir, ".git", "refs", "remotes", "origin", "main.lock")
	seedLockFile(t, lockPath, staleGitLockMinAge+2*time.Minute)

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	event := gitSyncLogEventFor("github/acme/demo", 1, 1).withOperation("fetch")
	event.Branch = "main"

	err := gitFetchBranch(context.Background(), RepoSyncConfig{CloneDepth: 1}, cloneDir, "main", "", logger, event, remoteHeadProbeRef)
	if err != nil {
		t.Fatalf("gitFetchBranch() error = %v, want nil after stale lock recovery", err)
	}
	if _, statErr := os.Lstat(lockPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected stale lock %s to be removed, stat err = %v", lockPath, statErr)
	}
	gotSHA := runHostGit(t, cloneDir, "rev-parse", "refs/remotes/origin/main")
	if gotSHA != wantSHA {
		t.Fatalf("refs/remotes/origin/main = %s, want %s", gotSHA, wantSHA)
	}
	logOutput := logBuf.String()
	for _, wantSubstr := range []string{
		"level=WARN",
		"git stale lock removed",
		"lock_path=refs/remotes/origin/main.lock",
		"lock_age_seconds=",
		"repository_id=github/acme/demo",
	} {
		if !strings.Contains(logOutput, wantSubstr) {
			t.Fatalf("expected %q in WARN log, got:\n%s", wantSubstr, logOutput)
		}
	}
}

func TestGitFetchBranchRecoversStaleShallowAndProbeLocks(t *testing.T) {
	t.Parallel()

	_, _, cloneDir, wantSHA := setupStaleLockTestRepo(t)
	shallowLock := filepath.Join(cloneDir, ".git", "shallow.lock")
	probeLock := filepath.Join(cloneDir, ".git", "refs", "eshu", "remote-head.lock")
	seedLockFile(t, shallowLock, staleGitLockMinAge+time.Minute)
	seedLockFile(t, probeLock, staleGitLockMinAge+time.Minute)

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	err := gitFetchBranch(context.Background(), RepoSyncConfig{CloneDepth: 1}, cloneDir, "main", "", logger, gitSyncLogEventFor("github/acme/demo", 1, 1).withOperation("fetch"), remoteHeadProbeRef)
	if err != nil {
		t.Fatalf("gitFetchBranch() error = %v, want nil after multi-stage lock recovery", err)
	}
	for _, p := range []string{shallowLock, probeLock} {
		if _, statErr := os.Lstat(p); !os.IsNotExist(statErr) {
			t.Fatalf("expected stale lock %s to be removed, stat err = %v", p, statErr)
		}
	}
	if got := runHostGit(t, cloneDir, "rev-parse", "refs/remotes/origin/main"); got != wantSHA {
		t.Fatalf("refs/remotes/origin/main = %s, want %s", got, wantSHA)
	}
	if got := runHostGit(t, cloneDir, "rev-parse", remoteHeadProbeRef); got != wantSHA {
		t.Fatalf("%s = %s, want %s", remoteHeadProbeRef, got, wantSHA)
	}
	logOutput := logBuf.String()
	for _, wantLock := range []string{"lock_path=shallow.lock", "lock_path=refs/eshu/remote-head.lock"} {
		if !strings.Contains(logOutput, wantLock) {
			t.Fatalf("expected %q in WARN log, got:\n%s", wantLock, logOutput)
		}
	}
}

func TestGitFetchBranchDoesNotRemoveFreshRefLock(t *testing.T) {
	t.Parallel()

	_, _, cloneDir, _ := setupStaleLockTestRepo(t)
	lockPath := filepath.Join(cloneDir, ".git", "refs", "remotes", "origin", "main.lock")
	seedLockFile(t, lockPath, 5*time.Second)

	err := gitFetchBranch(context.Background(), RepoSyncConfig{CloneDepth: 1}, cloneDir, "main", "", nil, gitSyncLogEvent{}, remoteHeadProbeRef)
	if err == nil {
		t.Fatal("gitFetchBranch() error = nil, want failure when lock is fresh")
	}
	if _, statErr := os.Lstat(lockPath); statErr != nil {
		t.Fatalf("fresh lock %s must remain intact, stat err = %v", lockPath, statErr)
	}
}

func TestCheckoutRemoteBranchRecoversStaleIndexAndHeadLocks(t *testing.T) {
	t.Parallel()

	_, _, cloneDir, wantSHA := setupStaleLockTestRepo(t)
	if err := gitFetchBranch(context.Background(), RepoSyncConfig{CloneDepth: 1}, cloneDir, "main", "", nil, gitSyncLogEvent{}, ""); err != nil {
		t.Fatalf("gitFetchBranch() error = %v", err)
	}

	indexLock := filepath.Join(cloneDir, ".git", "index.lock")
	headLock := filepath.Join(cloneDir, ".git", "HEAD.lock")
	seedLockFile(t, indexLock, staleGitLockMinAge+time.Minute)
	seedLockFile(t, headLock, staleGitLockMinAge+time.Minute)

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	event := gitSyncLogEventFor("github/acme/demo", 1, 1).withOperation("fetch")
	event.Branch = "main"

	if err := checkoutRemoteBranch(context.Background(), RepoSyncConfig{}, cloneDir, "", "main", logger, event); err != nil {
		t.Fatalf("checkoutRemoteBranch() error = %v, want nil after stale lock recovery", err)
	}
	for _, p := range []string{indexLock, headLock} {
		if _, statErr := os.Lstat(p); !os.IsNotExist(statErr) {
			t.Fatalf("expected stale lock %s to be removed, stat err = %v", p, statErr)
		}
	}
	if got := runHostGit(t, cloneDir, "rev-parse", "HEAD"); got != wantSHA {
		t.Fatalf("HEAD = %s, want %s", got, wantSHA)
	}
	logOutput := logBuf.String()
	for _, wantLock := range []string{"lock_path=index.lock", "lock_path=HEAD.lock"} {
		if !strings.Contains(logOutput, wantLock) {
			t.Fatalf("expected %q in WARN log, got:\n%s", wantLock, logOutput)
		}
	}

	// Fresh index.lock must NOT be removed.
	seedLockFile(t, indexLock, 5*time.Second)
	if err := checkoutRemoteBranch(context.Background(), RepoSyncConfig{}, cloneDir, "", "main", nil, gitSyncLogEvent{}); err == nil {
		t.Fatal("checkoutRemoteBranch() error = nil, want failure for fresh index.lock")
	}
	if _, statErr := os.Lstat(indexLock); statErr != nil {
		t.Fatalf("fresh index.lock must remain intact, stat err = %v", statErr)
	}
}

func TestLinkedWorktreeResetRecoversStaleIndexLock(t *testing.T) {
	t.Parallel()

	_, _, cloneDir, _ := setupStaleLockTestRepo(t)
	wtDir := filepath.Join(t.TempDir(), "wt")
	runHostGit(t, cloneDir, "worktree", "add", "--detach", wtDir, "refs/remotes/origin/main")

	wtGitDir, ok := resolveGitDir(wtDir)
	if !ok {
		t.Fatalf("resolveGitDir(%q) = false, want true for linked worktree", wtDir)
	}
	indexLock := filepath.Join(wtGitDir, "index.lock")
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

func TestRecoverStaleGitLockParsesUnableToCreateFormats(t *testing.T) {
	t.Parallel()

	repoDir := t.TempDir()
	refLock := filepath.Join(repoDir, ".git", "refs", "remotes", "origin", "main.lock")
	probeLock := filepath.Join(repoDir, ".git", "refs", "eshu", "remote-head.lock")
	shallowLock := filepath.Join(repoDir, ".git", "shallow.lock")
	seedLockFile(t, refLock, staleGitLockMinAge+time.Minute)
	seedLockFile(t, probeLock, staleGitLockMinAge+time.Minute)
	seedLockFile(t, shallowLock, staleGitLockMinAge+time.Minute)

	errMsg := fmt.Sprintf(
		"error: cannot lock ref 'refs/remotes/origin/main': Unable to create '%s': File exists. "+
			"error: cannot lock ref 'refs/eshu/remote-head': Unable to create '%s': File exists.",
		refLock, probeLock,
	)
	if !recoverStaleGitLock(context.Background(), repoDir, errors.New(errMsg), nil, gitSyncLogEvent{}) {
		t.Fatal("recoverStaleGitLock() = false, want true for stale Unable to create errors")
	}
	for _, p := range []string{refLock, probeLock} {
		if _, statErr := os.Lstat(p); !os.IsNotExist(statErr) {
			t.Fatalf("expected %s to be removed, stat err = %v", p, statErr)
		}
	}

	// Verify shallow.lock + File exists fallback without Unable to create wrapper.
	if !recoverStaleGitLock(context.Background(), repoDir, errors.New("fatal: shallow.lock: File exists"), nil, gitSyncLogEvent{}) {
		t.Fatal("recoverStaleGitLock() = false, want true for shallow.lock + File exists")
	}
	if _, statErr := os.Lstat(shallowLock); !os.IsNotExist(statErr) {
		t.Fatalf("expected %s to be removed, stat err = %v", shallowLock, statErr)
	}

	// Pin Git 2.51+ batched ref-transaction error parsing independently of host git version.
	seedLockFile(t, refLock, staleGitLockMinAge+time.Minute)
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	event := gitSyncLogEventFor("github/acme/demo", 1, 1).withOperation("fetch")
	batchedErr := errors.New("error: fetching ref refs/remotes/origin/main failed: reference already exists")
	if !recoverStaleGitLock(context.Background(), repoDir, batchedErr, logger, event) {
		t.Fatal("recoverStaleGitLock() = false, want true for batched fetching ref error")
	}
	if _, statErr := os.Lstat(refLock); !os.IsNotExist(statErr) {
		t.Fatalf("expected %s to be removed for batched ref error, stat err = %v", refLock, statErr)
	}
	for _, want := range []string{"level=WARN", "git stale lock removed", "lock_path=refs/remotes/origin/main.lock", "lock_age_seconds="} {
		if !strings.Contains(logBuf.String(), want) {
			t.Fatalf("log output %q missing %q", logBuf.String(), want)
		}
	}
}

func TestRecoverStaleGitLockRejectsUnsafePaths(t *testing.T) {
	t.Parallel()

	staleAge := staleGitLockMinAge + 10*time.Minute

	t.Run("path traversal outside .git", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		repoDir := filepath.Join(root, "repo")
		if err := os.MkdirAll(filepath.Join(repoDir, ".git", "refs"), 0o750); err != nil {
			t.Fatal(err)
		}
		outsideLock := filepath.Join(root, "outside.lock")
		seedLockFile(t, outsideLock, staleAge)

		escaped := filepath.Join(repoDir, ".git", "refs", "..", "..", "..", "outside.lock")
		gitErr := fmt.Errorf("fatal: Unable to create '%s': File exists.", escaped)
		if recoverStaleGitLock(context.Background(), repoDir, gitErr, nil, gitSyncLogEvent{}) {
			t.Fatal("recoverStaleGitLock() = true for traversal path, want false")
		}
		if _, err := os.Lstat(outsideLock); err != nil {
			t.Fatalf("outside lock %s was touched: %v", outsideLock, err)
		}
	})

	t.Run("absolute path outside .git and sibling prefix dir", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		repoDir := filepath.Join(root, "repo")
		if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o750); err != nil {
			t.Fatal(err)
		}
		siblingLock := filepath.Join(repoDir, ".git-sibling", "main.lock")
		seedLockFile(t, siblingLock, staleAge)

		gitErr := fmt.Errorf("fatal: Unable to create '%s': File exists.", siblingLock)
		if recoverStaleGitLock(context.Background(), repoDir, gitErr, nil, gitSyncLogEvent{}) {
			t.Fatal("recoverStaleGitLock() = true for sibling .git-sibling path, want false")
		}
		if _, err := os.Lstat(siblingLock); err != nil {
			t.Fatalf("sibling lock %s was touched: %v", siblingLock, err)
		}
	})

	t.Run("non-lock file and bare .lock file inside .git", func(t *testing.T) {
		t.Parallel()
		repoDir := t.TempDir()
		headFile := filepath.Join(repoDir, ".git", "HEAD")
		bareLock := filepath.Join(repoDir, ".git", ".lock")
		seedLockFile(t, headFile, staleAge)
		seedLockFile(t, bareLock, staleAge)

		for _, target := range []string{headFile, bareLock} {
			gitErr := fmt.Errorf("fatal: Unable to create '%s': File exists.", target)
			if recoverStaleGitLock(context.Background(), repoDir, gitErr, nil, gitSyncLogEvent{}) {
				t.Fatalf("recoverStaleGitLock() = true for %s, want false", target)
			}
			if _, err := os.Lstat(target); err != nil {
				t.Fatalf("target %s must remain intact: %v", target, err)
			}
		}
	})

	t.Run("symlink lock file inside .git", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		repoDir := filepath.Join(root, "repo")
		if err := os.MkdirAll(filepath.Join(repoDir, ".git", "refs", "remotes", "origin"), 0o750); err != nil {
			t.Fatal(err)
		}
		outsideTarget := filepath.Join(root, "victim.lock")
		seedLockFile(t, outsideTarget, staleAge)
		symlinkLock := filepath.Join(repoDir, ".git", "refs", "remotes", "origin", "main.lock")
		if err := os.Symlink(outsideTarget, symlinkLock); err != nil {
			t.Fatalf("symlink: %v", err)
		}

		gitErr := fmt.Errorf("fatal: Unable to create '%s': File exists.", symlinkLock)
		if recoverStaleGitLock(context.Background(), repoDir, gitErr, nil, gitSyncLogEvent{}) {
			t.Fatal("recoverStaleGitLock() = true for symlink lock file, want false")
		}
		if _, err := os.Lstat(symlinkLock); err != nil {
			t.Fatalf("symlink %s was removed: %v", symlinkLock, err)
		}
		if _, err := os.Lstat(outsideTarget); err != nil {
			t.Fatalf("symlink target %s was removed: %v", outsideTarget, err)
		}
	})

	t.Run("symlink intermediate directory inside .git", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		repoDir := filepath.Join(root, "repo")
		if err := os.MkdirAll(filepath.Join(repoDir, ".git", "refs"), 0o750); err != nil {
			t.Fatal(err)
		}
		outsideDir := filepath.Join(root, "outside-refs")
		outsideLock := filepath.Join(outsideDir, "main.lock")
		seedLockFile(t, outsideLock, staleAge)
		symlinkDir := filepath.Join(repoDir, ".git", "refs", "evil")
		if err := os.Symlink(outsideDir, symlinkDir); err != nil {
			t.Fatalf("symlink dir: %v", err)
		}

		throughSymlink := filepath.Join(symlinkDir, "main.lock")
		gitErr := fmt.Errorf("fatal: Unable to create '%s': File exists.", throughSymlink)
		if recoverStaleGitLock(context.Background(), repoDir, gitErr, nil, gitSyncLogEvent{}) {
			t.Fatal("recoverStaleGitLock() = true for path through symlink dir, want false")
		}
		if _, err := os.Lstat(outsideLock); err != nil {
			t.Fatalf("outside target %s was removed through symlink dir: %v", outsideLock, err)
		}
	})

	t.Run("directory named .lock inside .git", func(t *testing.T) {
		t.Parallel()
		repoDir := t.TempDir()
		dirLock := filepath.Join(repoDir, ".git", "refs", "remotes", "origin", "dir.lock")
		if err := os.MkdirAll(dirLock, 0o750); err != nil {
			t.Fatal(err)
		}
		ts := time.Now().Add(-staleAge)
		if err := os.Chtimes(dirLock, ts, ts); err != nil {
			t.Fatal(err)
		}

		gitErr := fmt.Errorf("fatal: Unable to create '%s': File exists.", dirLock)
		if recoverStaleGitLock(context.Background(), repoDir, gitErr, nil, gitSyncLogEvent{}) {
			t.Fatal("recoverStaleGitLock() = true for directory lock, want false")
		}
		if _, err := os.Lstat(dirLock); err != nil {
			t.Fatalf("directory %s was removed: %v", dirLock, err)
		}
	})

	t.Run("symlinked .git directory", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		realGit := filepath.Join(root, "real-git")
		lockFile := filepath.Join(realGit, "shallow.lock")
		seedLockFile(t, lockFile, staleAge)

		repoDir := filepath.Join(root, "repo")
		if err := os.MkdirAll(repoDir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realGit, filepath.Join(repoDir, ".git")); err != nil {
			t.Fatal(err)
		}

		gitErr := fmt.Errorf("fatal: Unable to create '%s': File exists.", filepath.Join(repoDir, ".git", "shallow.lock"))
		if recoverStaleGitLock(context.Background(), repoDir, gitErr, nil, gitSyncLogEvent{}) {
			t.Fatal("recoverStaleGitLock() = true for symlinked .git, want false")
		}
		if _, err := os.Lstat(lockFile); err != nil {
			t.Fatalf("lock under symlinked .git was removed: %v", err)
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

	// Older lock owned by another process must stay untouched.
	olderRefLock := filepath.Join(repoDir, ".git", "refs", "heads", "main.lock")
	seedLockFile(t, olderRefLock, 2*time.Minute)

	// Non-lock ref file must stay untouched.
	regularRef := filepath.Join(repoDir, ".git", "refs", "remotes", "origin", "main")
	seedLockFile(t, regularRef, 1*time.Second)

	// Symlinked lock and symlinked refs subdir must never be followed or removed.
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
