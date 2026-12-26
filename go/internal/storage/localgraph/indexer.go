// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultMaxFileBytes = int64(1 << 20) // 1 MiB
	maxWorkersCap       = 8
	sqlInChunkSize      = 400
)

type discoveredFile struct {
	RelPath     string
	AbsPath     string
	ContentHash string
	Language    string
	Extractor   string
	SizeBytes   int64
}

// IndexWorktree performs an O(changed files) incremental (or full) index pass
// over opts.WorktreeRoot inside a single BEGIN IMMEDIATE transaction.
func (s *Store) IndexWorktree(ctx context.Context, opts IndexOptions) (IndexStats, error) {
	started := time.Now()
	if err := ctx.Err(); err != nil {
		return IndexStats{}, fmt.Errorf("index worktree context cancelled: %w", err)
	}

	root := strings.TrimSpace(opts.WorktreeRoot)
	if root == "" {
		root = s.WorktreeRoot()
	}
	if root == "" {
		return IndexStats{}, fmt.Errorf("index worktree: empty worktree root")
	}

	id, err := ResolveWorktreeIdentity(root)
	if err != nil {
		return IndexStats{}, fmt.Errorf("resolve worktree identity: %w", err)
	}
	s.setWorktreeIdentity(id)

	maxFileBytes := opts.MaxFileBytes
	if maxFileBytes <= 0 {
		maxFileBytes = defaultMaxFileBytes
	}
	workers := opts.Workers
	if workers <= 0 {
		workers = min(max(1, runtime.GOMAXPROCS(0)), maxWorkersCap)
	} else if workers > maxWorkersCap {
		workers = maxWorkersCap
	}

	discovered, skipped, err := discoverWorkspaceFiles(ctx, id.WorktreeRoot, maxFileBytes)
	if err != nil {
		return IndexStats{}, err
	}

	existingHashes, err := s.loadIndexedFileHashes(ctx, id.WorktreeID)
	if err != nil {
		return IndexStats{}, err
	}

	changed, deleted, unchanged, hasNewFiles := partitionFiles(discovered, existingHashes, opts.Full)
	headSHA := currentGitHeadSHA(ctx, id.WorktreeRoot)
	indexedAt := time.Now().UTC().Format(time.RFC3339)

	var stats IndexStats
	stats.WorktreeID = id.WorktreeID
	stats.HeadSHA = headSHA
	stats.FilesScanned = len(discovered)
	stats.FilesSkipped = skipped + len(unchanged)
	stats.FilesDeleted = len(deleted)
	stats.FullRebuild = opts.Full

	if len(changed) == 0 && len(deleted) == 0 {
		if err := s.touchWorktreeMetadata(ctx, id, headSHA, indexedAt); err != nil {
			return IndexStats{}, err
		}
		stats.NodesTotal, stats.EdgesTotal, err = s.countGraphTotals(ctx, id.WorktreeID)
		if err != nil {
			return IndexStats{}, err
		}
		stats.Duration = time.Since(started)
		stats.DurationMS = stats.Duration.Milliseconds()
		s.recordIndexMetrics(stats, 0, 0)
		return stats, nil
	}

	parsed, goASTCount, lexicalCount, err := parseChangedFilesParallel(ctx, changed, workers)
	if err != nil {
		return IndexStats{}, err
	}

	affectedCount, nodesTotal, edgesTotal, err := s.applyIncrementalTx(
		ctx, id, headSHA, indexedAt, deleted, parsed, len(deleted) > 0 || hasNewFiles,
	)
	if err != nil {
		return IndexStats{}, err
	}

	stats.FilesIndexed = len(parsed)
	stats.AffectedFiles = affectedCount
	stats.NodesTotal = nodesTotal
	stats.EdgesTotal = edgesTotal
	stats.Duration = time.Since(started)
	stats.DurationMS = stats.Duration.Milliseconds()

	s.recordIndexMetrics(stats, goASTCount, lexicalCount)
	s.logger.Info(
		"localgraph index complete",
		"worktree_id", stats.WorktreeID,
		"files_indexed", stats.FilesIndexed,
		"files_skipped", stats.FilesSkipped,
		"files_deleted", stats.FilesDeleted,
		"affected_files", stats.AffectedFiles,
		"nodes_total", stats.NodesTotal,
		"edges_total", stats.EdgesTotal,
		"duration_ms", stats.DurationMS,
	)
	return stats, nil
}

func discoverWorkspaceFiles(
	ctx context.Context,
	worktreeRoot string,
	maxFileBytes int64,
) ([]discoveredFile, int, error) {
	matcher := &gitignoreMatcher{}
	matcher.addRules(loadGitignoreFile(worktreeRoot, ""))

	var files []discoveredFile
	skipped := 0

	walkErr := filepath.WalkDir(worktreeRoot, func(absPath string, d fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("walk cancelled: %w", ctxErr)
		}
		if err != nil {
			return nil
		}
		if absPath == worktreeRoot {
			return nil
		}

		relOS, relErr := filepath.Rel(worktreeRoot, absPath)
		if relErr != nil {
			return nil
		}
		relPath := filepath.ToSlash(relOS)

		if d.IsDir() {
			if isPrunedDirName(d.Name()) || matcher.isIgnored(relPath, true) {
				return filepath.SkipDir
			}
			matcher.addRules(loadGitignoreFile(worktreeRoot, relPath))
			return nil
		}

		if !d.Type().IsRegular() {
			return nil
		}
		if matcher.isIgnored(relPath, false) {
			skipped++
			return nil
		}

		lang, extractor, ok := classifySourceFile(relPath)
		if !ok {
			return nil
		}

		info, infoErr := d.Info()
		if infoErr != nil {
			skipped++
			return nil
		}
		if info.Size() > maxFileBytes {
			skipped++
			return nil
		}

		hash, hashErr := hashFileSHA256(absPath)
		if hashErr != nil {
			skipped++
			return nil
		}

		files = append(files, discoveredFile{
			RelPath:     relPath,
			AbsPath:     absPath,
			ContentHash: hash,
			Language:    lang,
			Extractor:   extractor,
			SizeBytes:   info.Size(),
		})
		return nil
	})
	if walkErr != nil {
		return nil, skipped, fmt.Errorf("walk worktree %q: %w", worktreeRoot, walkErr)
	}

	sort.Slice(files, func(i, j int) bool {
		return files[i].RelPath < files[j].RelPath
	})
	return files, skipped, nil
}

