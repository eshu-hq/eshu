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

// checkGitFreshness uses `git status --porcelain` (O(dirty files) via git's
// index stat cache) when indexedHead and currentHead are both known. It only
// handles the clean-HEAD match or quick dirty-file check; if a file was
// modified inside a dirty tree and already indexed at the exact same content
// hash, it verifies that hash directly against the files table.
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

	cmd := exec.CommandContext(ctx, "git", "-C", resolvedRoot, "status", "--porcelain", "--untracked-files=all")
	out, err := cmd.Output()
	if err != nil {
		return FreshnessReport{}, false, fmt.Errorf("git status freshness check: %w", err)
	}

	lines := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n")
	changedCount := 0
	deletedCount := 0

	for _, line := range lines {
		if len(line) < 4 {
			continue
		}
		xy := line[:2]
		rel := strings.TrimSpace(line[3:])
		if idx := strings.Index(rel, " -> "); idx >= 0 {
			rel = strings.TrimSpace(rel[idx+4:])
		}
		rel = strings.Trim(rel, `"`)
		rel = filepath.ToSlash(rel)
		if rel == "" {
			continue
		}
		if _, _, ok := classifySourceFile(rel); !ok {
			continue
		}

		absPath := filepath.Join(resolvedRoot, filepath.FromSlash(rel))
		info, statErr := os.Stat(absPath)
		if errors.Is(statErr, os.ErrNotExist) || strings.Contains(xy, "D") {
			var existing string
			qErr := s.reader.QueryRowContext(
				ctx,
				`SELECT content_hash FROM files WHERE worktree_id = ? AND path = ?`,
				worktreeID, rel,
			).Scan(&existing)
			if qErr == nil {
				deletedCount++
			}
			continue
		}
		if statErr != nil || info.IsDir() || info.Size() > defaultMaxFileBytes {
			continue
		}

		var prevHash string
		var prevSize, prevMtime int64
		qErr := s.reader.QueryRowContext(
			ctx,
			`SELECT content_hash, size_bytes, mtime_ns FROM files WHERE worktree_id = ? AND path = ?`,
			worktreeID, rel,
		).Scan(&prevHash, &prevSize, &prevMtime)
		if errors.Is(qErr, sql.ErrNoRows) {
			changedCount++
			continue
		}
		if qErr != nil {
			return FreshnessReport{}, false, fmt.Errorf("query indexed file %q: %w", rel, qErr)
		}
		if prevSize == info.Size() && prevMtime == info.ModTime().UnixNano() {
			continue
		}
		h, hErr := hashFileSHA256(absPath)
		if hErr != nil {
			continue
		}
		if h != prevHash {
			changedCount++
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
