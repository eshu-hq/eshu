// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"strings"
)

const (
	defaultTraversalDepth = 3
	defaultChainDepth     = 5
	maxTraversalDepth     = 10
	defaultTraversalLimit = 50
	maxTraversalLimit     = 500
	defaultChainLimit     = 20
	maxChainLimit         = 100
	maxCTEWalkRows        = 4000
)

// GetCallers walks upstream CALLS edges to uid using a bounded recursive CTE
// with explicit depth cap (1..10), cycle protection, and LIMIT/OFFSET paging.
func (s *Store) GetCallers(ctx context.Context, uid string, maxDepth, limit, offset int) ([]TraversalHit, int, error) {
	return s.walkCallsCTE(ctx, uid, true, maxDepth, limit, offset)
}

// GetCallees walks downstream CALLS edges from uid using a bounded recursive
// CTE with explicit depth cap (1..10), cycle protection, and LIMIT/OFFSET paging.
func (s *Store) GetCallees(ctx context.Context, uid string, maxDepth, limit, offset int) ([]TraversalHit, int, error) {
	return s.walkCallsCTE(ctx, uid, false, maxDepth, limit, offset)
}

func (s *Store) walkCallsCTE(
	ctx context.Context,
	uid string,
	upstream bool,
	maxDepth, limit, offset int,
) ([]TraversalHit, int, error) {
	worktreeID, err := s.requireWorktreeID(ctx)
	if err != nil {
		return nil, 0, err
	}
	if strings.TrimSpace(uid) == "" {
		return nil, 0, nil
	}

	depthCap := clampPositive(maxDepth, defaultTraversalDepth, maxTraversalDepth)
	rowLimit := clampPositive(limit, defaultTraversalLimit, maxTraversalLimit)
	rowOffset := max(0, offset)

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
			LIMIT ?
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
			LIMIT ?
		)`
	}

	var total int
	// #nosec G202 -- cte is selected from two hardcoded SQL literals with ? bind placeholders.
	countSQL := cte + `
		SELECT COUNT(DISTINCT w.uid)
		FROM walk w
		JOIN nodes n ON n.worktree_id = ? AND n.uid = w.uid`
	if err := s.reader.QueryRowContext(
		ctx, countSQL, worktreeID, uid, worktreeID, depthCap, maxCTEWalkRows, worktreeID,
	).Scan(&total); err != nil {
		return nil, 0, s.wrapDBErr("count call traversal hits", err)
	}
	if total == 0 || rowOffset >= total {
		return nil, total, nil
	}

	// #nosec G202 -- cte is selected from two hardcoded SQL literals with ? bind placeholders.
	selectSQL := cte + `
		SELECT w.uid, MIN(w.depth) AS min_depth, w.via_method, w.call_line,
		       n.path, n.name, n.qualified, n.kind, n.language, n.extractor,
		       n.exported, n.is_test, n.start_line, n.end_line, n.signature,
		       n.receiver, n.module_path, n.content_hash
		FROM walk w
		JOIN nodes n ON n.worktree_id = ? AND n.uid = w.uid
		GROUP BY w.uid
		ORDER BY min_depth ASC, n.path ASC, n.start_line ASC, w.uid ASC
		LIMIT ? OFFSET ?`

	rows, err := s.reader.QueryContext(
		ctx, selectSQL, worktreeID, uid, worktreeID, depthCap, maxCTEWalkRows, worktreeID, rowLimit, rowOffset,
	)
	if err != nil {
		return nil, 0, s.wrapDBErr("query call traversal hits", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	var hits []TraversalHit
	for rows.Next() {
		var hit TraversalHit
		var exported, isTest int
		if scanErr := rows.Scan(
			&hit.Symbol.UID, &hit.Depth, &hit.ResolutionMethod, &hit.CallLine,
			&hit.Symbol.Path, &hit.Symbol.Name, &hit.Symbol.Qualified, &hit.Symbol.Kind,
			&hit.Symbol.Language, &hit.Symbol.Extractor, &exported, &isTest,
			&hit.Symbol.StartLine, &hit.Symbol.EndLine, &hit.Symbol.Signature,
			&hit.Symbol.Receiver, &hit.Symbol.ModulePath, &hit.Symbol.ContentHash,
		); scanErr != nil {
			return nil, 0, s.wrapDBErr("scan call traversal hit", scanErr)
		}
		hit.Symbol.Exported = exported != 0
		hit.Symbol.IsTest = isTest != 0
		hits = append(hits, hit)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, s.wrapDBErr("iterate call traversal hits", err)
	}
	return hits, total, nil
}

// FindCallChains finds bounded call paths from startUID to endUID using a
// cycle-guarded recursive CTE ordered deterministically by (depth, visited).
func (s *Store) FindCallChains(
	ctx context.Context,
	startUID, endUID string,
	maxDepth, limit, offset int,
) ([]CallChain, int, error) {
	worktreeID, err := s.requireWorktreeID(ctx)
	if err != nil {
		return nil, 0, err
	}
	if strings.TrimSpace(startUID) == "" || strings.TrimSpace(endUID) == "" || startUID == endUID {
		return nil, 0, nil
	}

	depthCap := clampPositive(maxDepth, defaultChainDepth, maxTraversalDepth)
	rowLimit := clampPositive(limit, defaultChainLimit, maxChainLimit)
	rowOffset := max(0, offset)

	const cte = `
	WITH RECURSIVE walk(uid, depth, visited, methods) AS (
		SELECT e.target_uid, 1,
		       '|' || e.source_uid || '|' || e.target_uid || '|',
		       e.resolution_method
		FROM edges e
		WHERE e.worktree_id = ? AND e.edge_kind = 'CALLS' AND e.source_uid = ?
		  AND e.target_uid != e.source_uid
		UNION ALL
		SELECT e.target_uid, w.depth + 1,
		       w.visited || e.target_uid || '|',
		       w.methods || ',' || e.resolution_method
		FROM walk w
		CROSS JOIN edges e ON e.worktree_id = ? AND e.edge_kind = 'CALLS' AND e.source_uid = w.uid
		WHERE w.uid != ?
		  AND w.depth < ?
		  AND instr(w.visited, '|' || e.target_uid || '|') = 0
		ORDER BY 2 ASC
		LIMIT ?
	)`

	var total int
	if err := s.reader.QueryRowContext(
		ctx,
		cte+` SELECT COUNT(*) FROM walk WHERE uid = ?`,
		worktreeID, startUID, worktreeID, endUID, depthCap, maxCTEWalkRows, endUID,
	).Scan(&total); err != nil {
		return nil, 0, s.wrapDBErr("count call chains", err)
	}
	if total == 0 || rowOffset >= total {
		return nil, total, nil
	}

	rows, err := s.reader.QueryContext(
		ctx,
		cte+` SELECT depth, visited, methods FROM walk WHERE uid = ? ORDER BY depth ASC, visited ASC LIMIT ? OFFSET ?`,
		worktreeID, startUID, worktreeID, endUID, depthCap, maxCTEWalkRows, endUID, rowLimit, rowOffset,
	)
	if err != nil {
		return nil, 0, s.wrapDBErr("query call chains", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	type rawChain struct {
		depth   int
		uids    []string
		methods []string
	}
	var rawChains []rawChain
	neededUIDs := make(map[string]struct{})
	for rows.Next() {
		var depth int
		var visited, methods string
		if scanErr := rows.Scan(&depth, &visited, &methods); scanErr != nil {
			return nil, 0, s.wrapDBErr("scan call chain", scanErr)
		}
		trimmed := strings.Trim(visited, "|")
		uids := strings.Split(trimmed, "|")
		for _, u := range uids {
			neededUIDs[u] = struct{}{}
		}
		rawChains = append(rawChains, rawChain{
			depth:   depth,
			uids:    uids,
			methods: strings.Split(methods, ","),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, 0, s.wrapDBErr("iterate call chains", err)
	}

	nodesByUID, err := s.loadSymbolsByUIDs(ctx, worktreeID, sortedMapKeys(neededUIDs))
	if err != nil {
		return nil, 0, err
	}

	chains := make([]CallChain, 0, len(rawChains))
	for _, rc := range rawChains {
		nodes := make([]SymbolRecord, 0, len(rc.uids))
		for _, u := range rc.uids {
			if rec, ok := nodesByUID[u]; ok {
				nodes = append(nodes, rec)
			} else {
				nodes = append(nodes, SymbolRecord{UID: u})
			}
		}
		chains = append(chains, CallChain{
			Depth:             rc.depth,
			Nodes:             nodes,
			ResolutionMethods: rc.methods,
		})
	}
	return chains, total, nil
}

func (s *Store) loadSymbolsByUIDs(
	ctx context.Context,
	worktreeID string,
	uids []string,
) (map[string]SymbolRecord, error) {
	out := make(map[string]SymbolRecord, len(uids))
	for _, chunk := range chunkStrings(uids, sqlInChunkSize) {
		query, args := buildInQuery(
			`SELECT uid, path, name, qualified, kind, language, extractor,
			        exported, is_test, start_line, end_line, signature, receiver, module_path, content_hash
			 FROM nodes
			 WHERE worktree_id = ? AND uid IN (%s)`,
			worktreeID, chunk,
		)
		recs, err := s.querySymbolRecords(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		for _, rec := range recs {
			out[rec.UID] = rec
		}
	}
	return out, nil
}
