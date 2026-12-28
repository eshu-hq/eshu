// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/exactdeadcode"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph/gotypecheck"
)

// generatedFilesMetaKey names the meta row holding JSON-encoded Go
// generated-file paths recorded by the latest AnalyzeGo pass.
func generatedFilesMetaKey(worktreeID string) string { return "generated_files:" + worktreeID }

// requireIndexedWorktreeID returns the bound worktree id, hydrating it from
// persisted worktree metadata when the store was reopened without identity.
func (s *Store) requireIndexedWorktreeID(ctx context.Context, op string) (string, error) {
	if err := s.hydrateWorktreeMetadata(ctx); err != nil {
		return "", err
	}
	s.mu.RLock()
	id := s.worktreeID
	s.mu.RUnlock()
	if id == "" {
		return "", fmt.Errorf("localgraph store has no indexed worktree; run IndexWorktree before %s", op)
	}
	return id, nil
}

// EvaluateDeadCode loads files, file_exactness, nodes, edges, blockers,
// symbol roots, and skipped files for the bound worktree into an
// exactdeadcode.Snapshot and runs the fail-closed per-scope certifier.
// Generated files are recovered from the recorded generated-files meta row
// and go.generated_file roots.
func (s *Store) EvaluateDeadCode(ctx context.Context, opts DeadCodeOptions) (exactdeadcode.Report, error) {
	started := time.Now()
	if err := ctx.Err(); err != nil {
		return exactdeadcode.Report{}, fmt.Errorf("evaluate dead code context cancelled: %w", err)
	}
	if root := strings.TrimSpace(opts.WorktreeRoot); root != "" {
		id, err := ResolveWorktreeIdentity(root)
		if err != nil {
			return exactdeadcode.Report{}, fmt.Errorf("resolve dead-code worktree identity: %w", err)
		}
		s.setWorktreeIdentity(id)
	}
	worktreeID, err := s.requireIndexedWorktreeID(ctx, "EvaluateDeadCode")
	if err != nil {
		return exactdeadcode.Report{}, err
	}
	snapshot, err := s.loadDeadCodeSnapshot(ctx, worktreeID)
	if err != nil {
		return exactdeadcode.Report{}, err
	}
	report := exactdeadcode.Evaluate(snapshot, opts.Options)

	s.deadCode.evaluations.Add(1)
	if report.Analysis.ExactnessCertified {
		s.deadCode.exactReports.Add(1)
	}
	s.deadCode.deadReported.Add(int64(report.TotalDead))
	s.logger.Info(
		"localgraph.deadcode.evaluate",
		"worktree_id", worktreeID,
		"scope", report.ScopePrefix,
		"truth_level", report.Truth.Level,
		"exactness_certified", report.Analysis.ExactnessCertified,
		"dead", report.TotalDead,
		"test_only", report.TotalTestOnly,
		"blockers", len(report.Analysis.ObservedBlockers),
		"truncated", report.Truncated,
		"duration_ms", time.Since(started).Milliseconds(),
	)
	return report, nil
}

// loadDeadCodeSnapshot projects normalized schema-v2 rows into the
// transport-free exactdeadcode.Snapshot for one worktree inside a single
// read-only SQLite WAL transaction so concurrent writes cannot tear files,
// file_exactness, blockers, roots, or meta views across reads.
func (s *Store) loadDeadCodeSnapshot(ctx context.Context, worktreeID string) (exactdeadcode.Snapshot, error) {
	return s.loadDeadCodeSnapshotWithHook(ctx, worktreeID, nil)
}

func (s *Store) loadDeadCodeSnapshotWithHook(
	ctx context.Context,
	worktreeID string,
	afterFilesHook func(),
) (exactdeadcode.Snapshot, error) {
	snap, worktreeRoot, err := s.loadDeadCodeSnapshotTx(ctx, worktreeID, afterFilesHook)
	if err != nil {
		return exactdeadcode.Snapshot{}, err
	}
	// Populate Go PackageName after the read-only SQLite transaction closes so
	// WAL read locks are never held across filesystem I/O, and hash-verify each
	// file against its snapshotted ContentHash so stale on-disk edits cannot
	// tear the snapshot.
	populateSnapshotGoPackageNames(worktreeRoot, snap.Files)
	return snap, nil
}

