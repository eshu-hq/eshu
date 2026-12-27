// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
)

func scipIndexSHA256MetaKey(worktreeID string) string  { return "scip_index_sha256:" + worktreeID }
func scipIndexedAtMetaKey(worktreeID string) string    { return "scip_indexed_at:" + worktreeID }
func scipToolNameMetaKey(worktreeID string) string     { return "scip_tool_name:" + worktreeID }
func scipCoveredFilesMetaKey(worktreeID string) string { return "scip_covered_files:" + worktreeID }

func (s *Store) loadSCIPNodesForPaths(
	ctx context.Context,
	worktreeID string,
	paths []string,
) (map[string]string, map[string][]scipNodeSpan, error) {
	fileHashes := make(map[string]string, len(paths))
	nodesByPath := make(map[string][]scipNodeSpan, len(paths))
	if len(paths) == 0 {
		return fileHashes, nodesByPath, nil
	}

	for _, chunk := range chunkStrings(paths, sqlInChunkSize) {
		query, args := buildInQuery(
			`SELECT path, content_hash FROM files WHERE worktree_id = ? AND path IN (%s)`,
			worktreeID, chunk,
		)
		if err := s.scanSCIPFileChunk(ctx, query, args, fileHashes); err != nil {
			return nil, nil, err
		}
	}

	coveredPaths := make([]string, 0, len(fileHashes))
	for p := range fileHashes {
		coveredPaths = append(coveredPaths, p)
	}
	sort.Strings(coveredPaths)
	for _, chunk := range chunkStrings(coveredPaths, sqlInChunkSize) {
		query, args := buildInQuery(
			`SELECT uid, path, name, kind, start_line, end_line
			 FROM nodes
			 WHERE worktree_id = ? AND path IN (%s)
			 ORDER BY path ASC, start_line ASC, end_line ASC, uid ASC`,
			worktreeID, chunk,
		)
		if err := s.scanSCIPNodeChunk(ctx, query, args, nodesByPath); err != nil {
			return nil, nil, err
		}
	}

	return fileHashes, nodesByPath, nil
}

func (s *Store) scanSCIPFileChunk(
	ctx context.Context,
	query string,
	args []any,
	fileHashes map[string]string,
) error {
	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return s.wrapDBErr("load scip indexed files", err)
	}
	defer func() {
		_ = rows.Close()
	}()
	for rows.Next() {
		var p, hash string
		if scanErr := rows.Scan(&p, &hash); scanErr != nil {
			return s.wrapDBErr("scan scip indexed file", scanErr)
		}
		fileHashes[p] = hash
	}
	if err := rows.Err(); err != nil {
		return s.wrapDBErr("iterate scip indexed files", err)
	}
	return nil
}

func (s *Store) scanSCIPNodeChunk(
	ctx context.Context,
	query string,
	args []any,
	nodesByPath map[string][]scipNodeSpan,
) error {
	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return s.wrapDBErr("load scip candidate nodes", err)
	}
	defer func() {
		_ = rows.Close()
	}()
	for rows.Next() {
		var n scipNodeSpan
		if scanErr := rows.Scan(&n.UID, &n.Path, &n.Name, &n.Kind, &n.StartLine, &n.EndLine); scanErr != nil {
			return s.wrapDBErr("scan scip candidate node", scanErr)
		}
		nodesByPath[n.Path] = append(nodesByPath[n.Path], n)
	}
	if err := rows.Err(); err != nil {
		return s.wrapDBErr("iterate scip candidate nodes", err)
	}
	return nil
}

func scanPathHashesTx(
	ctx context.Context,
	tx *sql.Tx,
	query string,
	args []any,
	out map[string]string,
) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("query path hashes: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()
	for rows.Next() {
		var p, hash string
		if scanErr := rows.Scan(&p, &hash); scanErr != nil {
			return fmt.Errorf("scan path hash: %w", scanErr)
		}
		out[p] = hash
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate path hashes: %w", err)
	}
	return nil
}

