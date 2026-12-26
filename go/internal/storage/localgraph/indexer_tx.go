// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"database/sql"
	"fmt"
)

func (s *Store) applyIncrementalTx(
	ctx context.Context,
	id WorktreeIdentity,
	headSHA, indexedAt string,
	deletedPaths []string,
	parsed []extractedFile,
	structureChanged bool,
) (affectedCount, nodesTotal, edgesTotal int, err error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, 0, s.wrapDBErr("begin incremental index tx", err)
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
		return 0, 0, 0, s.wrapDBErr("upsert worktree row", err)
	}

	changedPaths := make([]string, len(parsed))
	for i, f := range parsed {
		changedPaths[i] = f.Path
	}

	removedOrChanged := make([]string, 0, len(deletedPaths)+len(changedPaths))
	removedOrChanged = append(removedOrChanged, deletedPaths...)
	removedOrChanged = append(removedOrChanged, changedPaths...)

	affectedNamesSet, err := queryNodeNamesForPaths(ctx, tx, id.WorktreeID, removedOrChanged)
	if err != nil {
		return 0, 0, 0, s.wrapDBErr("query prior node names", err)
	}
	for _, f := range parsed {
		for _, n := range f.Nodes {
			affectedNamesSet[n.Name] = struct{}{}
		}
	}

	if err := deleteFilesByPaths(ctx, tx, id.WorktreeID, removedOrChanged); err != nil {
		return 0, 0, 0, s.wrapDBErr("delete stale files", err)
	}
	if err := insertParsedFiles(ctx, tx, id.WorktreeID, indexedAt, parsed); err != nil {
		return 0, 0, 0, s.wrapDBErr("insert parsed files", err)
	}

	affectedCallers, err := findAffectedCallerPaths(
		ctx, tx, id.WorktreeID, changedPaths, affectedNamesSet, structureChanged,
	)
	if err != nil {
		return 0, 0, 0, s.wrapDBErr("find affected caller paths", err)
	}

	if err := reResolveEdgesForPaths(ctx, tx, id.WorktreeID, affectedCallers); err != nil {
		return 0, 0, 0, s.wrapDBErr("re-resolve edges", err)
	}

	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes WHERE worktree_id = ?`, id.WorktreeID).Scan(&nodesTotal); err != nil {
		return 0, 0, 0, s.wrapDBErr("count nodes in tx", err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM edges WHERE worktree_id = ?`, id.WorktreeID).Scan(&edgesTotal); err != nil {
		return 0, 0, 0, s.wrapDBErr("count edges in tx", err)
	}

	if err := tx.Commit(); err != nil {
		return 0, 0, 0, s.wrapDBErr("commit incremental index tx", err)
	}
	return len(affectedCallers), nodesTotal, edgesTotal, nil
}

func queryNodeNamesForPaths(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID string,
	paths []string,
) (map[string]struct{}, error) {
	names := make(map[string]struct{})
	for _, chunk := range chunkStrings(paths, sqlInChunkSize) {
		query, args := buildInQuery(
			`SELECT DISTINCT name FROM nodes WHERE worktree_id = ? AND path IN (%s)`,
			worktreeID, chunk,
		)
		if err := scanStringsIntoSet(ctx, tx, query, args, names); err != nil {
			return nil, err
		}
	}
	return names, nil
}

func deleteFilesByPaths(ctx context.Context, tx *sql.Tx, worktreeID string, paths []string) error {
	for _, chunk := range chunkStrings(paths, sqlInChunkSize) {
		query, args := buildInQuery(
			`DELETE FROM files WHERE worktree_id = ? AND path IN (%s)`,
			worktreeID, chunk,
		)
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("delete files chunk: %w", err)
		}
	}
	return nil
}