func (s *Store) loadDeadCodeSnapshotTx(
	ctx context.Context,
	worktreeID string,
	afterFilesHook func(),
) (exactdeadcode.Snapshot, string, error) {
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return exactdeadcode.Snapshot{}, "", s.wrapDBErr("begin dead-code snapshot tx", err)
	}
	defer func() { _ = tx.Rollback() }()

	worktreeRoot, err := s.loadWorktreeRootTx(ctx, tx, worktreeID)
	if err != nil {
		return exactdeadcode.Snapshot{}, "", err
	}

	snap := exactdeadcode.Snapshot{WorktreeID: worktreeID}
	if snap.Roots, err = s.loadSymbolRootsTx(ctx, tx, worktreeID); err != nil {
		return exactdeadcode.Snapshot{}, "", err
	}
	generated, err := s.loadMetaStringListTx(ctx, tx, generatedFilesMetaKey(worktreeID))
	if err != nil {
		return exactdeadcode.Snapshot{}, "", err
	}
	generatedSet := make(map[string]struct{}, len(generated))
	for _, p := range generated {
		generatedSet[p] = struct{}{}
	}
	for _, r := range snap.Roots {
		if r.Kind == "go.generated_file" {
			generatedSet[r.Path] = struct{}{}
		}
	}
	if snap.Files, err = s.loadSnapshotFilesTx(ctx, tx, worktreeID, generatedSet); err != nil {
		return exactdeadcode.Snapshot{}, "", err
	}
	if afterFilesHook != nil {
		afterFilesHook()
	}
	if snap.SkippedFiles, err = s.loadMetaStringListTx(ctx, tx, skippedFilesMetaKey(worktreeID)); err != nil {
		return exactdeadcode.Snapshot{}, "", err
	}
	if snap.Coverage, err = s.loadSnapshotCoverageTx(ctx, tx, worktreeID); err != nil {
		return exactdeadcode.Snapshot{}, "", err
	}
	if snap.Nodes, err = s.loadSnapshotNodesTx(ctx, tx, worktreeID); err != nil {
		return exactdeadcode.Snapshot{}, "", err
	}
	if snap.Edges, err = s.loadSnapshotEdgesTx(ctx, tx, worktreeID); err != nil {
		return exactdeadcode.Snapshot{}, "", err
	}
	if snap.Blockers, err = s.loadSnapshotBlockersTx(ctx, tx, worktreeID); err != nil {
		return exactdeadcode.Snapshot{}, "", err
	}
	return snap, worktreeRoot, nil
}

// loadMetaStringListTx decodes a JSON string-array meta value; a missing row
// yields an empty list, while malformed JSON fails closed with a wrapped error
// so corrupt skipped_files or generated_files metadata can never silently drop
// exactness blockers.
func (s *Store) loadMetaStringListTx(ctx context.Context, tx *sql.Tx, key string) ([]string, error) {
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, s.wrapDBErr("load meta list", err)
	}
	var out []string
	if jsonErr := json.Unmarshal([]byte(raw), &out); jsonErr != nil {
		return nil, fmt.Errorf("unmarshal meta list %q: %w", key, jsonErr)
	}
	return out, nil
}

