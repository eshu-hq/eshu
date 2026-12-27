// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/localgraph/gotypecheck"
)

// coverageDerivedBlockers are blocker kinds that describe compiler coverage
// itself; they are never recorded against fresh SCIP-covered files because
// SCIP supplies exact coverage through its own route.
var coverageDerivedBlockers = map[string]struct{}{
	gotypecheck.BlockerMissingCompilerCoverage: {},
	gotypecheck.BlockerUncompiledBuildTag:      {},
	gotypecheck.BlockerTypecheckError:          {},
}

type goCommitResult struct {
	covered       int
	scipPreserved int
	edgesWritten  int
	calls         int
	references    int
	implements    int
}

// AnalyzeGo runs pure-Go compiler-exact Go analysis (go/types plus combined
// SSA/RTA and workspace-only interface dispatch) over the indexed worktree
// strictly outside SQLite transactions,
// then atomically commits compiler_go edges, file_exactness coverage,
// exactness blockers, and symbol roots with in-transaction content-hash
// verification. Fresh SCIP coverage and edges are never clobbered or
// downgraded (scip > compiler_go > heuristic). Broken Go modules degrade
// into blockers inside GoAnalyzeStats instead of failing the index.
func (s *Store) AnalyzeGo(ctx context.Context, opts GoAnalyzeOptions) (GoAnalyzeStats, error) {
	started := time.Now()
	if err := ctx.Err(); err != nil {
		return GoAnalyzeStats{}, fmt.Errorf("analyze go context cancelled: %w", err)
	}
	if root := strings.TrimSpace(opts.WorktreeRoot); root != "" {
		id, err := ResolveWorktreeIdentity(root)
		if err != nil {
			return GoAnalyzeStats{}, fmt.Errorf("resolve analyze-go worktree identity: %w", err)
		}
		s.setWorktreeIdentity(id)
	}
	worktreeID, err := s.requireIndexedWorktreeID(ctx, "AnalyzeGo")
	if err != nil {
		return GoAnalyzeStats{}, err
	}
	root := strings.TrimSpace(opts.WorktreeRoot)
	if root == "" {
		root = s.WorktreeRoot()
	}
	if root == "" {
		return GoAnalyzeStats{}, fmt.Errorf("analyze go: empty worktree root")
	}

	goFiles, snapshotHashes, nodesByPath, err := s.loadGoIndexSnapshot(ctx, worktreeID)
	if err != nil {
		s.goAnalyze.failures.Add(1)
		return GoAnalyzeStats{}, err
	}

	stats := GoAnalyzeStats{ModuleErrors: nil}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultGoAnalyzeTimeout
	}
	if len(goFiles) > 0 {
		result, analyzeErr := gotypecheck.Analyze(ctx, gotypecheck.Options{
			WorktreeRoot:   root,
			Patterns:       opts.Patterns,
			IncludeTests:   !opts.ExcludeTests,
			NodesByPath:    nodesByPath,
			IndexedGoFiles: goFiles,
			Timeout:        timeout,
		})
		if analyzeErr != nil {
			s.goAnalyze.failures.Add(1)
			return GoAnalyzeStats{}, fmt.Errorf("analyze go worktree: %w", analyzeErr)
		}
		analyzedAt := time.Now().UTC().Format(time.RFC3339)
		committed, commitErr := s.commitGoTypeCheckTx(ctx, worktreeID, result, snapshotHashes, goFiles, nodesByPath, analyzedAt)
		if commitErr != nil {
			s.goAnalyze.failures.Add(1)
			return GoAnalyzeStats{}, commitErr
		}
		stats = GoAnalyzeStats{
			ModulesFound: result.Stats.ModulesFound, PackagesLoaded: result.Stats.PackagesLoaded,
			PackagesFailed: result.Stats.PackagesFailed, TimedOutModules: result.Stats.TimedOutModules,
			RTASkippedUnseeded: result.Stats.RTASkippedUnseeded, CoveredFiles: committed.covered,
			SCIPPreservedFiles: committed.scipPreserved, EdgesWritten: committed.edgesWritten,
			CallsWritten: committed.calls, ReferencesWritten: committed.references,
			ImplementsWritten: committed.implements, BlockersDetected: len(result.Blockers),
			RootsDetected: len(result.Roots), GeneratedFiles: len(result.GeneratedFiles),
		}
		for _, td := range result.Timeouts {
			s.logger.Warn("localgraph.gotypecheck.module_timeout", "worktree_id", worktreeID, "module", td.ModuleDir, "phase", td.Phase, "elapsed_ms", td.ElapsedMS)
		}
		for _, me := range result.ModuleErrors {
			stats.ModuleErrors = append(stats.ModuleErrors, me.ModuleDir+": "+me.Message)
		}
	}
	stats.DurationMS = time.Since(started).Milliseconds()

	s.goAnalyze.runs.Add(1)
	s.goAnalyze.filesCovered.Add(int64(stats.CoveredFiles))
	s.goAnalyze.edgesWritten.Add(int64(stats.EdgesWritten))
	s.logger.Info("localgraph.gotypecheck.complete",
		"worktree_id", worktreeID, "covered_files", stats.CoveredFiles,
		"scip_preserved_files", stats.SCIPPreservedFiles, "edges_written", stats.EdgesWritten,
		"blockers_detected", stats.BlockersDetected, "roots_detected", stats.RootsDetected,
		"module_errors", len(stats.ModuleErrors), "timed_out_modules", stats.TimedOutModules,
		"rta_skipped_unseeded", stats.RTASkippedUnseeded, "duration_ms", stats.DurationMS)
	return stats, nil
}