func insertParsedFiles(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID, indexedAt string,
	parsed []extractedFile,
) error {
	if len(parsed) == 0 {
		return nil
	}

	fileStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO files(worktree_id, path, content_hash, language, extractor, line_count, size_bytes, indexed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return fmt.Errorf("prepare insert file: %w", err)
	}
	defer func() {
		_ = fileStmt.Close()
	}()

	nodeStmt, err := tx.PrepareContext(ctx, `
		INSERT INTO nodes(
			worktree_id, uid, path, name, qualified, kind, language, extractor,
			exported, is_test, start_line, end_line, signature, receiver, module_path, content_hash
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return fmt.Errorf("prepare insert node: %w", err)
	}
	defer func() {
		_ = nodeStmt.Close()
	}()

	refStmt, err := tx.PrepareContext(ctx, `
		INSERT OR IGNORE INTO raw_refs(
			worktree_id, source_uid, source_path, edge_kind, target_name, qualifier, line
		) VALUES (?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return fmt.Errorf("prepare insert raw_ref: %w", err)
	}
	defer func() {
		_ = refStmt.Close()
	}()

	for _, f := range parsed {
		if _, err := fileStmt.ExecContext(
			ctx,
			worktreeID, f.Path, f.ContentHash, f.Language, f.Extractor,
			f.LineCount, f.SizeBytes, indexedAt,
		); err != nil {
			return fmt.Errorf("insert file %q: %w", f.Path, err)
		}

		for _, n := range f.Nodes {
			if _, err := nodeStmt.ExecContext(
				ctx,
				worktreeID, n.UID, n.Path, n.Name, n.Qualified, n.Kind, n.Language, n.Extractor,
				boolToInt(n.Exported), boolToInt(n.IsTest), n.StartLine, n.EndLine,
				n.Signature, n.Receiver, n.ModulePath, f.ContentHash,
			); err != nil {
				return fmt.Errorf("insert node %q: %w", n.UID, err)
			}
		}

		for _, r := range f.RawRefs {
			if _, err := refStmt.ExecContext(
				ctx,
				worktreeID, r.SourceUID, r.SourcePath, r.EdgeKind,
				r.TargetName, r.Qualifier, r.Line,
			); err != nil {
				return fmt.Errorf("insert raw_ref %q -> %q: %w", r.SourceUID, r.TargetName, err)
			}
		}
	}
	return nil
}

func findAffectedCallerPaths(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID string,
	changedPaths []string,
	affectedNamesSet map[string]struct{},
	structureChanged bool,
) ([]string, error) {
	callerSet := make(map[string]struct{}, len(changedPaths))
	for _, p := range changedPaths {
		callerSet[p] = struct{}{}
	}

	affectedNames := sortedMapKeys(affectedNamesSet)
	for _, chunk := range chunkStrings(affectedNames, sqlInChunkSize) {
		query, args := buildInQuery(
			`SELECT DISTINCT source_path FROM raw_refs WHERE worktree_id = ? AND target_name IN (%s)`,
			worktreeID, chunk,
		)
		if err := scanStringsIntoSet(ctx, tx, query, args, callerSet); err != nil {
			return nil, err
		}
	}

	if structureChanged {
		if err := scanStringsIntoSet(
			ctx,
			tx,
			`SELECT DISTINCT source_path FROM raw_refs WHERE worktree_id = ? AND edge_kind = ?`,
			[]any{worktreeID, EdgeKindImports},
			callerSet,
		); err != nil {
			return nil, err
		}
	}

	return sortedMapKeys(callerSet), nil
}

func reResolveEdgesForPaths(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID string,
	callerPaths []string,
) error {
	if len(callerPaths) == 0 {
		return nil
	}

	for _, chunk := range chunkStrings(callerPaths, sqlInChunkSize) {
		query, args := buildInQuery(
			`DELETE FROM edges WHERE worktree_id = ? AND source_path IN (%s)`,
			worktreeID, chunk,
		)
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("delete old edges chunk: %w", err)
		}
	}

	fileMeta, err := loadFileResolveMeta(ctx, tx, worktreeID, callerPaths)
	if err != nil {
		return err
	}
	refsByPath, targetNamesSet, err := loadRawRefsForPaths(ctx, tx, worktreeID, callerPaths)
	if err != nil {
		return err
	}
	rctx, err := loadResolveContext(ctx, tx, worktreeID, sortedMapKeys(targetNamesSet))
	if err != nil {
		return err
	}

	edgeStmt, err := tx.PrepareContext(ctx, `
		INSERT OR IGNORE INTO edges(
			worktree_id, source_uid, target_uid, edge_kind, source_path, line, resolution_method
		) VALUES (?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return fmt.Errorf("prepare insert edge: %w", err)
	}
	defer func() {
		_ = edgeStmt.Close()
	}()

	for _, relPath := range callerPaths {
		meta, ok := fileMeta[relPath]
		if !ok {
			continue
		}
		refs := refsByPath[relPath]
		if len(refs) == 0 {
			continue
		}
		edges := resolveFileRawRefs(meta, refs, rctx)
		for _, e := range edges {
			if _, err := edgeStmt.ExecContext(
				ctx,
				worktreeID, e.SourceUID, e.TargetUID, e.EdgeKind,
				e.SourcePath, e.Line, e.ResolutionMethod,
			); err != nil {
				return fmt.Errorf("insert edge %q -> %q: %w", e.SourceUID, e.TargetUID, err)
			}
		}
	}
	return nil
}