func hashFileSHA256(absPath string) (string, error) {
	f, err := os.Open(absPath)
	if err != nil {
		return "", fmt.Errorf("open %q: %w", absPath, err)
	}
	defer func() {
		_ = f.Close()
	}()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash %q: %w", absPath, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func partitionFiles(
	discovered []discoveredFile,
	existing map[string]string,
	full bool,
) (changed []discoveredFile, deleted []string, unchanged []string, hasNewFiles bool) {
	seen := make(map[string]struct{}, len(discovered))
	for _, f := range discovered {
		seen[f.RelPath] = struct{}{}
		prevHash, ok := existing[f.RelPath]
		if !ok {
			hasNewFiles = true
		}
		if full || !ok || prevHash != f.ContentHash {
			changed = append(changed, f)
		} else {
			unchanged = append(unchanged, f.RelPath)
		}
	}
	for prevPath := range existing {
		if _, ok := seen[prevPath]; !ok {
			deleted = append(deleted, prevPath)
		}
	}
	sort.Strings(deleted)
	sort.Strings(unchanged)
	return changed, deleted, unchanged, hasNewFiles
}

func parseChangedFilesParallel(
	ctx context.Context,
	changed []discoveredFile,
	workers int,
) ([]extractedFile, int64, int64, error) {
	if len(changed) == 0 {
		return nil, 0, 0, nil
	}
	if workers > len(changed) {
		workers = len(changed)
	}

	results := make([]extractedFile, len(changed))
	errs := make([]error, len(changed))
	jobs := make(chan int, len(changed))
	for i := range changed {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					errs[idx] = fmt.Errorf("parse cancelled: %w", ctx.Err())
					return
				}
				f := changed[idx]
				src, readErr := os.ReadFile(f.AbsPath)
				if readErr != nil {
					errs[idx] = fmt.Errorf("read %q: %w", f.RelPath, readErr)
					return
				}
				results[idx] = extractFileContent(f.RelPath, f.ContentHash, f.Language, f.Extractor, src)
			}
		}()
	}
	wg.Wait()

	var goASTCount, lexicalCount int64
	for i, err := range errs {
		if err != nil {
			return nil, 0, 0, err
		}
		if results[i].Extractor == ExtractorGoAST {
			goASTCount++
		} else {
			lexicalCount++
		}
	}
	return results, goASTCount, lexicalCount, nil
}

func (s *Store) loadIndexedFileHashes(ctx context.Context, worktreeID string) (map[string]string, error) {
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT path, content_hash FROM files WHERE worktree_id = ?`,
		worktreeID,
	)
	if err != nil {
		return nil, s.wrapDBErr("load indexed file hashes", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	out := make(map[string]string)
	for rows.Next() {
		var p, h string
		if scanErr := rows.Scan(&p, &h); scanErr != nil {
			return nil, s.wrapDBErr("scan indexed file hash", scanErr)
		}
		out[p] = h
	}
	if err := rows.Err(); err != nil {
		return nil, s.wrapDBErr("iterate indexed file hashes", err)
	}
	return out, nil
}

func (s *Store) touchWorktreeMetadata(
	ctx context.Context,
	id WorktreeIdentity,
	headSHA, indexedAt string,
) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return s.wrapDBErr("begin touch worktree tx", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO worktrees(worktree_id, common_dir, worktree_root, head_sha, indexed_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(worktree_id) DO UPDATE SET
		   common_dir = excluded.common_dir,
		   worktree_root = excluded.worktree_root,
		   head_sha = excluded.head_sha,
		   indexed_at = excluded.indexed_at`,
		id.WorktreeID, id.CommonDir, id.WorktreeRoot, headSHA, indexedAt,
	); err != nil {
		return s.wrapDBErr("upsert worktree metadata", err)
	}

	if err := tx.Commit(); err != nil {
		return s.wrapDBErr("commit touch worktree tx", err)
	}
	return nil
}

func (s *Store) countGraphTotals(ctx context.Context, worktreeID string) (nodes int, edges int, err error) {
	if err = s.reader.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM nodes WHERE worktree_id = ?`,
		worktreeID,
	).Scan(&nodes); err != nil {
		return 0, 0, s.wrapDBErr("count nodes", err)
	}
	if err = s.reader.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM edges WHERE worktree_id = ?`,
		worktreeID,
	).Scan(&edges); err != nil {
		return 0, 0, s.wrapDBErr("count edges", err)
	}
	return nodes, edges, nil
}

func (s *Store) recordIndexMetrics(stats IndexStats, goASTCount, lexicalCount int64) {
	s.indexRuns.Add(1)
	s.filesIndexed.Add(int64(stats.FilesIndexed))
	s.filesSkipped.Add(int64(stats.FilesSkipped))
	s.filesDeleted.Add(int64(stats.FilesDeleted))
	s.lastIndexMS.Store(stats.DurationMS)
	if goASTCount > 0 {
		s.goASTFiles.Add(goASTCount)
	}
	if lexicalCount > 0 {
		s.lexicalFiles.Add(lexicalCount)
	}
}