// loadSnapshotFilesTx projects files rows, marking generated and test files.
func (s *Store) loadSnapshotFilesTx(ctx context.Context, tx *sql.Tx, worktreeID string, generatedSet map[string]struct{}) ([]exactdeadcode.FileRecord, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT path, content_hash, language, extractor FROM files WHERE worktree_id = ? ORDER BY path ASC`,
		worktreeID)
	if err != nil {
		return nil, s.wrapDBErr("load snapshot files", err)
	}
	defer func() { _ = rows.Close() }()
	var out []exactdeadcode.FileRecord
	for rows.Next() {
		var f exactdeadcode.FileRecord
		if scanErr := rows.Scan(&f.Path, &f.ContentHash, &f.Language, &f.Extractor); scanErr != nil {
			return nil, s.wrapDBErr("scan snapshot file", scanErr)
		}
		_, f.IsGenerated = generatedSet[f.Path]
		f.IsTest = strings.HasSuffix(f.Path, "_test.go")
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, s.wrapDBErr("iterate snapshot files", err)
	}
	return out, nil
}

func populateSnapshotGoPackageNames(worktreeRoot string, files []exactdeadcode.FileRecord) {
	if strings.TrimSpace(worktreeRoot) == "" {
		return
	}
	for i := range files {
		if strings.EqualFold(strings.TrimSpace(files[i].Language), "go") {
			files[i].PackageName = readGoPackageName(worktreeRoot, files[i].Path, files[i].ContentHash)
		}
	}
}

// loadWorktreeRootTx reads the persisted worktree_root inside tx so a
// reopened store without in-memory identity still resolves on-disk files;
// it falls back to the in-memory root when no row is recorded.
func (s *Store) loadWorktreeRootTx(ctx context.Context, tx *sql.Tx, worktreeID string) (string, error) {
	var root string
	err := tx.QueryRowContext(ctx, `SELECT worktree_root FROM worktrees WHERE worktree_id = ?`, worktreeID).Scan(&root)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", s.wrapDBErr("load snapshot worktree root", err)
	}
	if strings.TrimSpace(root) != "" {
		return root, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.worktreeRoot, nil
}

// readGoPackageName returns the package clause name of the Go file at
// relPath under worktreeRoot after verifying its SHA-256 matches
// expectedContentHash. Missing, stale, escaped, or unparseable files return ""
// so offline or concurrently modified worktrees never tear the snapshot.
func readGoPackageName(worktreeRoot, relPath, expectedContentHash string) string {
	expected := strings.TrimSpace(expectedContentHash)
	if strings.TrimSpace(worktreeRoot) == "" || strings.TrimSpace(relPath) == "" || expected == "" {
		return ""
	}
	cleanRoot := filepath.Clean(worktreeRoot)
	cleanRel := filepath.Clean(filepath.FromSlash(relPath))
	if filepath.IsAbs(cleanRel) || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
		return ""
	}
	full := filepath.Join(cleanRoot, cleanRel)
	rel, err := filepath.Rel(cleanRoot, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	src, err := os.ReadFile(full) // #nosec G304 -- path containment verified above via filepath.Rel
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(src)
	if hex.EncodeToString(sum[:]) != expected {
		return ""
	}
	f, err := parser.ParseFile(token.NewFileSet(), full, src, parser.PackageClauseOnly)
	if err != nil || f == nil || f.Name == nil {
		return ""
	}
	return f.Name.Name
}

// loadSnapshotCoverageTx projects normalized file_exactness rows.
func (s *Store) loadSnapshotCoverageTx(ctx context.Context, tx *sql.Tx, worktreeID string) ([]exactdeadcode.FileCoverage, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT path, coverage_method, content_hash FROM file_exactness WHERE worktree_id = ? ORDER BY path ASC`,
		worktreeID)
	if err != nil {
		return nil, s.wrapDBErr("load snapshot coverage", err)
	}
	defer func() { _ = rows.Close() }()
	var out []exactdeadcode.FileCoverage
	for rows.Next() {
		var c exactdeadcode.FileCoverage
		if scanErr := rows.Scan(&c.Path, &c.CoverageMethod, &c.ContentHash); scanErr != nil {
			return nil, s.wrapDBErr("scan snapshot coverage", scanErr)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, s.wrapDBErr("iterate snapshot coverage", err)
	}
	return out, nil
}

// loadSnapshotNodesTx projects indexed symbol nodes.
func (s *Store) loadSnapshotNodesTx(ctx context.Context, tx *sql.Tx, worktreeID string) ([]exactdeadcode.NodeRecord, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT uid, path, name, qualified, kind, language, receiver, module_path, signature, exported, is_test, start_line, end_line
		 FROM nodes WHERE worktree_id = ? ORDER BY path ASC, start_line ASC, uid ASC`,
		worktreeID)
	if err != nil {
		return nil, s.wrapDBErr("load snapshot nodes", err)
	}
	defer func() { _ = rows.Close() }()
	var out []exactdeadcode.NodeRecord
	for rows.Next() {
		var n exactdeadcode.NodeRecord
		var exported, isTest int
		if scanErr := rows.Scan(&n.UID, &n.Path, &n.Name, &n.Qualified, &n.Kind, &n.Language,
			&n.Receiver, &n.ModulePath, &n.Signature, &exported, &isTest, &n.StartLine, &n.EndLine); scanErr != nil {
			return nil, s.wrapDBErr("scan snapshot node", scanErr)
		}
		n.Exported, n.IsTest = exported != 0, isTest != 0
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, s.wrapDBErr("iterate snapshot nodes", err)
	}
	return out, nil
}

// loadSnapshotEdgesTx projects directed code edges in deterministic order.
func (s *Store) loadSnapshotEdgesTx(ctx context.Context, tx *sql.Tx, worktreeID string) ([]exactdeadcode.EdgeRecord, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT source_uid, target_uid, edge_kind, source_path, resolution_method, line
		 FROM edges WHERE worktree_id = ? ORDER BY source_path ASC, line ASC, source_uid ASC, target_uid ASC, edge_kind ASC`,
		worktreeID)
	if err != nil {
		return nil, s.wrapDBErr("load snapshot edges", err)
	}
	defer func() { _ = rows.Close() }()
	var out []exactdeadcode.EdgeRecord
	for rows.Next() {
		var e exactdeadcode.EdgeRecord
		if scanErr := rows.Scan(&e.SourceUID, &e.TargetUID, &e.EdgeKind, &e.SourcePath, &e.ResolutionMethod, &e.Line); scanErr != nil {
			return nil, s.wrapDBErr("scan snapshot edge", scanErr)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, s.wrapDBErr("iterate snapshot edges", err)
	}
	return out, nil
}

