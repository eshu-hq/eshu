// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

type incrementalTxResult struct {
	affectedCount int
	nodesTotal    int
	edgesTotal    int
	counts        extractorCounts
}

// skippedFilesMetaKey names the meta row holding the JSON-encoded sorted
// list of source files skipped for size-cap or hash/read failures.
func skippedFilesMetaKey(worktreeID string) string { return "skipped_files:" + worktreeID }

// upsertSkippedFilesTx atomically replaces the skipped-files record for a
// worktree inside an existing write transaction.
func upsertSkippedFilesTx(ctx context.Context, tx *sql.Tx, worktreeID string, paths []string) error {
	sorted := make([]string, len(paths))
	copy(sorted, paths)
	sort.Strings(sorted)
	encoded, err := json.Marshal(sorted)
	if err != nil {
		return fmt.Errorf("marshal skipped files: %w", err)
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO meta(key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		skippedFilesMetaKey(worktreeID), string(encoded),
	); err != nil {
		return fmt.Errorf("upsert skipped files meta: %w", err)
	}
	return nil
}

func upsertWorktreeRowTx(
	ctx context.Context,
	tx *sql.Tx,
	id WorktreeIdentity,
	headSHA, indexedAt string,
) error {
	_, err := tx.ExecContext(
		ctx,
		`INSERT INTO worktrees(worktree_id, common_dir, worktree_root, head_sha, indexed_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(worktree_id) DO UPDATE SET
		   common_dir = excluded.common_dir,
		   worktree_root = excluded.worktree_root,
		   head_sha = excluded.head_sha,
		   indexed_at = excluded.indexed_at`,
		id.WorktreeID, id.CommonDir, id.WorktreeRoot, headSHA, indexedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert worktree row: %w", err)
	}
	return nil
}

func (s *Store) applyParsedSingleTx(
	ctx context.Context,
	tx *sql.Tx,
	id WorktreeIdentity,
	headSHA, indexedAt string,
	cleanTree bool,
	deletedPaths []string,
	changed []discoveredFile,
	parsed []extractedFile,
	changedModules []string,
	counts extractorCounts,
	isColdOrFull bool,
	skippedPaths []string,
) (incrementalTxResult, error) {
	if err := upsertWorktreeRowTx(ctx, tx, id, headSHA, indexedAt); err != nil {
		return incrementalTxResult{}, s.wrapDBErr("upsert worktree row", err)
	}

	changedPaths := make([]string, len(changed))
	for i, f := range changed {
		changedPaths[i] = f.RelPath
	}
	removedOrChanged := make([]string, 0, len(deletedPaths)+len(changedPaths))
	removedOrChanged = append(removedOrChanged, deletedPaths...)
	removedOrChanged = append(removedOrChanged, changedPaths...)

	var affectedNamesSet map[string]struct{}
	var priorEdgeCallers map[string]struct{}
	if !isColdOrFull {
		var qErr error
		affectedNamesSet, qErr = queryNodeNamesForPaths(ctx, tx, id.WorktreeID, removedOrChanged)
		if qErr != nil {
			return incrementalTxResult{}, s.wrapDBErr("query prior node names", qErr)
		}
		priorEdgeCallers, qErr = queryEdgeCallerPathsTargetingPaths(ctx, tx, id.WorktreeID, removedOrChanged)
		if qErr != nil {
			return incrementalTxResult{}, s.wrapDBErr("query prior edge callers", qErr)
		}
		if err := deleteFilesByPaths(ctx, tx, id.WorktreeID, removedOrChanged); err != nil {
			return incrementalTxResult{}, s.wrapDBErr("delete stale files", err)
		}
		for _, f := range parsed {
			for _, n := range f.Nodes {
				affectedNamesSet[n.Name] = struct{}{}
			}
		}
	} else {
		affectedNamesSet = make(map[string]struct{})
		if _, err := tx.ExecContext(ctx, `DELETE FROM files WHERE worktree_id = ?`, id.WorktreeID); err != nil {
			return incrementalTxResult{}, s.wrapDBErr("clear worktree files for full rebuild", err)
		}
	}

	if err := insertParsedFilesTx(ctx, tx, id.WorktreeID, indexedAt, parsed); err != nil {
		return incrementalTxResult{}, s.wrapDBErr("insert parsed files", err)
	}

	var affectedCallers []string
	var err error
	if isColdOrFull {
		affectedCallers = changedPaths
	} else {
		affectedCallers, err = findAffectedCallerPaths(
			ctx, tx, id.WorktreeID, changedPaths, affectedNamesSet, changedModules,
		)
		if err != nil {
			return incrementalTxResult{}, s.wrapDBErr("find affected caller paths", err)
		}
		affectedCallers = mergeCallerPaths(affectedCallers, priorEdgeCallers, deletedPaths)
	}

	if err := reResolveEdgesForPaths(ctx, tx, id.WorktreeID, affectedCallers); err != nil {
		return incrementalTxResult{}, s.wrapDBErr("re-resolve edges", err)
	}

	invalidatedSCIP := make([]string, 0, len(removedOrChanged)+len(affectedCallers))
	invalidatedSCIP = append(invalidatedSCIP, removedOrChanged...)
	invalidatedSCIP = append(invalidatedSCIP, affectedCallers...)
	if err := pruneSCIPCoveredFilesTx(ctx, tx, id.WorktreeID, invalidatedSCIP, isColdOrFull); err != nil {
		return incrementalTxResult{}, s.wrapDBErr("prune scip covered files", err)
	}

	var res incrementalTxResult
	res.affectedCount = len(affectedCallers)
	res.counts = counts

	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes WHERE worktree_id = ?`, id.WorktreeID).Scan(&res.nodesTotal); err != nil {
		return incrementalTxResult{}, s.wrapDBErr("count nodes in tx", err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM edges WHERE worktree_id = ?`, id.WorktreeID).Scan(&res.edgesTotal); err != nil {
		return incrementalTxResult{}, s.wrapDBErr("count edges in tx", err)
	}

	if err := upsertWorktreeCleanFlagTx(ctx, tx, id.WorktreeID, cleanTree); err != nil {
		return incrementalTxResult{}, s.wrapDBErr("upsert worktree clean flag", err)
	}
	if err := upsertWorktreeInProgressTx(ctx, tx, id.WorktreeID, false); err != nil {
		return incrementalTxResult{}, s.wrapDBErr("clear worktree in-progress flag", err)
	}
	if err := upsertSkippedFilesTx(ctx, tx, id.WorktreeID, skippedPaths); err != nil {
		return incrementalTxResult{}, s.wrapDBErr("upsert skipped files", err)
	}
	return res, nil
}

