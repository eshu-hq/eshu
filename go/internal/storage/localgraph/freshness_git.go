// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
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
	cleaned := strings.TrimPrefix(path.Clean(filepath.ToSlash(relPath)), "./")
	parts := strings.Split(cleaned, "/")
	for i := 0; i < len(parts)-1; i++ {
		if isPrunedDirPath(strings.Join(parts[:i+1], "/")) {
			return true
		}
	}
	return false
}

// UnsupportedFilesMetaKey names the SQLite meta row holding the JSON-encoded
// UnsupportedFileSummary for worktreeID.
func UnsupportedFilesMetaKey(worktreeID string) string {
	return "unsupported_files:" + worktreeID
}

// SkippedFileBlockersMetaKey names the SQLite meta row holding the
// JSON-encoded []SkippedFileBlocker slice for worktreeID.
func SkippedFileBlockersMetaKey(worktreeID string) string {
	return "skipped_file_blockers:" + worktreeID
}

// LoadUnsupportedFiles reads the persisted unsupported-file summary for
// worktreeID from SQLite meta. A missing row returns an empty summary with a
// non-nil map; malformed JSON fails closed with an error.
func (s *Store) LoadUnsupportedFiles(ctx context.Context, worktreeID string) (UnsupportedFileSummary, error) {
	if err := ctx.Err(); err != nil {
		return UnsupportedFileSummary{}, fmt.Errorf("load unsupported files: %w", err)
	}
	key := UnsupportedFilesMetaKey(worktreeID)
	var raw string
	err := s.reader.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return UnsupportedFileSummary{ByExtension: map[string]int{}}, nil
	}
	if err != nil {
		return UnsupportedFileSummary{}, s.wrapDBErr("load unsupported files", err)
	}
	var summary UnsupportedFileSummary
	if jsonErr := json.Unmarshal([]byte(raw), &summary); jsonErr != nil {
		return UnsupportedFileSummary{}, fmt.Errorf("unmarshal unsupported files %q: %w", key, jsonErr)
	}
	if summary.ByExtension == nil {
		summary.ByExtension = map[string]int{}
	}
	return summary, nil
}

// LoadSkippedFileBlockers reads the persisted skipped-source-file blockers for
// worktreeID from SQLite meta. A missing row returns an empty non-nil slice;
// malformed JSON fails closed with an error.
func (s *Store) LoadSkippedFileBlockers(ctx context.Context, worktreeID string) ([]SkippedFileBlocker, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("load skipped file blockers: %w", err)
	}
	key := SkippedFileBlockersMetaKey(worktreeID)
	var raw string
	err := s.reader.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return []SkippedFileBlocker{}, nil
	}
	if err != nil {
		return nil, s.wrapDBErr("load skipped file blockers", err)
	}
	var blockers []SkippedFileBlocker
	if jsonErr := json.Unmarshal([]byte(raw), &blockers); jsonErr != nil {
		return nil, fmt.Errorf("unmarshal skipped file blockers %q: %w", key, jsonErr)
	}
	if blockers == nil {
		blockers = []SkippedFileBlocker{}
	}
	return blockers, nil
}

func normalizeUnsupportedFileSummary(summary UnsupportedFileSummary) UnsupportedFileSummary {
	byExt := make(map[string]int, len(summary.ByExtension))
	total := 0
	for ext, count := range summary.ByExtension {
		if count > 0 {
			byExt[ext] = count
			total += count
		}
	}
	return UnsupportedFileSummary{
		Total:       total,
		ByExtension: byExt,
	}
}

func upsertUnsupportedFilesTx(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID string,
	summary UnsupportedFileSummary,
) error {
	encoded, err := json.Marshal(normalizeUnsupportedFileSummary(summary))
	if err != nil {
		return fmt.Errorf("marshal unsupported files: %w", err)
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO meta(key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		UnsupportedFilesMetaKey(worktreeID), string(encoded),
	); err != nil {
		return fmt.Errorf("upsert unsupported files meta: %w", err)
	}
	return nil
}

func upsertSkippedFileBlockersTx(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID string,
	blockers []SkippedFileBlocker,
) error {
	normalized := mergeSkippedFileBlockers(blockers, nil)
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return fmt.Errorf("marshal skipped file blockers: %w", err)
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO meta(key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		SkippedFileBlockersMetaKey(worktreeID), string(encoded),
	); err != nil {
		return fmt.Errorf("upsert skipped file blockers meta: %w", err)
	}
	return nil
}

// mergeSkippedFileBlockers returns a non-nil, Path-deduplicated, sorted union
// of two blocker slices so skipped_file_blockers and skipped_files stay 1:1.
func mergeSkippedFileBlockers(a, b []SkippedFileBlocker) []SkippedFileBlocker {
	byPath := make(map[string]SkippedFileBlocker, len(a)+len(b))
	for _, blk := range a {
		if _, exists := byPath[blk.Path]; !exists {
			byPath[blk.Path] = blk
		}
	}
	for _, blk := range b {
		if _, exists := byPath[blk.Path]; !exists {
			byPath[blk.Path] = blk
		}
	}
	out := make([]SkippedFileBlocker, 0, len(byPath))
	for _, blk := range byPath {
		out = append(out, blk)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		if out[i].BlockerKind != out[j].BlockerKind {
			return out[i].BlockerKind < out[j].BlockerKind
		}
		return out[i].Detail < out[j].Detail
	})
	return out
}

func skippedBlockerPaths(blockers []SkippedFileBlocker) []string {
	paths := make([]string, len(blockers))
	for i, blk := range blockers {
		paths[i] = blk.Path
	}
	return paths
}