// maybeAnalyzeGoAfterIndex runs AnalyzeGo when enabled after a successful
// index commit. Analysis failures degrade gracefully (warn log only) so
// IndexWorktree never fails on Go module or type-check problems; only
// context cancellation propagates.
func (s *Store) maybeAnalyzeGoAfterIndex(ctx context.Context, root string, stats *IndexStats, enabled bool, timeout time.Duration) error {
	if !enabled {
		return nil
	}
	if timeout <= 0 {
		timeout = DefaultGoAnalyzeTimeout
	}
	goStats, err := s.AnalyzeGo(ctx, GoAnalyzeOptions{WorktreeRoot: root, IncludeTests: true, Timeout: timeout})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("go typecheck after index: %w", ctxErr)
		}
		s.logger.Warn("localgraph.gotypecheck.degraded", "worktree_id", stats.WorktreeID, "timeout_ms", timeout.Milliseconds(), "error", err.Error())
		return nil
	}
	stats.GoTypeCheck = &goStats
	nodes, edges, err := s.countGraphTotals(ctx, stats.WorktreeID)
	if err != nil {
		return err
	}
	stats.NodesTotal, stats.EdgesTotal = nodes, edges
	return nil
}

// loadGoIndexSnapshot reads indexed Go files, hashes, and node spans via
// the reader pool outside any write transaction.
func (s *Store) loadGoIndexSnapshot(ctx context.Context, worktreeID string) ([]string, map[string]string, map[string][]gotypecheck.NodeSpan, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT path, content_hash FROM files WHERE worktree_id = ? AND (LOWER(language) = 'go' OR path LIKE '%.go') ORDER BY path ASC`,
		worktreeID)
	if err != nil {
		return nil, nil, nil, s.wrapDBErr("load indexed go files", err)
	}
	defer func() { _ = rows.Close() }()
	hashes := make(map[string]string)
	var goFiles []string
	for rows.Next() {
		var p, h string
		if scanErr := rows.Scan(&p, &h); scanErr != nil {
			return nil, nil, nil, s.wrapDBErr("scan indexed go file", scanErr)
		}
		hashes[p], goFiles = h, append(goFiles, p)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, s.wrapDBErr("iterate indexed go files", err)
	}
	_ = rows.Close()

	nodesByPath := make(map[string][]gotypecheck.NodeSpan, len(goFiles))
	if len(goFiles) == 0 {
		return goFiles, hashes, nodesByPath, nil
	}
	nodeRows, err := s.reader.QueryContext(ctx,
		`SELECT uid, path, name, kind, receiver, start_line, end_line, exported, is_test FROM nodes WHERE worktree_id = ? ORDER BY path ASC, start_line ASC, end_line ASC, uid ASC`,
		worktreeID)
	if err != nil {
		return nil, nil, nil, s.wrapDBErr("load go node spans", err)
	}
	defer func() { _ = nodeRows.Close() }()
	for nodeRows.Next() {
		var n gotypecheck.NodeSpan
		var exported, isTest int
		if scanErr := nodeRows.Scan(&n.UID, &n.Path, &n.Name, &n.Kind, &n.Receiver, &n.StartLine, &n.EndLine, &exported, &isTest); scanErr != nil {
			return nil, nil, nil, s.wrapDBErr("scan go node span", scanErr)
		}
		if _, isGo := hashes[n.Path]; isGo {
			n.Exported, n.IsTest = exported != 0, isTest != 0
			nodesByPath[n.Path] = append(nodesByPath[n.Path], n)
		}
	}
	if err := nodeRows.Err(); err != nil {
		return nil, nil, nil, s.wrapDBErr("iterate go node spans", err)
	}
	return goFiles, hashes, nodesByPath, nil
}

// commitGoTypeCheckTx verifies snapshot hashes inside BEGIN IMMEDIATE,
// preserves fresh SCIP coverage/edges, replaces heuristic and prior
// compiler_go edges on compiler-covered files, and replaces blockers and
// roots for analyzed Go files in one short write transaction.
func (s *Store) commitGoTypeCheckTx(
	ctx context.Context, worktreeID string, result gotypecheck.Result,
	snapshotHashes map[string]string, analyzedGoFiles []string,
	nodesByPath map[string][]gotypecheck.NodeSpan, analyzedAt string,
) (goCommitResult, error) {
	involved := collectGoInvolvedPaths(result, analyzedGoFiles)
	var committed goCommitResult
	err := s.runWriteTxWithRetry(ctx, "go typecheck tx", func(tx *sql.Tx) error {
		committed = goCommitResult{}
		currentHashes := make(map[string]string, len(involved))
		for _, chunk := range chunkStrings(involved, sqlInChunkSize) {
			query, args := buildInQuery(
				`SELECT path, content_hash FROM files WHERE worktree_id = ? AND path IN (%s)`,
				worktreeID, chunk,
			)
			if err := scanPathHashesTx(ctx, tx, query, args, currentHashes); err != nil {
				return s.wrapDBErr("verify go file hashes", err)
			}
		}
		exactByPath, err := loadFileExactnessTx(ctx, tx, worktreeID, involved)
		if err != nil {
			return s.wrapDBErr("load file_exactness", err)
		}
		fresh := func(p string) bool {
			snap, ok := snapshotHashes[p]
			return ok && snap != "" && currentHashes[p] == snap
		}
		freshSCIP := func(p string) bool {
			cov, ok := exactByPath[p]
			return ok && fresh(p) && cov.method == ResolutionSCIP && cov.hash == currentHashes[p]
		}

		activeCovered := make([]string, 0, len(result.CoveredFiles))
		activeSet := make(map[string]struct{}, len(result.CoveredFiles))
		for _, p := range result.CoveredFiles {
			if freshSCIP(p) {
				committed.scipPreserved++
				continue
			}
			if fresh(p) {
				activeCovered = append(activeCovered, p)
				activeSet[p] = struct{}{}
			}
		}
		sort.Strings(activeCovered)
		committed.covered = len(activeCovered)

		validEdges := filterGoEdges(result.Edges, activeSet, snapshotHashes, fresh)
		if err := replaceGoEdgesTx(ctx, tx, worktreeID, activeCovered, validEdges, &committed); err != nil {
			return err
		}
		if err := upsertCompilerExactnessTx(ctx, tx, worktreeID, activeCovered, currentHashes, analyzedAt); err != nil {
			return s.wrapDBErr("upsert compiler_go file_exactness", err)
		}

		replacePaths := make([]string, 0, len(analyzedGoFiles))
		scipPaths := make(map[string]struct{})
		for _, p := range analyzedGoFiles {
			switch {
			case freshSCIP(p):
				scipPaths[p] = struct{}{}
			case fresh(p):
				replacePaths = append(replacePaths, p)
			}
		}
		sort.Strings(replacePaths)
		if err := replaceGoBlockersAndRootsTx(ctx, tx, worktreeID, result, replacePaths, scipPaths); err != nil {
			return err
		}

		generatedFresh := make([]string, 0, len(result.GeneratedFiles))
		for _, p := range result.GeneratedFiles {
			if fresh(p) {
				generatedFresh = append(generatedFresh, p)
			}
		}
		sort.Strings(generatedFresh)
		if err := insertGeneratedRootsTx(ctx, tx, worktreeID, generatedFresh, nodesByPath); err != nil {
			return s.wrapDBErr("insert generated roots", err)
		}
		if err := upsertGeneratedFilesMetaTx(ctx, tx, worktreeID, generatedFresh); err != nil {
			return s.wrapDBErr("upsert generated files meta", err)
		}
		return nil
	})
	if err != nil {
		return goCommitResult{}, err
	}
	return committed, nil
}

// collectGoInvolvedPaths gathers every path whose hash must be verified
// inside the commit transaction before any derived row is written.
func collectGoInvolvedPaths(result gotypecheck.Result, analyzedGoFiles []string) []string {
	set := make(map[string]struct{})
	add := func(paths ...string) {
		for _, p := range paths {
			if p != "" {
				set[p] = struct{}{}
			}
		}
	}
	add(analyzedGoFiles...)
	add(result.CoveredFiles...)
	add(result.GeneratedFiles...)
	for _, e := range result.Edges {
		add(e.SourcePath, e.TargetPath)
	}
	for _, b := range result.Blockers {
		add(b.Path)
	}
	for _, r := range result.Roots {
		add(r.Path)
	}
	return sortedMapKeys(set)
}

// filterGoEdges keeps only compiler edges whose source file is actively
// compiler-covered and whose indexed target file is still hash-fresh.
func filterGoEdges(
	edges []gotypecheck.Edge, activeSet map[string]struct{},
	snapshotHashes map[string]string, fresh func(string) bool,
) []gotypecheck.Edge {
	valid := make([]gotypecheck.Edge, 0, len(edges))
	for _, e := range edges {
		switch e.EdgeKind {
		case EdgeKindCalls, EdgeKindReferences, EdgeKindImplements:
		default:
			continue
		}
		if _, ok := activeSet[e.SourcePath]; !ok {
			continue
		}
		if e.TargetPath != "" {
			if _, indexed := snapshotHashes[e.TargetPath]; indexed && !fresh(e.TargetPath) {
				continue
			}
		}
		valid = append(valid, e)
	}
	return valid
}

// replaceGoEdgesTx deletes heuristic and prior compiler_go
// CALLS/REFERENCES/IMPLEMENTS edges on compiler-covered sources (never
// scip edges) and inserts the verified compiler_go replacement set.
func replaceGoEdgesTx(
	ctx context.Context, tx *sql.Tx, worktreeID string,
	activeCovered []string, validEdges []gotypecheck.Edge, committed *goCommitResult,
) error {
	for _, chunk := range chunkStrings(activeCovered, sqlInChunkSize) {
		query, args := buildInQuery(
			`DELETE FROM edges
			 WHERE worktree_id = ?
			   AND source_path IN (%s)
			   AND edge_kind IN ('CALLS', 'REFERENCES', 'IMPLEMENTS')
			   AND resolution_method IN
			     ('same_file', 'import_binding', 'scope_unique_name', 'repo_unique_name', 'compiler_go')`,
			worktreeID, chunk,
		)
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("delete superseded go edges: %w", err)
		}
	}
	if len(validEdges) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO edges(
			worktree_id, source_uid, target_uid, edge_kind, source_path, line, resolution_method
		) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(worktree_id, source_uid, target_uid, edge_kind, line)
		DO UPDATE SET resolution_method = excluded.resolution_method
	`)
	if err != nil {
		return fmt.Errorf("prepare upsert compiler_go edge: %w", err)
	}
	defer func() {
		_ = stmt.Close()
	}()
	for _, e := range validEdges {
		if _, err := stmt.ExecContext(
			ctx, worktreeID, e.SourceUID, e.TargetUID, e.EdgeKind,
			e.SourcePath, e.Line, ResolutionCompilerGo,
		); err != nil {
			return fmt.Errorf("upsert compiler_go edge: %w", err)
		}
		committed.edgesWritten++
		switch e.EdgeKind {
		case EdgeKindCalls:
			committed.calls++
		case EdgeKindReferences:
			committed.references++
		case EdgeKindImplements:
			committed.implements++
		}
	}
	return nil
}

