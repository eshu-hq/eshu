// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	log "github.com/eshu-hq/eshu/go/pkg/log"
)

const (
	staleGitLockMinAge = 5 * time.Minute

	// gitLockClockSlack is how far before an attempt's start a lock's mtime may
	// fall and still count as that attempt's: filesystems with coarse timestamps
	// round a lock created just after the start down.
	gitLockClockSlack = 2 * time.Second

	maxStaleGitLockRecoveries = 3

	maxGitDirPointerBytes = 4096
)

var (
	// unableToCreateGitLockPattern matches git's untranslated (LC_ALL=C) lock
	// creation errors across fetch, checkout, reset, symbolic-ref, and shallow
	// updates (e.g. "Unable to create '/repo/.git/refs/remotes/origin/main.lock': File exists.").
	unableToCreateGitLockPattern = regexp.MustCompile(`(?i)unable to create '([^']+)':\s*file exists`)

	// fetchingRefExistsPattern matches git 2.51+ batched ref-transaction fetch
	// errors when a stale ref lock blocks updating a ref
	// (e.g. "error: fetching ref refs/remotes/origin/main failed: reference already exists").
	fetchingRefExistsPattern = regexp.MustCompile(`fetching ref (refs/\S+) failed:\s*reference already exists`)
)

// runWithStaleGitLockRecovery runs a git write command and, when it fails due
// to a stale lock file under the repository's git dir, removes the stale
// lock(s) and retries up to maxStaleGitLockRecoveries times.
func runWithStaleGitLockRecovery(
	ctx context.Context,
	repoPath string,
	logger *slog.Logger,
	event gitSyncLogEvent,
	run func() error,
) error {
	err := run()
	for attempt := 0; err != nil && attempt < maxStaleGitLockRecoveries; attempt++ {
		if ctx.Err() != nil {
			return err
		}
		if !recoverStaleGitLock(ctx, repoPath, err, logger, event) {
			return err
		}
		err = run()
	}
	return err
}

// recoverStaleGitLock inspects gitErr for git lock-file contention errors,
// validates that each candidate lock is an existing regular .lock file strictly
// contained inside repoPath's git dir with no symlink components, removes every
// candidate at least staleGitLockMinAge old, and logs a WARN for each removed
// lock. It returns true if at least one stale lock file was removed.
func recoverStaleGitLock(
	ctx context.Context,
	repoPath string,
	gitErr error,
	logger *slog.Logger,
	event gitSyncLogEvent,
) bool {
	if gitErr == nil {
		return false
	}
	gitDir, ok := resolveGitDir(repoPath)
	if !ok {
		return false
	}
	candidates := extractGitLockPaths(gitDir, gitErr.Error())
	if len(candidates) == 0 {
		return false
	}

	removedAny := false
	for _, candidate := range candidates {
		fullPath, relPath, info, valid := resolveValidatedGitLockPath(repoPath, gitDir, candidate)
		if !valid {
			continue
		}
		age := time.Since(info.ModTime())
		if age < staleGitLockMinAge {
			continue
		}
		if err := os.Remove(fullPath); err != nil {
			continue
		}
		removedAny = true
		logStaleGitLockRemoved(ctx, logger, event, repoPath, relPath, age)
	}
	return removedAny
}

// removeKilledAttemptGitLocks is the owner-dead path of lock recovery. The
// retry loop calls it between a failed fetch attempt and its retry: the
// attempt's process group is gone (a deadline kill is SIGKILL, so git cannot
// clean up its own locks), and any .lock file created since the attempt started
// under .git/ (top-level locks such as shallow.lock, index.lock, HEAD.lock,
// packed-refs.lock, and ref locks under .git/refs/**/*.lock) is its leftover.
// Any older lock belongs to another process and is left untouched for the
// stale-age rule.
func removeKilledAttemptGitLocks(repoPath string, attemptStarted time.Time) error {
	gitDir, ok := resolveGitDir(repoPath)
	if !ok {
		return nil
	}
	cutoff := attemptStarted.Add(-gitLockClockSlack)
	var errs []error

	removeIfOwnedByKilledAttempt := func(lockPath string) {
		info, statErr := os.Lstat(lockPath)
		if statErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return
		}
		if info.ModTime().Before(cutoff) {
			return
		}
		if err := os.Remove(lockPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, fmt.Errorf("remove %s: %w", lockPath, err))
		}
	}

	if entries, err := os.ReadDir(gitDir); err == nil {
		for _, entry := range entries {
			name := entry.Name()
			if !isGitLockFilename(name) {
				continue
			}
			removeIfOwnedByKilledAttempt(filepath.Join(gitDir, name))
		}
	}

	refsDir := filepath.Join(gitDir, "refs")
	if info, err := os.Lstat(refsDir); err == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir() {
		_ = filepath.WalkDir(refsDir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if !isGitLockFilename(d.Name()) {
				return nil
			}
			removeIfOwnedByKilledAttempt(path)
			return nil
		})
	}

	return errors.Join(errs...)
}

