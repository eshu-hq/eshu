// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
)

func loadFileResolveMeta(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID string,
	paths []string,
) (map[string]fileResolveMeta, error) {
	out := make(map[string]fileResolveMeta, len(paths))
	for _, chunk := range chunkStrings(paths, sqlInChunkSize) {
		query, args := buildInQuery(
			`SELECT path, language, extractor FROM files WHERE worktree_id = ? AND path IN (%s)`,
			worktreeID, chunk,
		)
		if err := queryFileMetaChunk(ctx, tx, query, args, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func queryFileMetaChunk(
	ctx context.Context,
	tx *sql.Tx,
	query string,
	args []any,
	out map[string]fileResolveMeta,
) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("query file meta: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()
	for rows.Next() {
		var relPath, language, extractor string
		if scanErr := rows.Scan(&relPath, &language, &extractor); scanErr != nil {
			return fmt.Errorf("scan file meta: %w", scanErr)
		}
		out[relPath] = fileResolveMeta{
			Path:       relPath,
			Language:   language,
			Extractor:  extractor,
			ModulePath: relativeModulePath(relPath),
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate file meta: %w", err)
	}
	return nil
}

func loadRawRefsForPaths(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID string,
	paths []string,
) (map[string][]extractedRawRef, map[string]struct{}, error) {
	byPath := make(map[string][]extractedRawRef, len(paths))
	targetNames := make(map[string]struct{})
	for _, chunk := range chunkStrings(paths, sqlInChunkSize) {
		query, args := buildInQuery(
			`SELECT source_uid, source_path, edge_kind, target_name, qualifier, line
			 FROM raw_refs
			 WHERE worktree_id = ? AND source_path IN (%s)
			 ORDER BY source_path ASC, source_uid ASC, edge_kind ASC, target_name ASC, qualifier ASC, line ASC`,
			worktreeID, chunk,
		)
		if err := queryRawRefsChunk(ctx, tx, query, args, byPath, targetNames); err != nil {
			return nil, nil, err
		}
	}
	return byPath, targetNames, nil
}

func queryRawRefsChunk(
	ctx context.Context,
	tx *sql.Tx,
	query string,
	args []any,
	byPath map[string][]extractedRawRef,
	targetNames map[string]struct{},
) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("query raw_refs: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()
	for rows.Next() {
		var r extractedRawRef
		if scanErr := rows.Scan(
			&r.SourceUID, &r.SourcePath, &r.EdgeKind,
			&r.TargetName, &r.Qualifier, &r.Line,
		); scanErr != nil {
			return fmt.Errorf("scan raw_ref: %w", scanErr)
		}
		byPath[r.SourcePath] = append(byPath[r.SourcePath], r)
		if r.EdgeKind != EdgeKindImports {
			targetNames[r.TargetName] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate raw_refs: %w", err)
	}
	return nil
}

func loadBaseResolveContext(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID string,
) (resolveContext, error) {
	rctx := resolveContext{
		indexedModules: make(map[string]map[string]struct{}),
		indexedFiles:   make(map[string]indexedFileEntry),
	}
	if err := loadIndexedFilesAndModules(ctx, tx, worktreeID, rctx.indexedFiles, rctx.indexedModules); err != nil {
		return resolveContext{}, err
	}
	initResolveIndexes(&rctx)
	return rctx, nil
}

func loadCandidatesForNames(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID string,
	targetNames []string,
) (map[string][]candidateNode, error) {
	byName := make(map[string][]candidateNode, len(targetNames))
	for _, chunk := range chunkStrings(targetNames, sqlInChunkSize) {
		query, args := buildInQuery(
			`SELECT uid, path, name, kind, language, exported, signature, receiver, module_path
			 FROM nodes
			 WHERE worktree_id = ? AND name IN (%s)
			 ORDER BY uid ASC`,
			worktreeID, chunk,
		)
		if err := queryCandidateNodesChunk(ctx, tx, query, args, byName); err != nil {
			return nil, err
		}
	}
	return byName, nil
}

func loadIndexedFilesAndModules(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID string,
	indexedFiles map[string]indexedFileEntry,
	indexedModules map[string]map[string]struct{},
) error {
	rows, err := tx.QueryContext(ctx, `SELECT path, language FROM files WHERE worktree_id = ?`, worktreeID)
	if err != nil {
		return fmt.Errorf("query indexed files: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()
	for rows.Next() {
		var relPath, language string
		if scanErr := rows.Scan(&relPath, &language); scanErr != nil {
			return fmt.Errorf("scan indexed file: %w", scanErr)
		}
		mod := relativeModulePath(relPath)
		indexedFiles[relPath] = indexedFileEntry{
			Path:       relPath,
			ModulePath: mod,
			Language:   language,
		}
		langs := indexedModules[mod]
		if langs == nil {
			langs = make(map[string]struct{})
			indexedModules[mod] = langs
		}
		langs[language] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate indexed files: %w", err)
	}
	return nil
}

func queryCandidateNodesChunk(
	ctx context.Context,
	tx *sql.Tx,
	query string,
	args []any,
	byName map[string][]candidateNode,
) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("query candidate nodes: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()
	for rows.Next() {
		var c candidateNode
		var exp int
		if scanErr := rows.Scan(
			&c.UID, &c.Path, &c.Name, &c.Kind, &c.Language, &exp, &c.Signature, &c.Receiver, &c.ModulePath,
		); scanErr != nil {
			return fmt.Errorf("scan candidate node: %w", scanErr)
		}
		c.Exported = exp != 0
		byName[c.Name] = append(byName[c.Name], c)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate candidate nodes: %w", err)
	}
	return nil
}

func scanStringsIntoSet(
	ctx context.Context,
	tx *sql.Tx,
	query string,
	args []any,
	out map[string]struct{},
) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("query string set: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()
	for rows.Next() {
		var val string
		if scanErr := rows.Scan(&val); scanErr != nil {
			return fmt.Errorf("scan string set value: %w", scanErr)
		}
		out[val] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate string set: %w", err)
	}
	return nil
}

func chunkStrings(items []string, size int) [][]string {
	if len(items) == 0 {
		return nil
	}
	if size <= 0 {
		size = sqlInChunkSize
	}
	chunks := make([][]string, 0, (len(items)+size-1)/size)
	for start := 0; start < len(items); start += size {
		end := min(len(items), start+size)
		chunks = append(chunks, items[start:end])
	}
	return chunks
}

func hashFilesParallel(
	ctx context.Context,
	discovered []discoveredFile,
	indices []int,
	workers int,
) []error {
	errs := make([]error, len(indices))
	if workers > len(indices) {
		workers = len(indices)
	}
	jobs := make(chan int, len(indices))
	for pos := range indices {
		jobs <- pos
	}
	close(jobs)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for pos := range jobs {
				if ctx.Err() != nil {
					errs[pos] = ctx.Err()
					return
				}
				idx := indices[pos]
				h, hErr := hashFileSHA256(discovered[idx].AbsPath)
				if hErr != nil {
					errs[pos] = hErr
					continue
				}
				discovered[idx].ContentHash = h
			}
		}()
	}
	wg.Wait()
	return errs
}

func hashFileSHA256(absPath string) (string, error) {
	// #nosec G304 -- absPath is discovered by walking the configured worktreeRoot.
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

func buildInQuery(format, firstArg string, items []string) (string, []any) {
	placeholders := strings.Repeat("?,", len(items))
	placeholders = strings.TrimSuffix(placeholders, ",")
	args := make([]any, 0, 1+len(items))
	args = append(args, firstArg)
	for _, item := range items {
		args = append(args, item)
	}
	return fmt.Sprintf(format, placeholders), args
}

func buildTwoArgInQuery(format, firstArg, secondArg string, items []string) (string, []any) {
	placeholders := strings.Repeat("?,", len(items))
	placeholders = strings.TrimSuffix(placeholders, ",")
	args := make([]any, 0, 2+len(items))
	args = append(args, firstArg, secondArg)
	for _, item := range items {
		args = append(args, item)
	}
	return fmt.Sprintf(format, placeholders), args
}

func queryEdgeCallerPathsTargetingPaths(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID string,
	targetPaths []string,
) (map[string]struct{}, error) {
	callers := make(map[string]struct{})
	for _, chunk := range chunkStrings(targetPaths, sqlInChunkSize) {
		query, args := buildTwoArgInQuery(
			`SELECT DISTINCT source_path
			 FROM edges
			 WHERE worktree_id = ?
			   AND target_uid IN (
			     SELECT uid FROM nodes WHERE worktree_id = ? AND path IN (%s)
			   )`,
			worktreeID, worktreeID, chunk,
		)
		if err := scanStringsIntoSet(ctx, tx, query, args, callers); err != nil {
			return nil, fmt.Errorf("query edge callers targeting paths: %w", err)
		}
	}
	return callers, nil
}

func mergeCallerPaths(base []string, extra map[string]struct{}, excluded []string) []string {
	if len(extra) == 0 {
		return base
	}
	drop := make(map[string]struct{}, len(excluded))
	for _, p := range excluded {
		drop[p] = struct{}{}
	}
	merged := make(map[string]struct{}, len(base)+len(extra))
	for _, p := range base {
		merged[p] = struct{}{}
	}
	for p := range extra {
		if _, skip := drop[p]; skip {
			continue
		}
		merged[p] = struct{}{}
	}
	return sortedMapKeys(merged)
}

func sortedMapKeys(m map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