// replaceGoBlockersAndRootsTx replaces blockers and roots on analyzed
// non-SCIP files, and merges only dynamic (non-coverage) blockers onto
// fresh SCIP files so SCIP coverage can never mask reflect/unsafe truth.
func replaceGoBlockersAndRootsTx(
	ctx context.Context, tx *sql.Tx, worktreeID string,
	result gotypecheck.Result, replacePaths []string, scipPaths map[string]struct{},
) error {
	replaceSet := make(map[string]struct{}, len(replacePaths))
	for _, p := range replacePaths {
		replaceSet[p] = struct{}{}
	}
	for _, chunk := range chunkStrings(replacePaths, sqlInChunkSize) {
		for _, format := range []string{
			`DELETE FROM exactness_blockers WHERE worktree_id = ? AND path IN (%s)`,
			`DELETE FROM symbol_roots WHERE worktree_id = ? AND path IN (%s)`,
		} {
			query, args := buildInQuery(format, worktreeID, chunk)
			if _, err := tx.ExecContext(ctx, query, args...); err != nil {
				return fmt.Errorf("delete stale go blockers/roots: %w", err)
			}
		}
	}
	scipPathList := sortedMapKeys(scipPaths)
	for _, chunk := range chunkStrings(scipPathList, sqlInChunkSize) {
		query, args := buildInQuery(
			`DELETE FROM exactness_blockers
			 WHERE worktree_id = ?
			   AND path IN (%s)
			   AND blocker_kind NOT IN ('typecheck_error', 'missing_compiler_coverage', 'uncompiled_build_tag')`,
			worktreeID, chunk,
		)
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("delete stale scip dynamic blockers: %w", err)
		}
	}

	blockerStmt, err := tx.PrepareContext(ctx, `
		INSERT OR IGNORE INTO exactness_blockers(worktree_id, path, blocker_kind, line, detail)
		VALUES (?, ?, ?, ?, ?)
	`)
	if err != nil {
		return fmt.Errorf("prepare insert blocker: %w", err)
	}
	defer func() {
		_ = blockerStmt.Close()
	}()
	for _, b := range result.Blockers {
		_, replace := replaceSet[b.Path]
		_, isSCIP := scipPaths[b.Path]
		if !replace && !isSCIP {
			continue
		}
		if isSCIP && !replace {
			if _, derived := coverageDerivedBlockers[b.Kind]; derived {
				continue
			}
		}
		if _, err := blockerStmt.ExecContext(ctx, worktreeID, b.Path, b.Kind, b.Line, b.Detail); err != nil {
			return fmt.Errorf("insert blocker %q: %w", b.Path, err)
		}
	}

	rootStmt, err := tx.PrepareContext(ctx, `
		INSERT OR IGNORE INTO symbol_roots(worktree_id, uid, path, root_category, root_kind, framework, detail)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return fmt.Errorf("prepare insert symbol root: %w", err)
	}
	defer func() {
		_ = rootStmt.Close()
	}()
	for _, r := range result.Roots {
		if r.UID == "" {
			continue
		}
		if _, ok := replaceSet[r.Path]; !ok {
			continue
		}
		if _, err := rootStmt.ExecContext(
			ctx, worktreeID, r.UID, r.Path, r.Category, r.Kind, r.Framework, r.Detail,
		); err != nil {
			return fmt.Errorf("insert symbol root %q: %w", r.UID, err)
		}
	}
	return nil
}