func extractGitLockPaths(gitDir string, errMsg string) []string {
	var candidates []string
	seen := make(map[string]struct{})
	add := func(path string) {
		path = strings.TrimSpace(path)
		if path == "" {
			return
		}
		if _, ok := seen[path]; ok {
			return
		}
		seen[path] = struct{}{}
		candidates = append(candidates, path)
	}

	for _, match := range unableToCreateGitLockPattern.FindAllStringSubmatch(errMsg, -1) {
		if len(match) > 1 {
			add(match[1])
		}
	}
	for _, match := range fetchingRefExistsPattern.FindAllStringSubmatch(errMsg, -1) {
		if len(match) > 1 {
			add(filepath.Join(gitDir, filepath.FromSlash(match[1])+".lock"))
		}
	}
	if strings.Contains(errMsg, "shallow.lock") && strings.Contains(errMsg, "File exists") {
		add(filepath.Join(gitDir, "shallow.lock"))
	}
	return candidates
}

// resolveGitDir resolves the non-symlink git metadata directory for repoPath,
// supporting both standard checkouts (.git directory) and linked worktrees
// (.git regular file containing a gitdir pointer).
func resolveGitDir(repoPath string) (string, bool) {
	if strings.TrimSpace(repoPath) == "" {
		return "", false
	}
	absRepo, err := filepath.Abs(repoPath)
	if err != nil {
		return "", false
	}
	dotGit := filepath.Join(absRepo, ".git")
	info, err := os.Lstat(dotGit)
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		return "", false
	}
	if info.IsDir() {
		return dotGit, true
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxGitDirPointerBytes {
		return "", false
	}
	data, err := os.ReadFile(dotGit) // #nosec G304 -- dotGit is <repoPath>/.git verified via Lstat as a bounded regular file
	if err != nil {
		return "", false
	}
	target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	if !ok {
		return "", false
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return "", false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(absRepo, target)
	}
	target = filepath.Clean(target)
	targetInfo, err := os.Lstat(target) // #nosec G703 -- target is read from git's .git worktree pointer file and only Lstat'd to verify a non-symlink directory
	if err != nil || targetInfo.Mode()&os.ModeSymlink != 0 || !targetInfo.IsDir() {
		return "", false
	}
	return target, true
}

// resolveValidatedGitLockPath verifies that candidate refers to an existing
// regular .lock file strictly inside gitDir with no symlink component at or
// below gitDir.
func resolveValidatedGitLockPath(
	repoPath string,
	gitDir string,
	candidate string,
) (fullPath string, relPath string, info os.FileInfo, ok bool) {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return "", "", nil, false
	}
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(repoPath, candidate)
	}
	absCandidate, err := filepath.Abs(candidate)
	if err != nil {
		return "", "", nil, false
	}
	cleanCandidate := filepath.Clean(absCandidate)
	if !isGitLockFilename(filepath.Base(cleanCandidate)) {
		return "", "", nil, false
	}

	rel, inside := strictRelInsideDir(gitDir, cleanCandidate)
	if !inside {
		if realGitDir, evalErr := filepath.EvalSymlinks(gitDir); evalErr == nil && realGitDir != gitDir {
			rel, inside = strictRelInsideDir(realGitDir, cleanCandidate)
		}
	}
	if !inside {
		return "", "", nil, false
	}

	parts := strings.Split(rel, string(filepath.Separator))
	current := gitDir
	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", "", nil, false
		}
		current = filepath.Join(current, part)
		fi, statErr := os.Lstat(current)
		if statErr != nil || fi.Mode()&os.ModeSymlink != 0 {
			return "", "", nil, false
		}
		if i == len(parts)-1 {
			if !fi.Mode().IsRegular() {
				return "", "", nil, false
			}
			return current, rel, fi, true
		}
		if !fi.IsDir() {
			return "", "", nil, false
		}
	}
	return "", "", nil, false
}

func strictRelInsideDir(baseDir string, targetPath string) (string, bool) {
	rel, err := filepath.Rel(baseDir, targetPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return rel, true
}

func isGitLockFilename(name string) bool {
	return strings.HasSuffix(name, ".lock") && name != ".lock"
}

func logStaleGitLockRemoved(
	ctx context.Context,
	logger *slog.Logger,
	event gitSyncLogEvent,
	repoPath string,
	relLockPath string,
	age time.Duration,
) {
	if logger == nil {
		return
	}
	attrs := []any{
		log.CollectorKind("git"),
		slog.String("lock_path", filepath.ToSlash(relLockPath)),
		slog.Float64("lock_age_seconds", age.Seconds()),
	}
	if event.RepositoryID != "" {
		attrs = append(attrs, log.RepositoryID(event.RepositoryID))
	} else if repoPath != "" {
		attrs = append(attrs, log.RepoPath(repoPath))
	}
	if event.Operation != "" {
		attrs = append(attrs, log.Operation(event.Operation))
	}
	if event.Branch != "" {
		attrs = append(attrs, slog.String("branch", event.Branch))
	}
	logger.WarnContext(ctx, "git stale lock removed", attrs...)
}
