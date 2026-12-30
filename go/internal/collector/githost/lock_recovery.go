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

// Stale git lock recovery invariants and trust boundaries:
//
//  1. Single-writer-per-checkout precondition: both the 5-minute stale-lock
//     removal path (recoverStaleGitLock) and the killed-attempt lock sweep
//     (removeKilledAttemptGitLocks) require that no concurrent live git writer
//     operates on the same checkout — or, for linked worktrees sharing a
//     commondir, on the owning repository's shared refs or packed-refs.
//     Removing a .lock file while another live git process holds it can corrupt
//     in-flight ref or index updates.
//  2. gitdir:/commondir containment trust boundary: resolveGitDirRoots trusts
//     only a managed checkout's non-symlink .git directory or regular .git
//     file containing a single-line "gitdir:" pointer (matching Git's own
//     repository discovery boundary). Symlinked .git or commondir pointer
//     files, oversized/multiline pointers, symlinked target directories, and
//     escaping paths fail closed. When a linked worktree gitdir contains a
//     commondir file, it is resolved relative to gitdir per
//     gitrepository-layout(5) and accepted as a secondary containment root
//     only for allowlisted shared locks (packed-refs.lock, config.lock,
//     shallow.lock, and refs/**/*.lock) when gitdir lies strictly under
//     <commondir>/worktrees/ with zero symlink hops. Any other path under
//     commondir (sibling worktrees/**, modules/**, logs/**, objects/**,
//     arbitrary top-level locks, or main-checkout per-worktree locks) is
//     rejected fail-closed.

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
	// creation errors across fetch, checkout, reset, symbolic-ref, pack-refs,
	// and shallow updates (e.g. "Unable to create '/repo/.git/refs/remotes/origin/main.lock': File exists.").
	unableToCreateGitLockPattern = regexp.MustCompile(`(?i)unable to create '([^']+)':\s*file exists`)

	// fetchingRefExistsPattern matches git 2.51+ batched ref-transaction fetch
	// errors when a stale ref lock blocks updating a ref
	// (e.g. "error: fetching ref refs/remotes/origin/main failed: reference already exists").
	fetchingRefExistsPattern = regexp.MustCompile(`fetching ref (refs/\S+) failed:\s*reference already exists`)
)

// gitDirRoots holds the validated containment roots for a checkout's git
// metadata. Standard checkouts populate only gitDir; linked worktrees also
// populate commonDir when <gitDir>/commondir validates as the owning common
// git directory containing worktrees/<id>.
type gitDirRoots struct {
	gitDir    string
	commonDir string
}

