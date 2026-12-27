// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"database/sql"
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
	resolveBatchSize    = 500
	racyGitWindow       = 2 * time.Second
)

var parseBatchSize = 500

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
	Extractor   string
	SizeBytes   int64
	MtimeNS     int64
}

type extractorCounts struct {
	goAST      int64
	treeSitter int64
	lexical    int64
}

// IndexWorktree performs an O(changed files) incremental (or full) index pass
// over opts.WorktreeRoot, parsing changed files outside SQLite write
// transactions and committing updates in short BEGIN IMMEDIATE transactions.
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

	discovered, skipped, capSkippedPaths, err := discoverWorkspaceFiles(ctx, id.WorktreeRoot, maxFileBytes)
	if err != nil {
		return IndexStats{}, err
	}

	existingStats, err := s.loadIndexedFileStats(ctx, id.WorktreeID)
	if err != nil {
		return IndexStats{}, err
	}
	inProgress, err := s.isWorktreeIndexInProgress(ctx, id.WorktreeID)
	if err != nil {
		return IndexStats{}, err
	}
	effectiveFull := opts.Full || inProgress

	changed, deleted, unchanged, hashSkipped, hashSkippedPaths, err := hashAndPartitionFiles(
		ctx, discovered, existingStats, effectiveFull, workers, started,
	)
	if err != nil {
		return IndexStats{}, err
	}
	// Only size-cap and hash/read skips count toward exactness: .gitignored
	// files are intentionally excluded from skipped_files (Arbiter Fork 4).
	skippedPaths := mergeSortedPaths(capSkippedPaths, hashSkippedPaths)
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
	stats.FullRebuild = effectiveFull

	if !inProgress && len(changed) == 0 && len(deleted) == 0 {
		if err := s.touchWorktreeMetadata(ctx, id, headSHA, indexedAt, cleanTree, skippedPaths); err != nil {
			return IndexStats{}, err
		}
		stats.NodesTotal, stats.EdgesTotal, err = s.countGraphTotals(ctx, id.WorktreeID)
		if err != nil {
			return IndexStats{}, err
		}
		stats.Duration = time.Since(started)
		stats.DurationMS = stats.Duration.Milliseconds()
		s.recordIndexMetrics(stats, extractorCounts{})
		if err := s.maybeAnalyzeGoAfterIndex(ctx, id.WorktreeRoot, &stats, opts.GoTypeCheck, opts.GoTypeCheckTimeout); err != nil {
			return IndexStats{}, err
		}
		return stats, nil
	}

	isColdOrFull := effectiveFull || len(existingStats) == 0
	txRes, err := s.applyIndexChanges(
		ctx, id, headSHA, indexedAt, cleanTree, deleted, changed, changedModules, workers, isColdOrFull, skippedPaths,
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

	parityProvenFiles := 0
	for _, f := range discovered {
		if IsTreeSitterParityProven(f.Language) {
			parityProvenFiles++
		}
	}

	s.recordIndexMetrics(stats, txRes.counts)
	s.logger.Info(
		"localgraph index complete",
		"worktree_id", stats.WorktreeID,
		"files_indexed", stats.FilesIndexed,
		"files_skipped", stats.FilesSkipped,
		"files_deleted", stats.FilesDeleted,
		"go_ast_files", txRes.counts.goAST,
		"tree_sitter_files", txRes.counts.treeSitter,
		"parity_proven_candidate_files", parityProvenFiles,
		"lexical_files", txRes.counts.lexical,
		"affected_files", stats.AffectedFiles,
		"nodes_total", stats.NodesTotal,
		"edges_total", stats.EdgesTotal,
		"duration_ms", stats.DurationMS,
	)
	if err := s.maybeAnalyzeGoAfterIndex(ctx, id.WorktreeRoot, &stats, opts.GoTypeCheck, opts.GoTypeCheckTimeout); err != nil {
		return IndexStats{}, err
	}
	return stats, nil
}

// discoverWorkspaceFiles walks the worktree and also returns the sorted
// relative paths skipped for size-cap or stat failures (never .gitignored
// paths) so exactness certification can fail closed on partial indexes.
func discoverWorkspaceFiles(
	ctx context.Context,
	worktreeRoot string,
	maxFileBytes int64,
) ([]discoveredFile, int, []string, error) {
	matcher := &gitignoreMatcher{}
	matcher.addRules(loadGitignoreFile(worktreeRoot, ""))

	var files []discoveredFile
	var capSkipped []string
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
			capSkipped = append(capSkipped, relPath)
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
		return nil, skipped, nil, fmt.Errorf("walk worktree %q: %w", worktreeRoot, walkErr)
	}

	sort.Slice(files, func(i, j int) bool {
		return files[i].RelPath < files[j].RelPath
	})
	sort.Strings(capSkipped)
	return files, skipped, capSkipped, nil
}

