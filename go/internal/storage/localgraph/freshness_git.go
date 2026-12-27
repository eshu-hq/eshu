// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func worktreeCleanMetaKey(worktreeID string) string {
	return "worktree_clean:" + worktreeID
}

func worktreeInProgressMetaKey(worktreeID string) string {
	return "worktree_in_progress:" + worktreeID
}

func upsertWorktreeInProgressTx(ctx context.Context, tx *sql.Tx, worktreeID string, inProgress bool) error {
	val := "0"
	if inProgress {
		val = "1"
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO meta(key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		worktreeInProgressMetaKey(worktreeID), val,
	); err != nil {
		return fmt.Errorf("upsert worktree in-progress flag: %w", err)
	}
	return nil
}

func (s *Store) isWorktreeIndexInProgress(ctx context.Context, worktreeID string) (bool, error) {
	var val string
	err := s.reader.QueryRowContext(
		ctx,
		`SELECT value FROM meta WHERE key = ?`,
		worktreeInProgressMetaKey(worktreeID),
	).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, s.wrapDBErr("read worktree in-progress flag", err)
	}
	return val == "1", nil
}

// isGitWorkingTreeClean reports whether resolvedRoot has zero dirty/untracked
// tracked-or-source files under `git status --porcelain=v1 -z`.
func isGitWorkingTreeClean(ctx context.Context, resolvedRoot string) bool {
	if strings.TrimSpace(resolvedRoot) == "" {
		return false
	}
	cmdCtx, cancel := context.WithTimeout(ctx, gitCommandTimeout)
	defer cancel()

	// #nosec G204 -- invokes fixed git binary with -C resolvedRoot and literal status flags.
	cmd := exec.CommandContext(cmdCtx, "git", "-C", resolvedRoot, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	cmd.Env = cleanGitEnv(os.Environ())
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	for _, entry := range parseGitStatusPorcelainZ(out) {
		for _, rel := range entry.paths() {
			if hasPrunedDirSegment(rel) {
				continue
			}
			if _, _, ok := classifySourceFile(rel); ok {
				return false
			}
		}
	}
	return true
}

func upsertWorktreeCleanFlagTx(ctx context.Context, tx *sql.Tx, worktreeID string, clean bool) error {
	val := "0"
	if clean {
		val = "1"
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO meta(key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		worktreeCleanMetaKey(worktreeID), val,
	); err != nil {
		return fmt.Errorf("upsert worktree clean flag: %w", err)
	}
	return nil
}

func (s *Store) wasIndexedTreeClean(ctx context.Context, worktreeID string) (bool, error) {
	var val string
	err := s.reader.QueryRowContext(
		ctx,
		`SELECT value FROM meta WHERE key = ?`,
		worktreeCleanMetaKey(worktreeID),
	).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, s.wrapDBErr("read worktree clean flag", err)
	}
	return val == "1", nil
}

type gitStatusEntry struct {
	xy      string
	path    string
	oldPath string
}

func (e gitStatusEntry) paths() []string {
	if e.oldPath != "" && e.oldPath != e.path {
		return []string{e.oldPath, e.path}
	}
	if e.path == "" {
		return nil
	}
	return []string{e.path}
}

func parseGitStatusPorcelainZ(raw []byte) []gitStatusEntry {
	if len(raw) == 0 {
		return nil
	}
	tokens := strings.Split(string(raw), "\x00")
	var entries []gitStatusEntry
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if len(tok) < 4 {
			continue
		}
		xy := tok[:2]
		curPath := filepath.ToSlash(tok[3:])
		entry := gitStatusEntry{
			xy:   xy,
			path: curPath,
		}
		if (xy[0] == 'R' || xy[0] == 'C' || xy[1] == 'R' || xy[1] == 'C') && i+1 < len(tokens) {
			i++
			entry.oldPath = filepath.ToSlash(tokens[i])
		}
		entries = append(entries, entry)
	}
	return entries
}

func hasPrunedDirSegment(relPath string) bool {
	parts := strings.Split(filepath.ToSlash(relPath), "/")
	for i := 0; i < len(parts)-1; i++ {
		if isPrunedDirName(parts[i]) {
			return true
		}
	}
	return false
}