// loadSnapshotBlockersTx projects exactness_blockers rows.
func (s *Store) loadSnapshotBlockersTx(ctx context.Context, tx *sql.Tx, worktreeID string) ([]exactdeadcode.BlockerRecord, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT path, blocker_kind, line, detail FROM exactness_blockers
		 WHERE worktree_id = ? ORDER BY path ASC, line ASC, blocker_kind ASC, detail ASC`,
		worktreeID)
	if err != nil {
		return nil, s.wrapDBErr("load snapshot blockers", err)
	}
	defer func() { _ = rows.Close() }()
	var out []exactdeadcode.BlockerRecord
	for rows.Next() {
		var b exactdeadcode.BlockerRecord
		if scanErr := rows.Scan(&b.Path, &b.Kind, &b.Line, &b.Detail); scanErr != nil {
			return nil, s.wrapDBErr("scan snapshot blocker", scanErr)
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, s.wrapDBErr("iterate snapshot blockers", err)
	}
	return out, nil
}

// loadSymbolRootsTx projects persisted symbol_roots rows.
func (s *Store) loadSymbolRootsTx(ctx context.Context, tx *sql.Tx, worktreeID string) ([]exactdeadcode.SymbolRootRecord, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT uid, path, root_category, root_kind, framework, detail FROM symbol_roots
		 WHERE worktree_id = ? ORDER BY uid ASC, root_category ASC, root_kind ASC`,
		worktreeID)
	if err != nil {
		return nil, s.wrapDBErr("load symbol roots", err)
	}
	defer func() { _ = rows.Close() }()
	var out []exactdeadcode.SymbolRootRecord
	for rows.Next() {
		var r exactdeadcode.SymbolRootRecord
		if scanErr := rows.Scan(&r.UID, &r.Path, &r.Category, &r.Kind, &r.Framework, &r.Detail); scanErr != nil {
			return nil, s.wrapDBErr("scan symbol root", scanErr)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, s.wrapDBErr("iterate symbol roots", err)
	}
	return out, nil
}

// insertGeneratedRootsTx marks every indexed symbol in generated Go files
// as generated_and_tool_owned so dead-code evaluation can exclude them.
func insertGeneratedRootsTx(
	ctx context.Context,
	tx *sql.Tx,
	worktreeID string,
	generatedFresh []string,
	nodesByPath map[string][]gotypecheck.NodeSpan,
) error {
	if len(generatedFresh) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, `
		INSERT OR IGNORE INTO symbol_roots(worktree_id, uid, path, root_category, root_kind, framework, detail)
		VALUES (?, ?, ?, ?, ?, '', '')
	`)
	if err != nil {
		return fmt.Errorf("prepare insert generated root: %w", err)
	}
	defer func() {
		_ = stmt.Close()
	}()
	for _, p := range generatedFresh {
		for _, n := range nodesByPath[p] {
			if _, err := stmt.ExecContext(
				ctx, worktreeID, n.UID, p,
				exactdeadcode.RootCategoryGeneratedAndToolOwned, "go.generated_file",
			); err != nil {
				return fmt.Errorf("insert generated root %q: %w", n.UID, err)
			}
		}
	}
	return nil
}

// upsertGeneratedFilesMetaTx replaces the generated-files record consumed
// by EvaluateDeadCode when projecting FileRecord.IsGenerated.
func upsertGeneratedFilesMetaTx(ctx context.Context, tx *sql.Tx, worktreeID string, paths []string) error {
	if paths == nil {
		paths = []string{}
	}
	encoded, err := json.Marshal(paths)
	if err != nil {
		return fmt.Errorf("marshal generated files: %w", err)
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO meta(key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		generatedFilesMetaKey(worktreeID), string(encoded),
	); err != nil {
		return fmt.Errorf("upsert generated files meta: %w", err)
	}
	return nil
}
