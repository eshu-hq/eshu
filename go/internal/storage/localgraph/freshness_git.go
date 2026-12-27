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