// checkGitFreshness uses `git status --porcelain=v1 -z` (O(dirty files)) ONLY
// when indexedHead == currentHead and the tree was clean when indexed. If the
// index was built over a dirty tree, it returns handled=false so CheckFreshness
// falls back to full stat/hash verification (preventing false "fresh" after
// reverting or deleting a previously indexed dirty file).
func (s *Store) checkGitFreshness(
	ctx context.Context,
	worktreeID, resolvedRoot, indexedHead, currentHead string,
) (FreshnessReport, bool, error) {
	if indexedHead != currentHead {
		return FreshnessReport{
			State:          "stale",
			IndexedHeadSHA: indexedHead,
			CurrentHeadSHA: currentHead,
			Reason:         "git HEAD moved since last index",
		}, true, nil
	}

	wasClean, err := s.wasIndexedTreeClean(ctx, worktreeID)
	if err != nil {
		return FreshnessReport{}, false, err
	}
	if !wasClean {
		return FreshnessReport{}, false, nil
	}

	cmdCtx, cancel := context.WithTimeout(ctx, gitCommandTimeout)
	defer cancel()

	// #nosec G204 -- invokes fixed git binary with -C resolvedRoot and literal status flags.
	cmd := exec.CommandContext(cmdCtx, "git", "-C", resolvedRoot, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	cmd.Env = cleanGitEnv(os.Environ())
	out, err := cmd.Output()
	if err != nil {
		return FreshnessReport{}, false, fmt.Errorf("git status freshness check: %w", err)
	}

	entries := parseGitStatusPorcelainZ(out)
	seenPaths := make(map[string]struct{}, len(entries))
	changedCount := 0
	deletedCount := 0

	for _, entry := range entries {
		for _, rel := range entry.paths() {
			if rel == "" || hasPrunedDirSegment(rel) {
				continue
			}
			if _, dup := seenPaths[rel]; dup {
				continue
			}
			seenPaths[rel] = struct{}{}
			if _, _, ok := classifySourceFile(rel); !ok {
				continue
			}

			changed, deleted, checkErr := s.classifyDirtyGitFile(ctx, worktreeID, resolvedRoot, rel, entry)
			if checkErr != nil {
				return FreshnessReport{}, false, checkErr
			}
			if deleted {
				deletedCount++
			} else if changed {
				changedCount++
			}
		}
	}

	report := FreshnessReport{
		State:          "fresh",
		IndexedHeadSHA: indexedHead,
		CurrentHeadSHA: currentHead,
		ChangedFiles:   changedCount,
		DeletedFiles:   deletedCount,
	}
	if changedCount > 0 || deletedCount > 0 {
		report.State = "stale"
		report.Reason = fmt.Sprintf("%d changed and %d deleted file(s) since last index", changedCount, deletedCount)
	}
	return report, true, nil
}

func (s *Store) classifyDirtyGitFile(
	ctx context.Context,
	worktreeID, resolvedRoot, rel string,
	entry gitStatusEntry,
) (changed bool, deleted bool, err error) {
	absPath := filepath.Join(resolvedRoot, filepath.FromSlash(rel))
	info, statErr := os.Stat(absPath)
	isDeleted := errors.Is(statErr, os.ErrNotExist) ||
		(rel == entry.oldPath) ||
		(rel == entry.path && strings.Contains(entry.xy, "D"))
	if isDeleted {
		var existing string
		qErr := s.reader.QueryRowContext(
			ctx,
			`SELECT content_hash FROM files WHERE worktree_id = ? AND path = ?`,
			worktreeID, rel,
		).Scan(&existing)
		if qErr == nil {
			return false, true, nil
		}
		if errors.Is(qErr, sql.ErrNoRows) {
			return false, false, nil
		}
		return false, false, s.wrapDBErr("check deleted git file", qErr)
	}
	if statErr != nil || info.IsDir() || info.Size() > defaultMaxFileBytes {
		return false, false, nil
	}

	var prevHash string
	var prevSize, prevMtime int64
	qErr := s.reader.QueryRowContext(
		ctx,
		`SELECT content_hash, size_bytes, mtime_ns FROM files WHERE worktree_id = ? AND path = ?`,
		worktreeID, rel,
	).Scan(&prevHash, &prevSize, &prevMtime)
	if errors.Is(qErr, sql.ErrNoRows) {
		return true, false, nil
	}
	if qErr != nil {
		return false, false, s.wrapDBErr("query indexed file freshness", qErr)
	}
	if prevSize == info.Size() && prevMtime == info.ModTime().UnixNano() {
		return false, false, nil
	}
	h, hErr := hashFileSHA256(absPath)
	if hErr != nil {
		return false, false, nil
	}
	return h != prevHash, false, nil
}
