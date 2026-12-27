// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

type testSymbol struct {
	UID         string
	Path        string
	Name        string
	Qualified   string
	Kind        string
	Language    string
	Extractor   string
	Exported    bool
	IsTest      bool
	StartLine   int
	EndLine     int
	Signature   string
	Receiver    string
	ModulePath  string
	ContentHash string
}

type testTraversalHit struct {
	Symbol           testSymbol
	Depth            int
	ResolutionMethod string
	CallLine         int
}

type testStoreMetricsSnapshot struct {
	IndexRuns            int64
	FilesIndexed         int64
	FilesSkipped         int64
	FilesDeleted         int64
	BusyRetries          int64
	LastIndexMS          int64
	GoASTFiles           int64
	TreeSitterFiles      int64
	LexicalFiles         int64
	SCIPImports          int64
	SCIPFilesCovered     int64
	SCIPEdgesWritten     int64
	SCIPUnmatchedSymbols int64
}

func testWorktreeID(s *Store) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.worktreeID
}

func testStoreMetrics(s *Store) testStoreMetricsSnapshot {
	return testStoreMetricsSnapshot{
		IndexRuns:            s.indexRuns.Load(),
		FilesIndexed:         s.filesIndexed.Load(),
		FilesSkipped:         s.filesSkipped.Load(),
		FilesDeleted:         s.filesDeleted.Load(),
		BusyRetries:          s.busyRetries.Load(),
		LastIndexMS:          s.lastIndexMS.Load(),
		GoASTFiles:           s.goASTFiles.Load(),
		TreeSitterFiles:      s.treeSitterFiles.Load(),
		LexicalFiles:         s.lexicalFiles.Load(),
		SCIPImports:          s.scip.imports.Load(),
		SCIPFilesCovered:     s.scip.filesCovered.Load(),
		SCIPEdgesWritten:     s.scip.edgesWritten.Load(),
		SCIPUnmatchedSymbols: s.scip.unmatchedSymbols.Load(),
	}
}

func testMetaValue(ctx context.Context, s *Store, key string) (string, bool, error) {
	var val string
	err := s.reader.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return val, true, nil
}