func insertParsedFilesTx(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID, indexedAt string,
	parsed []extractedFile,
) error {
	if len(parsed) == 0 {
		return nil
	}

	fileStmt, nodeStmt, refStmt, rootStmt, err := prepareInsertStmts(ctx, tx)
	if err != nil {
		return err
	}
	defer func() {
		_ = rootStmt.Close()
		_ = refStmt.Close()
		_ = nodeStmt.Close()
		_ = fileStmt.Close()
	}()

	var worktreeRoot string
	err = tx.QueryRowContext(ctx, `SELECT worktree_root FROM worktrees WHERE worktree_id = ?`, worktreeID).Scan(&worktreeRoot)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("load worktree root: %w", err)
	}

	for _, f := range parsed {
		if insErr := insertOneParsedFile(ctx, fileStmt, nodeStmt, refStmt, rootStmt, worktreeID, worktreeRoot, indexedAt, f); insErr != nil {
			return insErr
		}
	}
	return nil
}

func prepareInsertStmts(ctx context.Context, tx *sql.Tx) (fileStmt, nodeStmt, refStmt, rootStmt *sql.Stmt, err error) {
	fileStmt, err = tx.PrepareContext(ctx, `
		INSERT INTO files(worktree_id, path, content_hash, language, extractor, line_count, size_bytes, mtime_ns, indexed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("prepare insert file: %w", err)
	}
	nodeStmt, err = tx.PrepareContext(ctx, `
		INSERT INTO nodes(
			worktree_id, uid, path, name, qualified, kind, language, extractor,
			exported, is_test, start_line, end_line, signature, receiver, module_path, content_hash
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		_ = fileStmt.Close()
		return nil, nil, nil, nil, fmt.Errorf("prepare insert node: %w", err)
	}
	refStmt, err = tx.PrepareContext(ctx, `
		INSERT OR IGNORE INTO raw_refs(
			worktree_id, source_uid, source_path, edge_kind, target_name, qualifier, line
		) VALUES (?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		_ = nodeStmt.Close()
		_ = fileStmt.Close()
		return nil, nil, nil, nil, fmt.Errorf("prepare insert raw_ref: %w", err)
	}
	rootStmt, err = tx.PrepareContext(ctx, `
		INSERT OR IGNORE INTO symbol_roots(
			worktree_id, uid, path, root_category, root_kind, framework, detail
		) VALUES (?, ?, ?, 'language_entrypoints', 'go.main_function', '', 'func main()')
	`)
	if err != nil {
		_ = refStmt.Close()
		_ = nodeStmt.Close()
		_ = fileStmt.Close()
		return nil, nil, nil, nil, fmt.Errorf("prepare insert go main root: %w", err)
	}
	return fileStmt, nodeStmt, refStmt, rootStmt, nil
}

func isZeroArgMainSignature(sig string) bool {
	norm := strings.Join(strings.Fields(sig), " ")
	norm = strings.ReplaceAll(norm, "( )", "()")
	return norm == "func main()" || strings.HasSuffix(norm, " func main()")
}

func isGoPackageMainFile(worktreeRoot, relPath string) bool {
	if worktreeRoot == "" || relPath == "" {
		return false
	}
	parsed, err := parser.ParseFile(token.NewFileSet(), filepath.Join(worktreeRoot, filepath.FromSlash(relPath)), nil, parser.PackageClauseOnly)
	return err == nil && parsed != nil && parsed.Name != nil && parsed.Name.Name == "main"
}

func insertOneParsedFile(
	ctx context.Context,
	fileStmt, nodeStmt, refStmt, rootStmt *sql.Stmt,
	worktreeID, worktreeRoot, indexedAt string,
	f extractedFile,
) error {
	if _, err := fileStmt.ExecContext(
		ctx,
		worktreeID, f.Path, f.ContentHash, f.Language, f.Extractor,
		f.LineCount, f.SizeBytes, f.MtimeNS, indexedAt,
	); err != nil {
		return fmt.Errorf("insert file %q: %w", f.Path, err)
	}
	isNonTestGoFile := f.Language == "go" && !strings.HasSuffix(f.Path, "_test.go")
	for _, n := range f.Nodes {
		if _, err := nodeStmt.ExecContext(
			ctx,
			worktreeID, n.UID, n.Path, n.Name, n.Qualified, n.Kind, n.Language, n.Extractor,
			boolToInt(n.Exported), boolToInt(n.IsTest), n.StartLine, n.EndLine,
			n.Signature, n.Receiver, n.ModulePath, f.ContentHash,
		); err != nil {
			return fmt.Errorf("insert node %q: %w", n.UID, err)
		}
		if isNonTestGoFile && !n.IsTest && n.Kind == "function" && n.Name == "main" && n.Receiver == "" && isZeroArgMainSignature(n.Signature) && isGoPackageMainFile(worktreeRoot, f.Path) {
			if _, err := rootStmt.ExecContext(ctx, worktreeID, n.UID, n.Path); err != nil {
				return fmt.Errorf("insert go main root %q: %w", n.UID, err)
			}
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
	return nil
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

func findAffectedCallerPaths(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID string,
	changedPaths []string,
	affectedNamesSet map[string]struct{},
	changedModules []string,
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

	if len(changedModules) > 0 {
		modSet := make(map[string]struct{}, len(changedModules))
		baseSet := make(map[string]struct{}, len(changedModules))
		for _, mod := range changedModules {
			modSet[mod] = struct{}{}
			if base := path.Base(mod); base != "" && base != "." {
				baseSet[base] = struct{}{}
			}
		}
		rows, err := tx.QueryContext(
			ctx,
			`SELECT source_path, target_name FROM raw_refs WHERE worktree_id = ? AND edge_kind = ?`,
			worktreeID, EdgeKindImports,
		)
		if err != nil {
			return nil, fmt.Errorf("query import raw_refs: %w", err)
		}
		defer func() {
			_ = rows.Close()
		}()
		for rows.Next() {
			var srcPath, targetName string
			if scanErr := rows.Scan(&srcPath, &targetName); scanErr != nil {
				return nil, fmt.Errorf("scan import raw_ref: %w", scanErr)
			}
			if _, ok := modSet[targetName]; ok {
				callerSet[srcPath] = struct{}{}
				continue
			}
			if _, ok := baseSet[path.Base(targetName)]; ok {
				callerSet[srcPath] = struct{}{}
			}
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate import raw_refs: %w", err)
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

	baseRctx, err := loadBaseResolveContext(ctx, tx, worktreeID)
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

	for _, batch := range chunkStrings(callerPaths, resolveBatchSize) {
		if err := reResolveBatch(ctx, tx, edgeStmt, worktreeID, batch, &baseRctx); err != nil {
			return err
		}
	}
	return nil
}

func reResolveBatch(
	ctx context.Context,
	tx *sql.Tx,
	edgeStmt *sql.Stmt,
	worktreeID string,
	batch []string,
	baseRctx *resolveContext,
) error {
	for _, chunk := range chunkStrings(batch, sqlInChunkSize) {
		query, args := buildInQuery(
			`DELETE FROM edges WHERE worktree_id = ? AND source_path IN (%s)`,
			worktreeID, chunk,
		)
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("delete old edges chunk: %w", err)
		}
	}

	fileMeta, err := loadFileResolveMeta(ctx, tx, worktreeID, batch)
	if err != nil {
		return err
	}
	refsByPath, targetNamesSet, err := loadRawRefsForPaths(ctx, tx, worktreeID, batch)
	if err != nil {
		return err
	}
	candsByName, err := loadCandidatesForNames(ctx, tx, worktreeID, sortedMapKeys(targetNamesSet))
	if err != nil {
		return err
	}
	baseRctx.candidatesByName = candsByName

	for _, relPath := range batch {
		meta, ok := fileMeta[relPath]
		if !ok {
			continue
		}
		refs := refsByPath[relPath]
		if len(refs) == 0 {
			continue
		}
		for _, e := range resolveFileRawRefs(meta, refs, *baseRctx) {
			if _, err := edgeStmt.ExecContext(
				ctx,
				worktreeID, e.SourceUID, e.TargetUID, e.EdgeKind,
				e.SourcePath, e.Line, e.ResolutionMethod,
			); err != nil {
				return fmt.Errorf("insert edge %q -> %q: %w", e.SourceUID, e.TargetUID, err)
			}
		}
	}
	baseRctx.candidatesByName = nil
	return nil
}