// runWithStaleGitLockRecovery runs a git write command and, when it fails due
// to a stale lock file under the repository's validated git dir (or linked
// worktree commondir), removes the stale lock(s) and retries up to
// maxStaleGitLockRecoveries times. Callers must uphold the
// single-writer-per-checkout precondition.
func runWithStaleGitLockRecovery(ctx context.Context, repoPath string, logger *slog.Logger, event gitSyncLogEvent, run func() error) error {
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
// contained inside repoPath's gitdir (or validated linked-worktree commondir
// for shared locks) with no symlink components, removes every candidate at
// least staleGitLockMinAge old, and logs a WARN for each removed lock. It
// assumes no concurrent live git writer operates on the checkout or its shared
// commondir and returns true if at least one stale lock file was removed.
func recoverStaleGitLock(ctx context.Context, repoPath string, gitErr error, logger *slog.Logger, event gitSyncLogEvent) bool {
	if gitErr == nil {
		return false
	}
	roots, ok := resolveGitDirRoots(repoPath)
	if !ok {
		return false
	}
	candidates := extractGitLockPaths(roots, gitErr.Error())
	if len(candidates) == 0 {
		return false
	}

	removedAny := false
	for _, candidate := range candidates {
		fullPath, relPath, info, valid := resolveValidatedGitLockPath(repoPath, roots, candidate)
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
// retry loop calls it between a failed fetch attempt and its retry under the
// single-writer-per-checkout precondition: the attempt's process group is gone
// (a deadline kill is SIGKILL, so git cannot clean up its own locks), and any
// .lock file created since the attempt started under gitdir (top-level locks
// such as index.lock, HEAD.lock, shallow.lock, and refs/**/*.lock) or, for
// linked worktrees, under validated commondir (shared top-level locks such as
// shallow.lock and packed-refs.lock, plus shared refs/**/*.lock) is its
// leftover. Older locks and sibling worktree locks are left untouched.
func removeKilledAttemptGitLocks(repoPath string, attemptStarted time.Time) error {
	roots, ok := resolveGitDirRoots(repoPath)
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

	sweepRoot := func(root string, sharedCommonDir bool) {
		if entries, err := os.ReadDir(root); err == nil {
			for _, entry := range entries {
				name := entry.Name()
				if !isGitLockFilename(name) || (sharedCommonDir && !isAllowedCommonDirLockRel(name)) {
					continue
				}
				removeIfOwnedByKilledAttempt(filepath.Join(root, name))
			}
		}

		refsDir := filepath.Join(root, "refs")
		if info, err := os.Lstat(refsDir); err == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir() {
			_ = filepath.WalkDir(refsDir, func(path string, d fs.DirEntry, walkErr error) error {
				if walkErr != nil || d.Type()&os.ModeSymlink != 0 || d.IsDir() || !isGitLockFilename(d.Name()) {
					return nil
				}
				removeIfOwnedByKilledAttempt(path)
				return nil
			})
		}
	}

	sweepRoot(roots.gitDir, false)
	if roots.commonDir != "" {
		sweepRoot(roots.commonDir, true)
	}

	return errors.Join(errs...)
}

func extractGitLockPaths(roots gitDirRoots, errMsg string) []string {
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
			refLockRel := filepath.FromSlash(match[1]) + ".lock"
			if roots.commonDir != "" {
				add(filepath.Join(roots.commonDir, refLockRel))
			}
			add(filepath.Join(roots.gitDir, refLockRel))
		}
	}
	if strings.Contains(errMsg, "shallow.lock") && strings.Contains(errMsg, "File exists") {
		if roots.commonDir != "" {
			add(filepath.Join(roots.commonDir, "shallow.lock"))
		}
		add(filepath.Join(roots.gitDir, "shallow.lock"))
	}
	return candidates
}

// resolveGitDirRoots resolves the non-symlink git metadata directory for
// repoPath and, for linked worktrees with a commondir file, validates
// commondir as a secondary containment root. Symlinked .git/commondir pointer
// files, symlinked target directories, and escaping commondir paths fail
// closed.
func resolveGitDirRoots(repoPath string) (gitDirRoots, bool) {
	if strings.TrimSpace(repoPath) == "" {
		return gitDirRoots{}, false
	}
	absRepo, err := filepath.Abs(repoPath)
	if err != nil {
		return gitDirRoots{}, false
	}
	dotGit := filepath.Join(absRepo, ".git")
	info, err := os.Lstat(dotGit)
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		return gitDirRoots{}, false
	}
	if info.IsDir() {
		return gitDirRoots{gitDir: dotGit}, true
	}
	line, ok := readSingleLinePointerFile(dotGit, info)
	if !ok {
		return gitDirRoots{}, false
	}
	target, hasPrefix := strings.CutPrefix(line, "gitdir:")
	if !hasPrefix {
		return gitDirRoots{}, false
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return gitDirRoots{}, false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(absRepo, target)
	}
	target = filepath.Clean(target)
	targetInfo, err := os.Lstat(target) // #nosec G703 -- target is read from git's .git worktree pointer file and only Lstat'd to verify a non-symlink directory
	if err != nil || targetInfo.Mode()&os.ModeSymlink != 0 || !targetInfo.IsDir() {
		return gitDirRoots{}, false
	}
	commonDir, ok := resolveValidatedCommonDir(target)
	if !ok {
		return gitDirRoots{}, false
	}
	return gitDirRoots{gitDir: target, commonDir: commonDir}, true
}

