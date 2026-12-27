// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"fmt"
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
	parseBatchSize      = 500
	resolveBatchSize    = 500
	racyGitWindow       = 2 * time.Second
)

type discoveredFile struct {
	RelPath     string
	AbsPath     string
	ContentHash string
	Language    string
	Extractor   string
	SizeBytes   int64
	MtimeNS     int64
}

type indexedFileStat struct {
	ContentHash string
	SizeBytes   int64
	MtimeNS     int64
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

	existingStats, err := s.loadIndexedFileStats(ctx, id.WorktreeID)
	if err != nil {
		return IndexStats{}, err
	}

	changed, deleted, unchanged, hashSkipped, err := hashAndPartitionFiles(
		ctx, discovered, existingStats, opts.Full, workers, started,
	)
	if err != nil {
		return IndexStats{}, err
	}
	changedModules := computeChangedModules(discovered, existingStats)

	headSHA := currentGitHeadSHA(ctx, id.WorktreeRoot)
	cleanTree := headSHA != "" && isGitWorkingTreeClean(ctx, id.WorktreeRoot)
	indexedAt := time.Now().UTC().Format(time.RFC3339)

	var stats IndexStats
	stats.WorktreeID = id.WorktreeID
	stats.HeadSHA = headSHA
	stats.FilesScanned = len(discovered)
	stats.FilesSkipped = skipped + len(unchanged) + hashSkipped
	stats.FilesDeleted = len(deleted)
	stats.FullRebuild = opts.Full

	if len(changed) == 0 && len(deleted) == 0 {
		if err := s.touchWorktreeMetadata(ctx, id, headSHA, indexedAt, cleanTree); err != nil {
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

	isColdOrFull := opts.Full || len(existingStats) == 0
	txRes, err := s.applyIncrementalTx(
		ctx, id, headSHA, indexedAt, cleanTree, deleted, changed, changedModules, workers, isColdOrFull,
	)
	if err != nil {
		return IndexStats{}, err
	}

	stats.FilesIndexed = len(changed)
	stats.AffectedFiles = txRes.affectedCount
	stats.NodesTotal = txRes.nodesTotal
	stats.EdgesTotal = txRes.edgesTotal
	stats.Duration = time.Since(started)
	stats.DurationMS = stats.Duration.Milliseconds()

	s.recordIndexMetrics(stats, txRes.goASTCount, txRes.lexicalCount)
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
		if err != nil || absPath == worktreeRoot {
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
		if infoErr != nil || info.Size() > maxFileBytes {
			skipped++
			return nil
		}

		files = append(files, discoveredFile{
			RelPath:   relPath,
			AbsPath:   absPath,
			Language:  lang,
			Extractor: extractor,
			SizeBytes: info.Size(),
			MtimeNS:   info.ModTime().UnixNano(),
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

func hashAndPartitionFiles(
	ctx context.Context,
	discovered []discoveredFile,
	existing map[string]indexedFileStat,
	full bool,
	workers int,
	now time.Time,
) (changed []discoveredFile, deleted []string, unchanged []string, hashSkipped int, err error) {
	seen := make(map[string]struct{}, len(discovered))
	needHashIdx := make([]int, 0, len(discovered))

	for i := range discovered {
		f := &discovered[i]
		seen[f.RelPath] = struct{}{}
		prev, ok := existing[f.RelPath]
		if !full && ok && prev.MtimeNS > 0 && prev.SizeBytes == f.SizeBytes && prev.MtimeNS == f.MtimeNS {
			mtime := time.Unix(0, f.MtimeNS)
			if now.Sub(mtime) >= racyGitWindow {
				f.ContentHash = prev.ContentHash
				unchanged = append(unchanged, f.RelPath)
				continue
			}
		}
		needHashIdx = append(needHashIdx, i)
	}

	if len(needHashIdx) > 0 {
		hashErrs := hashFilesParallel(ctx, discovered, needHashIdx, workers)
		for pos, idx := range needHashIdx {
			if hashErrs[pos] != nil {
				if ctx.Err() != nil {
					return nil, nil, nil, 0, fmt.Errorf("hash cancelled: %w", ctx.Err())
				}
				hashSkipped++
				continue
			}
			f := discovered[idx]
			prev, ok := existing[f.RelPath]
			if full || !ok || prev.ContentHash != f.ContentHash {
				changed = append(changed, f)
			} else {
				unchanged = append(unchanged, f.RelPath)
			}
		}
	}

	for prevPath := range existing {
		if _, ok := seen[prevPath]; !ok {
			deleted = append(deleted, prevPath)
		}
	}
	sort.Strings(deleted)
	sort.Strings(unchanged)
	return changed, deleted, unchanged, hashSkipped, nil
}

func computeChangedModules(
	discovered []discoveredFile,
	existing map[string]indexedFileStat,
) []string {
	oldMods := make(map[string]struct{})
	for p := range existing {
		oldMods[relativeModulePath(p)] = struct{}{}
	}
	newMods := make(map[string]struct{})
	for _, f := range discovered {
		newMods[relativeModulePath(f.RelPath)] = struct{}{}
	}

	changed := make(map[string]struct{})
	for m := range newMods {
		if _, ok := oldMods[m]; !ok && m != "" && m != "." {
			changed[m] = struct{}{}
		}
	}
	for m := range oldMods {
		if _, ok := newMods[m]; !ok && m != "" && m != "." {
			changed[m] = struct{}{}
		}
	}
	return sortedMapKeys(changed)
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
				ef := extractFileContent(f.RelPath, f.ContentHash, f.Language, f.Extractor, src)
				ef.MtimeNS = f.MtimeNS
				results[idx] = ef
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

func (s *Store) loadIndexedFileStats(ctx context.Context, worktreeID string) (map[string]indexedFileStat, error) {
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT path, content_hash, size_bytes, mtime_ns FROM files WHERE worktree_id = ?`,
		worktreeID,
	)
	if err != nil {
		return nil, s.wrapDBErr("load indexed file stats", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	out := make(map[string]indexedFileStat)
	for rows.Next() {
		var p string
		var st indexedFileStat
		if scanErr := rows.Scan(&p, &st.ContentHash, &st.SizeBytes, &st.MtimeNS); scanErr != nil {
			return nil, s.wrapDBErr("scan indexed file stat", scanErr)
		}
		out[p] = st
	}
	if err := rows.Err(); err != nil {
		return nil, s.wrapDBErr("iterate indexed file stats", err)
	}
	return out, nil
}

func (s *Store) touchWorktreeMetadata(
	ctx context.Context,
	id WorktreeIdentity,
	headSHA, indexedAt string,
	cleanTree bool,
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
	if err := upsertWorktreeCleanFlagTx(ctx, tx, id.WorktreeID, cleanTree); err != nil {
		return s.wrapDBErr("upsert worktree clean flag", err)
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
