// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const (
	defaultSymbolLimit   = 50
	maxSymbolLimit       = 500
	defaultDeadCodeLimit = 50
	maxDeadCodeLimit     = 500
	maxDeadCodeOffset    = 2499
	maxDeadCodeScan      = 2500
)

// CheckFreshness compares the indexed worktree state against the current files
// and git HEAD in worktreeRoot.
func (s *Store) CheckFreshness(ctx context.Context, worktreeRoot string) (FreshnessReport, error) {
	root := strings.TrimSpace(worktreeRoot)
	if root == "" {
		root = s.WorktreeRoot()
	}

	worktreeID, indexedHead, indexedRoot, ok, err := s.activeWorktreeRecord(ctx)
	if err != nil {
		return FreshnessReport{}, err
	}
	if !ok {
		return FreshnessReport{
			State:  "unavailable",
			Reason: "worktree has not been indexed",
		}, nil
	}
	if root == "" {
		root = indexedRoot
	}
	resolvedRoot, err := resolveCanonicalDir(root)
	if err != nil {
		return FreshnessReport{
			State:          "unavailable",
			IndexedHeadSHA: indexedHead,
			Reason:         fmt.Sprintf("worktree root unavailable: %v", err),
		}, nil
	}

	currentHead := currentGitHeadSHA(ctx, resolvedRoot)
	inProgress, err := s.isWorktreeIndexInProgress(ctx, worktreeID)
	if err != nil {
		return FreshnessReport{}, err
	}
	if inProgress {
		return FreshnessReport{State: "stale", IndexedHeadSHA: indexedHead, CurrentHeadSHA: currentHead, Reason: "previous multi-batch index did not finalize"}, nil
	}
	if indexedHead != "" && currentHead != "" {
		report, handled, gitErr := s.checkGitFreshness(ctx, worktreeID, resolvedRoot, indexedHead, currentHead)
		if gitErr != nil && errors.Is(gitErr, ErrStoreBusy) {
			return FreshnessReport{}, gitErr
		}
		if gitErr == nil && handled {
			return report, nil
		}
	}

	existingStats, err := s.loadIndexedFileStats(ctx, worktreeID)
	if err != nil {
		return FreshnessReport{}, err
	}
	discovered, _, err := discoverWorkspaceFiles(ctx, resolvedRoot, defaultMaxFileBytes)
	if err != nil {
		return FreshnessReport{}, err
	}

	workers := min(max(1, runtime.GOMAXPROCS(0)), maxWorkersCap)
	changed, deleted, _, _, err := hashAndPartitionFiles(
		ctx, discovered, existingStats, false, false, workers, time.Now(),
	)
	if err != nil {
		return FreshnessReport{}, err
	}

	report := FreshnessReport{
		State:          "fresh",
		IndexedHeadSHA: indexedHead,
		CurrentHeadSHA: currentHead,
		ChangedFiles:   len(changed),
		DeletedFiles:   len(deleted),
	}

	switch {
	case len(changed) > 0 || len(deleted) > 0:
		report.State = "stale"
		report.Reason = fmt.Sprintf("%d changed and %d deleted file(s) since last index", len(changed), len(deleted))
	case indexedHead != "" && currentHead != "" && indexedHead != currentHead:
		report.State = "stale"
		report.Reason = "git HEAD moved since last index"
	}
	return report, nil
}