// resolveValidatedCommonDir resolves <gitDir>/commondir relative to gitDir per
// gitrepository-layout(5) when present. If commondir does not exist (for
// example, a standalone submodule gitdir), it returns ("", true). If commondir
// exists, it must be a bounded non-symlink regular file resolving to a
// non-symlink directory whose worktrees/ subtree strictly contains gitDir with
// zero symlink hops; otherwise it fails closed with ("", false).
func resolveValidatedCommonDir(gitDir string) (string, bool) {
	commonDirFile := filepath.Join(gitDir, "commondir")
	info, err := os.Lstat(commonDirFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", true
		}
		return "", false
	}
	raw, ok := readSingleLinePointerFile(commonDirFile, info)
	if !ok {
		return "", false
	}
	commonTarget := raw
	if !filepath.IsAbs(commonTarget) {
		commonTarget = filepath.Join(gitDir, commonTarget)
	}
	commonTarget = filepath.Clean(commonTarget)
	if commonTarget == gitDir {
		return "", true
	}
	commonInfo, err := os.Lstat(commonTarget) // #nosec G703 -- commonTarget is read from git's validated commondir pointer file and only Lstat'd to verify a non-symlink directory
	if err != nil || commonInfo.Mode()&os.ModeSymlink != 0 || !commonInfo.IsDir() {
		return "", false
	}
	worktreesDir := filepath.Join(commonTarget, "worktrees")
	rel, inside := strictRelInsideDir(worktreesDir, gitDir)
	if !inside {
		return "", false
	}
	chain := append([]string{"worktrees"}, strings.Split(rel, string(filepath.Separator))...)
	if !verifyNonSymlinkDirChain(commonTarget, chain) {
		return "", false
	}
	return commonTarget, true
}

func readSingleLinePointerFile(path string, info os.FileInfo) (string, bool) {
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxGitDirPointerBytes {
		return "", false
	}
	data, err := os.ReadFile(path) // #nosec G304 -- path is a git pointer file verified via Lstat as a bounded regular file
	if err != nil || len(data) == 0 || len(data) > maxGitDirPointerBytes {
		return "", false
	}
	val := strings.TrimSpace(string(data))
	if val == "" || strings.ContainsAny(val, "\r\n\x00") {
		return "", false
	}
	return val, true
}

func verifyNonSymlinkDirChain(baseDir string, parts []string) bool {
	current := baseDir
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return false
		}
		current = filepath.Join(current, part)
		fi, err := os.Lstat(current)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return false
		}
	}
	return true
}

// resolveValidatedGitLockPath verifies that candidate refers to an existing
// regular .lock file strictly inside either roots.gitDir or (for shared locks
// in a linked worktree) roots.commonDir, with no symlink component at or below
// the matched containment root.
func resolveValidatedGitLockPath(repoPath string, roots gitDirRoots, candidate string) (fullPath, relPath string, info os.FileInfo, ok bool) {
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

	if full, rel, fi, valid := validateLockInsideRoot(roots.gitDir, cleanCandidate, false); valid {
		return full, rel, fi, true
	}
	if roots.commonDir != "" {
		if full, rel, fi, valid := validateLockInsideRoot(roots.commonDir, cleanCandidate, true); valid {
			return full, rel, fi, true
		}
	}
	return "", "", nil, false
}

func validateLockInsideRoot(root, cleanCandidate string, sharedCommonDir bool) (fullPath, relPath string, info os.FileInfo, ok bool) {
	if root == "" {
		return "", "", nil, false
	}
	rel, inside := strictRelInsideDir(root, cleanCandidate)
	if !inside {
		if realRoot, evalErr := filepath.EvalSymlinks(root); evalErr == nil && realRoot != root {
			rel, inside = strictRelInsideDir(realRoot, cleanCandidate)
		}
	}
	if !inside || (sharedCommonDir && !isAllowedCommonDirLockRel(rel)) {
		return "", "", nil, false
	}

	parts := strings.Split(rel, string(filepath.Separator))
	current := root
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

func isAllowedCommonDirLockRel(rel string) bool {
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) == 0 {
		return false
	}
	if len(parts) == 1 {
		switch parts[0] {
		case "packed-refs.lock", "config.lock", "shallow.lock":
			return true
		default:
			return false
		}
	}
	return parts[0] == "refs" && isGitLockFilename(parts[len(parts)-1])
}

func strictRelInsideDir(baseDir, targetPath string) (string, bool) {
	rel, err := filepath.Rel(baseDir, targetPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return rel, true
}

func isGitLockFilename(name string) bool {
	return strings.HasSuffix(name, ".lock") && name != ".lock"
}

func logStaleGitLockRemoved(ctx context.Context, logger *slog.Logger, event gitSyncLogEvent, repoPath, relLockPath string, age time.Duration) {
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