func (s *Store) commitSCIPEdgesTx(
	ctx context.Context,
	worktreeID string,
	coveredFiles []string,
	snapshotHashes map[string]string,
	edges []scipResolvedEdge,
	indexSHA, indexedAt, toolName string,
) (int, []string, error) {
	involvedSet := make(map[string]struct{}, len(coveredFiles))
	for _, p := range coveredFiles {
		involvedSet[p] = struct{}{}
	}
	for _, e := range edges {
		if e.SourcePath != "" {
			involvedSet[e.SourcePath] = struct{}{}
		}
		if e.TargetPath != "" {
			involvedSet[e.TargetPath] = struct{}{}
		}
	}
	involvedPaths := sortedMapKeys(involvedSet)

	var written int
	var activeCovered []string

	err := s.runWriteTxWithRetry(ctx, "scip ingest tx", func(tx *sql.Tx) error {
		written = 0
		currentHashes := make(map[string]string, len(involvedPaths))
		for _, chunk := range chunkStrings(involvedPaths, sqlInChunkSize) {
			query, args := buildInQuery(
				`SELECT path, content_hash FROM files WHERE worktree_id = ? AND path IN (%s)`,
				worktreeID, chunk,
			)
			if err := scanPathHashesTx(ctx, tx, query, args, currentHashes); err != nil {
				return s.wrapDBErr("verify scip file hashes", err)
			}
		}

		activeSet := make(map[string]struct{}, len(currentHashes))
		for p, curHash := range currentHashes {
			if snapHash, ok := snapshotHashes[p]; ok && curHash == snapHash {
				activeSet[p] = struct{}{}
			}
		}

		committedCoveredSet := make(map[string]struct{}, len(coveredFiles))
		for _, p := range coveredFiles {
			if _, ok := activeSet[p]; ok {
				committedCoveredSet[p] = struct{}{}
			}
		}
		activeCovered = sortedMapKeys(committedCoveredSet)

		validEdges := make([]scipResolvedEdge, 0, len(edges))
		edgesBySource := make(map[string]int, len(activeCovered))
		for _, e := range edges {
			if _, srcOK := activeSet[e.SourcePath]; !srcOK {
				continue
			}
			if _, dstOK := activeSet[e.TargetPath]; !dstOK {
				continue
			}
			validEdges = append(validEdges, e)
			edgesBySource[e.SourcePath]++
		}

		// Only supersede heuristic and compiler_go CALLS/REFERENCES/IMPLEMENTS
		// edges on files that have a non-empty replacement SCIP edge set so
		// empty/definition-only SCIP documents never silently wipe
		// pre-existing edges. SCIP outranks compiler_go (Arbiter Fork 1).
		replaceSources := make([]string, 0, len(edgesBySource))
		for _, p := range activeCovered {
			if edgesBySource[p] > 0 {
				replaceSources = append(replaceSources, p)
			}
		}

		for _, chunk := range chunkStrings(replaceSources, sqlInChunkSize) {
			query, args := buildInQuery(
				`DELETE FROM edges
				 WHERE worktree_id = ?
				   AND source_path IN (%s)
				   AND (
				     (edge_kind IN ('CALLS', 'REFERENCES', 'IMPLEMENTS') AND resolution_method != 'scip')
				     OR resolution_method = 'scip'
				   )`,
				worktreeID, chunk,
			)
			if _, err := tx.ExecContext(ctx, query, args...); err != nil {
				return s.wrapDBErr("delete superseded heuristic edges", err)
			}
		}

		if len(validEdges) > 0 {
			stmt, err := tx.PrepareContext(ctx, `
				INSERT INTO edges(
					worktree_id, source_uid, target_uid, edge_kind, source_path, line, resolution_method
				) VALUES (?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(worktree_id, source_uid, target_uid, edge_kind, line)
				DO UPDATE SET resolution_method = excluded.resolution_method
			`)
			if err != nil {
				return s.wrapDBErr("prepare upsert scip edge", err)
			}
			defer func() {
				_ = stmt.Close()
			}()

			for _, e := range validEdges {
				if _, err := stmt.ExecContext(
					ctx,
					worktreeID, e.SourceUID, e.TargetUID, e.EdgeKind,
					e.SourcePath, e.Line, ResolutionSCIP,
				); err != nil {
					return s.wrapDBErr("upsert scip edge", err)
				}
				written++
			}
		}

		if err := upsertSCIPExactnessTx(ctx, tx, worktreeID, activeCovered, currentHashes, indexedAt); err != nil {
			return s.wrapDBErr("upsert scip file_exactness", err)
		}
		if err := upsertSCIPMetaTx(ctx, tx, worktreeID, indexSHA, indexedAt, toolName, activeCovered); err != nil {
			return s.wrapDBErr("upsert scip metadata", err)
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return written, activeCovered, nil
}

func upsertSCIPMetaTx(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID, indexSHA, indexedAt, toolName string,
	coveredFiles []string,
) error {
	if coveredFiles == nil {
		coveredFiles = []string{}
	}
	coveredJSON, err := json.Marshal(coveredFiles)
	if err != nil {
		return fmt.Errorf("marshal scip covered files: %w", err)
	}
	pairs := [][2]string{
		{scipIndexSHA256MetaKey(worktreeID), indexSHA},
		{scipIndexedAtMetaKey(worktreeID), indexedAt},
		{scipToolNameMetaKey(worktreeID), toolName},
		{scipCoveredFilesMetaKey(worktreeID), string(coveredJSON)},
	}
	for _, kv := range pairs {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO meta(key, value) VALUES (?, ?)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
			kv[0], kv[1],
		); err != nil {
			return fmt.Errorf("upsert meta %q: %w", kv[0], err)
		}
	}
	return nil
}

// upsertSCIPExactnessTx records canonical scip coverage in file_exactness
// for every committed SCIP-covered file. The legacy
// scip_covered_files:<wt> meta row is retained separately for PR #13413
// readers; exactdeadcode reads file_exactness exclusively.
func upsertSCIPExactnessTx(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID string,
	activeCovered []string,
	currentHashes map[string]string,
	analyzedAt string,
) error {
	if len(activeCovered) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO file_exactness(worktree_id, path, coverage_method, content_hash, analyzed_at)
		VALUES (?, ?, 'scip', ?, ?)
		ON CONFLICT(worktree_id, path) DO UPDATE SET
		  coverage_method = excluded.coverage_method,
		  content_hash = excluded.content_hash,
		  analyzed_at = excluded.analyzed_at
	`)
	if err != nil {
		return fmt.Errorf("prepare upsert scip file_exactness: %w", err)
	}
	defer func() {
		_ = stmt.Close()
	}()
	for _, p := range activeCovered {
		hash, ok := currentHashes[p]
		if !ok || hash == "" {
			continue
		}
		if _, err := stmt.ExecContext(ctx, worktreeID, p, hash, analyzedAt); err != nil {
			return fmt.Errorf("upsert scip file_exactness %q: %w", p, err)
		}
	}
	return nil
}

type fileExactnessRow struct {
	method string
	hash   string
}

// loadFileExactnessTx reads current file_exactness rows inside the write
// transaction so SCIP-preservation decisions cannot race a SCIP commit.
func loadFileExactnessTx(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID string,
	paths []string,
) (map[string]fileExactnessRow, error) {
	out := make(map[string]fileExactnessRow, len(paths))
	for _, chunk := range chunkStrings(paths, sqlInChunkSize) {
		query, args := buildInQuery(
			`SELECT path, coverage_method, content_hash FROM file_exactness
			 WHERE worktree_id = ? AND path IN (%s)`,
			worktreeID, chunk,
		)
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, fmt.Errorf("query file_exactness: %w", err)
		}
		for rows.Next() {
			var p string
			var row fileExactnessRow
			scanErr := rows.Scan(&p, &row.method, &row.hash)
			if scanErr != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("scan file_exactness: %w", scanErr)
			}
			out[p] = row
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("iterate file_exactness: %w", err)
		}
		_ = rows.Close()
	}
	return out, nil
}

// upsertCompilerExactnessTx records compiler_go coverage for actively
// covered files. Fresh SCIP files are excluded by the caller, so this
// upsert can never downgrade scip coverage.
func upsertCompilerExactnessTx(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID string,
	activeCovered []string,
	currentHashes map[string]string,
	analyzedAt string,
) error {
	if len(activeCovered) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO file_exactness(worktree_id, path, coverage_method, content_hash, analyzed_at)
		VALUES (?, ?, 'compiler_go', ?, ?)
		ON CONFLICT(worktree_id, path) DO UPDATE SET
		  coverage_method = excluded.coverage_method,
		  content_hash = excluded.content_hash,
		  analyzed_at = excluded.analyzed_at
	`)
	if err != nil {
		return fmt.Errorf("prepare upsert compiler_go file_exactness: %w", err)
	}
	defer func() {
		_ = stmt.Close()
	}()
	for _, p := range activeCovered {
		if _, err := stmt.ExecContext(ctx, worktreeID, p, currentHashes[p], analyzedAt); err != nil {
			return fmt.Errorf("upsert compiler_go file_exactness %q: %w", p, err)
		}
	}
	return nil
}

func pruneSCIPCoveredFilesTx(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID string,
	invalidatedPaths []string,
	clearAll bool,
) error {
	key := scipCoveredFilesMetaKey(worktreeID)
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read scip covered files meta: %w", err)
	}

	var remaining []string
	if !clearAll {
		var existing []string
		if unmarshalErr := json.Unmarshal([]byte(raw), &existing); unmarshalErr == nil {
			drop := make(map[string]struct{}, len(invalidatedPaths))
			for _, p := range invalidatedPaths {
				drop[p] = struct{}{}
			}
			remaining = make([]string, 0, len(existing))
			for _, p := range existing {
				if _, removed := drop[p]; !removed {
					remaining = append(remaining, p)
				}
			}
			sort.Strings(remaining)
		}
	}
	if remaining == nil {
		remaining = []string{}
	}
	encoded, err := json.Marshal(remaining)
	if err != nil {
		return fmt.Errorf("marshal pruned scip covered files: %w", err)
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO meta(key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		key, string(encoded),
	); err != nil {
		return fmt.Errorf("update pruned scip covered files meta: %w", err)
	}
	return nil
}