// hashAndPartitionFiles also reports paths whose hashing failed so the
// caller can persist them as exactness-relevant skipped source files.
func hashAndPartitionFiles(
	ctx context.Context,
	discovered []discoveredFile,
	existing map[string]indexedFileStat,
	full bool,
	workers int,
	now time.Time,
) (changed []discoveredFile, deleted []string, unchanged []string, hashSkipped int, hashSkippedPaths []string, err error) {
	seen := make(map[string]struct{}, len(discovered))
	needHashIdx := make([]int, 0, len(discovered))

	for i := range discovered {
		f := &discovered[i]
		seen[f.RelPath] = struct{}{}
		prev, ok := existing[f.RelPath]
		extractorChanged := ok && prev.Extractor != f.Extractor
		if !full && ok && !extractorChanged && prev.MtimeNS > 0 && prev.SizeBytes == f.SizeBytes && prev.MtimeNS == f.MtimeNS {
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
					return nil, nil, nil, 0, nil, fmt.Errorf("hash cancelled: %w", ctx.Err())
				}
				hashSkipped++
				hashSkippedPaths = append(hashSkippedPaths, discovered[idx].RelPath)
				continue
			}
			f := discovered[idx]
			prev, ok := existing[f.RelPath]
			extractorChanged := ok && prev.Extractor != f.Extractor
			if full || !ok || prev.ContentHash != f.ContentHash || extractorChanged {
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
	sort.Strings(hashSkippedPaths)
	return changed, deleted, unchanged, hashSkipped, hashSkippedPaths, nil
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
) ([]extractedFile, extractorCounts, error) {
	if len(changed) == 0 {
		return nil, extractorCounts{}, nil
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
				if hook := testBeforeParseFileHook; hook != nil {
					hook(f.RelPath)
				}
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

	var counts extractorCounts
	for i, err := range errs {
		if err != nil {
			return nil, extractorCounts{}, err
		}
		switch results[i].Extractor {
		case ExtractorGoAST:
			counts.goAST++
		case ExtractorTreeSitter:
			counts.treeSitter++
		default:
			counts.lexical++
		}
	}
	return results, counts, nil
}

func (s *Store) loadIndexedFileStats(ctx context.Context, worktreeID string) (map[string]indexedFileStat, error) {
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT path, content_hash, extractor, size_bytes, mtime_ns FROM files WHERE worktree_id = ?`,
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
		if scanErr := rows.Scan(&p, &st.ContentHash, &st.Extractor, &st.SizeBytes, &st.MtimeNS); scanErr != nil {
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
	skippedPaths []string,
) error {
	return s.runWriteTxWithRetry(ctx, "touch worktree tx", func(tx *sql.Tx) error {
		if err := upsertWorktreeRowTx(ctx, tx, id, headSHA, indexedAt); err != nil {
			return s.wrapDBErr("upsert worktree metadata", err)
		}
		if err := upsertWorktreeCleanFlagTx(ctx, tx, id.WorktreeID, cleanTree); err != nil {
			return s.wrapDBErr("upsert worktree clean flag", err)
		}
		if err := upsertSkippedFilesTx(ctx, tx, id.WorktreeID, skippedPaths); err != nil {
			return s.wrapDBErr("upsert skipped files", err)
		}
		return nil
	})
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

func (s *Store) recordIndexMetrics(stats IndexStats, counts extractorCounts) {
	s.indexRuns.Add(1)
	s.filesIndexed.Add(int64(stats.FilesIndexed))
	s.filesSkipped.Add(int64(stats.FilesSkipped))
	s.filesDeleted.Add(int64(stats.FilesDeleted))
	s.lastIndexMS.Store(stats.DurationMS)
	if counts.goAST > 0 {
		s.goASTFiles.Add(counts.goAST)
	}
	if counts.treeSitter > 0 {
		s.treeSitterFiles.Add(counts.treeSitter)
	}
	if counts.lexical > 0 {
		s.lexicalFiles.Add(counts.lexical)
	}
}