// FindSymbols queries indexed symbols by exact or fuzzy name/qualified match.
func (s *Store) FindSymbols(ctx context.Context, req SymbolQuery) ([]SymbolRecord, int, error) {
	worktreeID, err := s.requireWorktreeID(ctx)
	if err != nil {
		return nil, 0, err
	}

	limit := clampPositive(req.Limit, defaultSymbolLimit, maxSymbolLimit)
	offset := max(0, req.Offset)

	whereClauses := []string{"worktree_id = ?"}
	args := []any{worktreeID}

	symbol := strings.TrimSpace(req.Symbol)
	mode := strings.ToLower(strings.TrimSpace(req.MatchMode))
	if mode == "" {
		mode = "exact"
	}

	if symbol != "" {
		if mode == "fuzzy" {
			pat := "%" + escapeLikePattern(strings.ToLower(symbol)) + "%"
			whereClauses = append(whereClauses, `(LOWER(name) LIKE ? ESCAPE '\' OR LOWER(qualified) LIKE ? ESCAPE '\')`)
			args = append(args, pat, pat)
		} else {
			whereClauses = append(whereClauses, `(name = ? OR qualified = ?)`)
			args = append(args, symbol, symbol)
		}
	}

	if len(req.EntityTypes) > 0 {
		placeholders := make([]string, 0, len(req.EntityTypes))
		for _, et := range req.EntityTypes {
			trimmed := strings.ToLower(strings.TrimSpace(et))
			if trimmed == "" {
				continue
			}
			placeholders = append(placeholders, "?")
			args = append(args, trimmed)
		}
		if len(placeholders) > 0 {
			whereClauses = append(whereClauses, fmt.Sprintf("LOWER(kind) IN (%s)", strings.Join(placeholders, ",")))
		}
	}

	if lang := strings.TrimSpace(req.Language); lang != "" {
		whereClauses = append(whereClauses, `LOWER(language) = LOWER(?)`)
		args = append(args, lang)
	}

	whereSQL := strings.Join(whereClauses, " AND ")

	var total int
	// #nosec G202 -- whereSQL joins hardcoded predicate literals with ? bind placeholders only.
	countSQL := `SELECT COUNT(*) FROM nodes WHERE ` + whereSQL
	if err := s.reader.QueryRowContext(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, 0, s.wrapDBErr("count symbols", err)
	}
	if total == 0 || offset >= total {
		return nil, total, nil
	}

	// #nosec G202 -- whereSQL joins hardcoded predicate literals with ? bind placeholders only.
	querySQL := `
		SELECT uid, path, name, qualified, kind, language, extractor,
		       exported, is_test, start_line, end_line, signature, receiver, module_path, content_hash
		FROM nodes
		WHERE ` + whereSQL + `
		ORDER BY CASE WHEN name = ? THEN 0 ELSE 1 END, exported DESC, path ASC, start_line ASC, uid ASC
		LIMIT ? OFFSET ?`

	queryArgs := append(append([]any(nil), args...), symbol, limit, offset)
	records, err := s.querySymbolRecords(ctx, querySQL, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	return records, total, nil
}

// SymbolsByFileRanges returns symbols in relPath whose [start_line, end_line]
// overlaps any interval in ranges (or all symbols in relPath if ranges is empty).
func (s *Store) SymbolsByFileRanges(ctx context.Context, relPath string, ranges []LineRange) ([]SymbolRecord, error) {
	worktreeID, err := s.requireWorktreeID(ctx)
	if err != nil {
		return nil, err
	}

	cleanRel := strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(relPath))), "./")
	if cleanRel == "" || cleanRel == "." {
		return nil, nil
	}

	if len(ranges) == 0 {
		return s.querySymbolRecords(
			ctx,
			`SELECT uid, path, name, qualified, kind, language, extractor,
			        exported, is_test, start_line, end_line, signature, receiver, module_path, content_hash
			 FROM nodes
			 WHERE worktree_id = ? AND path = ?
			 ORDER BY start_line ASC, end_line ASC, uid ASC`,
			worktreeID, cleanRel,
		)
	}

	orClauses := make([]string, 0, len(ranges))
	args := []any{worktreeID, cleanRel}
	for _, r := range ranges {
		start := r.Start
		end := r.End
		if end < start {
			end = start
		}
		orClauses = append(orClauses, `(start_line <= ? AND end_line >= ?)`)
		args = append(args, end, start)
	}

	querySQL := fmt.Sprintf(
		`SELECT uid, path, name, qualified, kind, language, extractor,
		        exported, is_test, start_line, end_line, signature, receiver, module_path, content_hash
		 FROM nodes
		 WHERE worktree_id = ? AND path = ? AND (%s)
		 ORDER BY start_line ASC, end_line ASC, uid ASC`,
		strings.Join(orClauses, " OR "),
	)
	return s.querySymbolRecords(ctx, querySQL, args...)
}