func testGraphCounts(ctx context.Context, s *Store) (files, nodes, edges int, err error) {
	wid := testWorktreeID(s)
	if err = s.reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM files WHERE worktree_id = ?`, wid).Scan(&files); err != nil {
		return 0, 0, 0, err
	}
	if err = s.reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes WHERE worktree_id = ?`, wid).Scan(&nodes); err != nil {
		return 0, 0, 0, err
	}
	if err = s.reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM edges WHERE worktree_id = ?`, wid).Scan(&edges); err != nil {
		return 0, 0, 0, err
	}
	return files, nodes, edges, nil
}

func testFindSymbols(ctx context.Context, s *Store, symbol, language string) ([]testSymbol, error) {
	wid := testWorktreeID(s)
	where := []string{"worktree_id = ?"}
	args := []any{wid}
	if sym := strings.TrimSpace(symbol); sym != "" {
		where = append(where, `(name = ? OR qualified = ?)`)
		args = append(args, sym, sym)
	}
	if lang := strings.TrimSpace(language); lang != "" {
		where = append(where, `LOWER(language) = LOWER(?)`)
		args = append(args, lang)
	}

	// #nosec G202 -- test-only read-back query joining hardcoded predicates with ? placeholders.
	query := `
		SELECT uid, path, name, qualified, kind, language, extractor,
		       exported, is_test, start_line, end_line, signature, receiver, module_path, content_hash
		FROM nodes
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY exported DESC, path ASC, start_line ASC, uid ASC`

	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("testFindSymbols query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []testSymbol
	for rows.Next() {
		var rec testSymbol
		var exported, isTest int
		if err := rows.Scan(
			&rec.UID, &rec.Path, &rec.Name, &rec.Qualified, &rec.Kind, &rec.Language, &rec.Extractor,
			&exported, &isTest, &rec.StartLine, &rec.EndLine, &rec.Signature, &rec.Receiver, &rec.ModulePath, &rec.ContentHash,
		); err != nil {
			return nil, fmt.Errorf("testFindSymbols scan: %w", err)
		}
		rec.Exported = exported != 0
		rec.IsTest = isTest != 0
		out = append(out, rec)
	}
	return out, rows.Err()
}

func testGetCallers(ctx context.Context, s *Store, uid string, maxDepth int) ([]testTraversalHit, error) {
	return testWalkCalls(ctx, s, uid, true, maxDepth)
}

func testGetCallees(ctx context.Context, s *Store, uid string, maxDepth int) ([]testTraversalHit, error) {
	return testWalkCalls(ctx, s, uid, false, maxDepth)
}

func testWalkCalls(ctx context.Context, s *Store, uid string, upstream bool, maxDepth int) ([]testTraversalHit, error) {
	wid := testWorktreeID(s)
	if maxDepth <= 0 {
		maxDepth = 3
	}
	var cte string
	if upstream {
		cte = `
		WITH RECURSIVE walk(uid, depth, visited, via_method, call_line) AS (
			SELECT e.source_uid, 1, '|' || e.target_uid || '|' || e.source_uid || '|',
			       e.resolution_method, e.line
			FROM edges e
			WHERE e.worktree_id = ? AND e.edge_kind = 'CALLS' AND e.target_uid = ?
			  AND e.source_uid != e.target_uid
			UNION ALL
			SELECT e.source_uid, w.depth + 1, w.visited || e.source_uid || '|',
			       e.resolution_method, e.line
			FROM walk w
			CROSS JOIN edges e ON e.worktree_id = ? AND e.edge_kind = 'CALLS' AND e.target_uid = w.uid
			WHERE w.depth < ?
			  AND instr(w.visited, '|' || e.source_uid || '|') = 0
			ORDER BY 2 ASC
			LIMIT 4000
		)`
	} else {
		cte = `
		WITH RECURSIVE walk(uid, depth, visited, via_method, call_line) AS (
			SELECT e.target_uid, 1, '|' || e.source_uid || '|' || e.target_uid || '|',
			       e.resolution_method, e.line
			FROM edges e
			WHERE e.worktree_id = ? AND e.edge_kind = 'CALLS' AND e.source_uid = ?
			  AND e.target_uid != e.source_uid
			UNION ALL
			SELECT e.target_uid, w.depth + 1, w.visited || e.target_uid || '|',
			       e.resolution_method, e.line
			FROM walk w
			CROSS JOIN edges e ON e.worktree_id = ? AND e.edge_kind = 'CALLS' AND e.source_uid = w.uid
			WHERE w.depth < ?
			  AND instr(w.visited, '|' || e.target_uid || '|') = 0
			ORDER BY 2 ASC
			LIMIT 4000
		)`
	}

	// #nosec G202 -- test-only read-back query selecting from two hardcoded CTE literals.
	query := cte + `
		SELECT w.uid, MIN(w.depth) AS min_depth, w.via_method, w.call_line,
		       n.path, n.name, n.qualified, n.kind, n.language, n.extractor,
		       n.exported, n.is_test, n.start_line, n.end_line, n.signature,
		       n.receiver, n.module_path, n.content_hash
		FROM walk w
		JOIN nodes n ON n.worktree_id = ? AND n.uid = w.uid
		GROUP BY w.uid
		ORDER BY min_depth ASC, n.path ASC, n.start_line ASC, w.uid ASC`

	rows, err := s.reader.QueryContext(ctx, query, wid, uid, wid, maxDepth, wid)
	if err != nil {
		return nil, fmt.Errorf("testWalkCalls query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var hits []testTraversalHit
	for rows.Next() {
		var h testTraversalHit
		var exported, isTest int
		if err := rows.Scan(
			&h.Symbol.UID, &h.Depth, &h.ResolutionMethod, &h.CallLine,
			&h.Symbol.Path, &h.Symbol.Name, &h.Symbol.Qualified, &h.Symbol.Kind,
			&h.Symbol.Language, &h.Symbol.Extractor, &exported, &isTest,
			&h.Symbol.StartLine, &h.Symbol.EndLine, &h.Symbol.Signature,
			&h.Symbol.Receiver, &h.Symbol.ModulePath, &h.Symbol.ContentHash,
		); err != nil {
			return nil, fmt.Errorf("testWalkCalls scan: %w", err)
		}
		h.Symbol.Exported = exported != 0
		h.Symbol.IsTest = isTest != 0
		hits = append(hits, h)
	}
	return hits, rows.Err()
}