// FindDeadCode returns function/method candidates with zero incoming CALLS or
// REFERENCES edges, excluding standard entrypoints, tests, and configured
// decorator matches. Offset is bounded to [0, 2499].
func (s *Store) FindDeadCode(ctx context.Context, req DeadCodeQuery) ([]SymbolRecord, int, error) {
	worktreeID, err := s.requireWorktreeID(ctx)
	if err != nil {
		return nil, 0, err
	}

	if req.Offset < 0 {
		req.Offset = 0
	}
	if req.Offset > maxDeadCodeOffset {
		return nil, 0, fmt.Errorf("find dead code: offset %d exceeds maximum %d", req.Offset, maxDeadCodeOffset)
	}

	limit := clampPositive(req.Limit, defaultDeadCodeLimit, maxDeadCodeLimit)
	if req.Offset+limit > maxDeadCodeScan {
		limit = maxDeadCodeScan - req.Offset
	}

	whereClauses := []string{
		`n.worktree_id = ?`,
		`n.kind IN ('function', 'method')`,
		`n.is_test = 0`,
		`n.name NOT IN ('main', 'init')`,
		`n.name NOT LIKE 'Test%'`,
		`n.name NOT LIKE 'Benchmark%'`,
		`n.name NOT LIKE 'Fuzz%'`,
		`n.name NOT LIKE 'Example%'`,
		`NOT EXISTS (
			SELECT 1 FROM edges e
			WHERE e.worktree_id = n.worktree_id
			  AND e.edge_kind = 'CALLS'
			  AND e.target_uid = n.uid
			  AND e.source_uid != n.uid
		)`,
		`NOT EXISTS (
			SELECT 1 FROM edges e
			WHERE e.worktree_id = n.worktree_id
			  AND e.edge_kind = 'REFERENCES'
			  AND e.target_uid = n.uid
			  AND e.source_uid != n.uid
		)`,
	}
	args := []any{worktreeID}

	for _, rawDec := range req.ExcludeDecoratedWith {
		dec := strings.TrimSpace(rawDec)
		if dec == "" {
			continue
		}
		pat := "%" + escapeLikePattern(strings.ToLower(dec)) + "%"
		whereClauses = append(whereClauses, `LOWER(n.signature) NOT LIKE ? ESCAPE '\'`)
		args = append(args, pat)
	}

	whereSQL := strings.Join(whereClauses, " AND ")

	var total int
	// #nosec G201 -- whereSQL joins hardcoded predicate literals with ? bind placeholders and integer constant maxDeadCodeScan.
	countSQL := fmt.Sprintf(`SELECT COUNT(*) FROM (SELECT 1 FROM nodes n INDEXED BY idx_nodes_path_lines WHERE %s LIMIT %d)`, whereSQL, maxDeadCodeScan)
	if err := s.reader.QueryRowContext(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, 0, s.wrapDBErr("count dead code candidates", err)
	}
	if total > maxDeadCodeScan {
		total = maxDeadCodeScan
	}
	if total == 0 || req.Offset >= total {
		return nil, total, nil
	}

	querySQL := `
		SELECT n.uid, n.path, n.name, n.qualified, n.kind, n.language, n.extractor,
		       n.exported, n.is_test, n.start_line, n.end_line, n.signature, n.receiver, n.module_path, n.content_hash
		FROM nodes n INDEXED BY idx_nodes_path_lines
		WHERE ` + whereSQL + `
		ORDER BY n.path ASC, n.start_line ASC, n.uid ASC
		LIMIT ? OFFSET ?`

	queryArgs := append(append([]any(nil), args...), limit, req.Offset)
	records, err := s.querySymbolRecords(ctx, querySQL, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	return records, total, nil
}

// Status returns the current persisted state and operator metrics of the store.
func (s *Store) Status(ctx context.Context) (IndexStatus, error) {
	status := IndexStatus{
		Store:         "sqlite",
		SchemaVersion: SchemaVersion,
		WorktreeID:    s.WorktreeID(),
		WorktreeRoot:  s.WorktreeRoot(),
		Metrics:       s.Metrics(),
	}

	worktreeID, headSHA, root, ok, err := s.activeWorktreeRecord(ctx)
	if err != nil {
		return IndexStatus{}, err
	}
	if !ok {
		return status, nil
	}

	var indexedAt string
	if err := s.reader.QueryRowContext(
		ctx,
		`SELECT indexed_at FROM worktrees WHERE worktree_id = ?`,
		worktreeID,
	).Scan(&indexedAt); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return IndexStatus{}, s.wrapDBErr("load worktree indexed_at", err)
	}

	status.WorktreeID = worktreeID
	status.WorktreeRoot = root
	status.HeadSHA = headSHA
	status.IndexedAt = indexedAt

	if err := s.reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM files WHERE worktree_id = ?`, worktreeID).Scan(&status.FileCount); err != nil {
		return IndexStatus{}, s.wrapDBErr("count status files", err)
	}
	if err := s.reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes WHERE worktree_id = ?`, worktreeID).Scan(&status.NodeCount); err != nil {
		return IndexStatus{}, s.wrapDBErr("count status nodes", err)
	}
	if err := s.reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM edges WHERE worktree_id = ?`, worktreeID).Scan(&status.EdgeCount); err != nil {
		return IndexStatus{}, s.wrapDBErr("count status edges", err)
	}

	langs, err := s.queryDistinctStrings(ctx, `SELECT DISTINCT language FROM files WHERE worktree_id = ? ORDER BY language ASC`, worktreeID)
	if err != nil {
		return IndexStatus{}, err
	}
	extractors, err := s.queryDistinctStrings(ctx, `SELECT DISTINCT extractor FROM files WHERE worktree_id = ? ORDER BY extractor ASC`, worktreeID)
	if err != nil {
		return IndexStatus{}, err
	}
	status.Languages = langs
	status.Extractors = extractors
	return status, nil
}

func (s *Store) activeWorktreeRecord(ctx context.Context) (id, headSHA, root string, ok bool, err error) {
	currentID := s.WorktreeID()
	var row *sql.Row
	if currentID != "" {
		row = s.reader.QueryRowContext(
			ctx,
			`SELECT worktree_id, head_sha, worktree_root FROM worktrees WHERE worktree_id = ?`,
			currentID,
		)
	} else {
		row = s.reader.QueryRowContext(
			ctx,
			`SELECT worktree_id, head_sha, worktree_root FROM worktrees ORDER BY indexed_at DESC LIMIT 1`,
		)
	}

	scanErr := row.Scan(&id, &headSHA, &root)
	if errors.Is(scanErr, sql.ErrNoRows) {
		return "", "", "", false, nil
	}
	if scanErr != nil {
		return "", "", "", false, s.wrapDBErr("read active worktree", scanErr)
	}
	return id, headSHA, root, true, nil
}

func (s *Store) requireWorktreeID(ctx context.Context) (string, error) {
	id, _, _, ok, err := s.activeWorktreeRecord(ctx)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("%w: no indexed worktree in %q", ErrNotIndexed, s.dbPath)
	}
	return id, nil
}

func (s *Store) querySymbolRecords(ctx context.Context, query string, args ...any) ([]SymbolRecord, error) {
	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, s.wrapDBErr("query symbol records", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	var out []SymbolRecord
	for rows.Next() {
		rec, scanErr := scanSymbolRow(rows)
		if scanErr != nil {
			return nil, s.wrapDBErr("scan symbol record", scanErr)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, s.wrapDBErr("iterate symbol records", err)
	}
	return out, nil
}

func (s *Store) queryDistinctStrings(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, s.wrapDBErr("query distinct strings", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	var out []string
	for rows.Next() {
		var val string
		if scanErr := rows.Scan(&val); scanErr != nil {
			return nil, s.wrapDBErr("scan distinct string", scanErr)
		}
		out = append(out, val)
	}
	if err := rows.Err(); err != nil {
		return nil, s.wrapDBErr("iterate distinct strings", err)
	}
	sort.Strings(out)
	return out, nil
}

func scanSymbolRow(scanner interface{ Scan(...any) error }) (SymbolRecord, error) {
	var rec SymbolRecord
	var exported, isTest int
	if err := scanner.Scan(
		&rec.UID, &rec.Path, &rec.Name, &rec.Qualified, &rec.Kind, &rec.Language, &rec.Extractor,
		&exported, &isTest, &rec.StartLine, &rec.EndLine, &rec.Signature, &rec.Receiver, &rec.ModulePath, &rec.ContentHash,
	); err != nil {
		return SymbolRecord{}, fmt.Errorf("scan symbol row: %w", err)
	}
	rec.Exported = exported != 0
	rec.IsTest = isTest != 0
	return rec, nil
}

func escapeLikePattern(s string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(s)
}

func clampPositive(val, defVal, maxVal int) int {
	if val <= 0 {
		return defVal
	}
	if val > maxVal {
		return maxVal
	}
	return val
}
