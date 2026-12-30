// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package offlinetier_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdkgraph "github.com/eshu-hq/eshu-sdk/runtimecontract/graph"
	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	"github.com/eshu-hq/eshu/go/internal/replay/cassette"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher"
	canonicalwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/writer"
	"github.com/eshu-hq/eshu/go/tools/internal/replay/offlinetier"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

// --- merged from canonical_import_edge_fixture_test.go ---
// TestImportEdgeFixtureImportsResolveToDeclaredModules checks the live-tier
// fixture in this package without needing the live tier.
//
// Module identity is (name, lang), and the writer's IMPORTS phase resolves its
// target with `MATCH (m:Module {name: row.module_name, lang: row.module_language})`.
// A MATCH that finds nothing yields no row, so the MERGE never runs: the edge
// is not written, and nothing errors or logs. A fixture whose ImportRow names
// the module but not its language therefore turns the live proof red for a
// reason that has nothing to do with the code under test -- and only when
// someone runs the live tier, which is how these rows sat wrong on the branch
// that introduced the (name, lang) key.
//
// This runs in the ordinary suite so the mismatch surfaces at desk speed.
func TestImportEdgeFixtureImportsResolveToDeclaredModules(t *testing.T) {
	t.Parallel()

	for _, generation := range []int{1, 2} {
		mat := importEdgeMaterialization("gen-fixture-check", true, importEdgeRows(generation))

		if len(mat.Imports) == 0 {
			t.Fatal("fixture declares no import rows, so this check would prove nothing")
		}

		declared := make(map[canonical.ModuleRow]struct{}, len(mat.Modules))
		for _, m := range mat.Modules {
			declared[canonical.ModuleRow(m)] = struct{}{}
		}
		for _, imp := range mat.Imports {
			key := canonical.ModuleRow{Name: imp.ModuleName, Language: imp.ModuleLanguage}
			if _, ok := declared[key]; !ok {
				t.Fatalf("generation %d import row %+v targets Module{name=%q, lang=%q}, which no fixture module row declares; "+
					"the writer would match no node and drop the edge silently. Declared: %+v",
					generation, imp, imp.ModuleName, imp.ModuleLanguage, mat.Modules)
			}
		}
	}
}

// --- merged from executor_test.go ---
// liveExecutor adapts a Neo4j Bolt driver to the storage/cypher.Executor and
// storage/cypher.GroupExecutor seams plus sdkgraph.CypherExecutor (schema DDL) and
// read helpers for graph-truth read-back. Nothing here is a fake — every call
// runs real Cypher over a real Neo4j session.
type liveExecutor struct {
	driver          neo4jdriver.DriverWithContext
	database        string
	bookmarkManager neo4jdriver.BookmarkManager
}

func newLiveExecutor(driver neo4jdriver.DriverWithContext, database string) liveExecutor {
	return liveExecutor{
		driver:          driver,
		database:        database,
		bookmarkManager: neo4jdriver.NewBookmarkManager(neo4jdriver.BookmarkManagerConfig{}),
	}
}

func (e liveExecutor) sessionConfig(accessMode neo4jdriver.AccessMode) neo4jdriver.SessionConfig {
	return neo4jdriver.SessionConfig{
		AccessMode:      accessMode,
		DatabaseName:    e.database,
		BookmarkManager: e.bookmarkManager,
	}
}

// Execute runs one write statement in its own auto-commit session.
func (e liveExecutor) Execute(ctx context.Context, stmt cypher.Statement) error {
	session := e.driver.NewSession(ctx, e.sessionConfig(neo4jdriver.AccessModeWrite))
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, stmt.Cypher, stmt.Parameters)
	if err != nil {
		return fmt.Errorf("execute write: %w", err)
	}
	if _, err := result.Consume(ctx); err != nil {
		return fmt.Errorf("consume write: %w", err)
	}
	return nil
}

// ExecuteGroup runs a batch of statements in a single managed write transaction.
// The canonical node writer routes through this path, so the directory edge
// phase MATCHes the directory nodes MERGE'd earlier in the same group.
func (e liveExecutor) ExecuteGroup(ctx context.Context, stmts []cypher.Statement) error {
	if len(stmts) == 0 {
		return nil
	}
	session := e.driver.NewSession(ctx, e.sessionConfig(neo4jdriver.AccessModeWrite))
	defer func() { _ = session.Close(ctx) }()

	_, err := session.ExecuteWrite(ctx, func(tx neo4jdriver.ManagedTransaction) (any, error) {
		for _, stmt := range stmts {
			result, runErr := tx.Run(ctx, stmt.Cypher, stmt.Parameters)
			if runErr != nil {
				return nil, runErr
			}
			if _, consumeErr := result.Consume(ctx); consumeErr != nil {
				return nil, consumeErr
			}
		}
		return nil, nil
	})
	if err != nil {
		return fmt.Errorf("execute write group: %w", err)
	}
	return nil
}

// ExecuteCountedWrite satisfies cypher.CountedWriteExecutor for the offline
// tier (#10938): run the mutating statement and report its MatchedCountColumn
// value, failing closed unless exactly one row reports the column — the same
// strictness as the production runner.
func (e liveExecutor) ExecuteCountedWrite(ctx context.Context, stmt cypher.Statement) (int64, error) {
	counts, err := e.ExecuteCountedWriteGroup(ctx, []cypher.Statement{stmt})
	if err != nil {
		return 0, err
	}
	return counts[0], nil
}

// ExecuteCountedWriteGroup satisfies cypher.CountedWriteGroupExecutor for the
// offline tier (#10938): one managed write transaction reporting one matched
// count per statement, aligned with stmts.
func (e liveExecutor) ExecuteCountedWriteGroup(ctx context.Context, stmts []cypher.Statement) ([]int64, error) {
	if len(stmts) == 0 {
		return nil, nil
	}
	session := e.driver.NewSession(ctx, e.sessionConfig(neo4jdriver.AccessModeWrite))
	defer func() { _ = session.Close(ctx) }()

	rawCounts, err := session.ExecuteWrite(ctx, func(tx neo4jdriver.ManagedTransaction) (any, error) {
		counts := make([]int64, 0, len(stmts))
		for _, stmt := range stmts {
			result, runErr := tx.Run(ctx, stmt.Cypher, stmt.Parameters)
			if runErr != nil {
				return nil, runErr
			}
			count, collectErr := collectTierMatchedCount(ctx, result)
			if collectErr != nil {
				return nil, collectErr
			}
			if _, consumeErr := result.Consume(ctx); consumeErr != nil {
				return nil, consumeErr
			}
			counts = append(counts, count)
		}
		return counts, nil
	})
	if err != nil {
		return nil, fmt.Errorf("execute counted write group: %w", err)
	}
	counts, ok := rawCounts.([]int64)
	if !ok {
		return nil, fmt.Errorf("counted write group returned an unexpected count shape")
	}
	return counts, cypher.CountedWriteCounts(stmts, counts)
}

// collectTierMatchedCount drains one counted write statement's RETURN rows
// and returns its MatchedCountColumn value (#10938). A `RETURN count(...)`
// template yields exactly one row on both supported backends; zero rows or
// more than one fails the batch closed.
func collectTierMatchedCount(ctx context.Context, result neo4jdriver.ResultWithContext) (int64, error) {
	var count int64
	rows := 0
	for result.Next(ctx) {
		record := result.Record()
		if record == nil {
			continue
		}
		value, found := record.Get(cypher.MatchedCountColumn)
		if !found {
			return 0, fmt.Errorf("counted write statement did not return %q", cypher.MatchedCountColumn)
		}
		n, ok := cypher.CountProbeIntValue(value)
		if !ok {
			return 0, fmt.Errorf("counted write statement returned a non-integer %q value", cypher.MatchedCountColumn)
		}
		count = n
		rows++
	}
	if err := result.Err(); err != nil {
		return 0, err
	}
	if rows != 1 {
		return 0, fmt.Errorf("counted write statement returned %d rows, want exactly 1", rows)
	}
	return count, nil
}

// ExecuteProbe implements cypher.ProbeExecutor (#6852): it runs stmt as
// a read-only existence check in a write session so the probe observes the
// latest committed graph state.
func (e liveExecutor) ExecuteProbe(ctx context.Context, stmt cypher.Statement) (bool, error) {
	session := e.driver.NewSession(ctx, e.sessionConfig(neo4jdriver.AccessModeWrite))
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, stmt.Cypher, stmt.Parameters)
	if err != nil {
		return false, fmt.Errorf("execute probe: %w", err)
	}
	hasNext := result.Next(ctx)
	if err := result.Err(); err != nil {
		return false, fmt.Errorf("iterate probe: %w", err)
	}
	return hasNext, nil
}

// ExecuteCypher satisfies sdkgraph.CypherExecutor so EnsureSchemaWithBackendStrict
// can apply the real Neo4j schema DDL through the same driver.
func (e liveExecutor) ExecuteCypher(ctx context.Context, stmt sdkgraph.CypherStatement) error {
	return e.Execute(ctx, cypher.Statement{Cypher: stmt.Cypher, Parameters: stmt.Parameters})
}

// Run executes a read query and returns its rows for orphan-sweep and live
// verification readers.
func (e liveExecutor) Run(ctx context.Context, cypherText string, params map[string]any) ([]map[string]any, error) {
	session := e.driver.NewSession(ctx, e.sessionConfig(neo4jdriver.AccessModeRead))
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, cypherText, params)
	if err != nil {
		return nil, fmt.Errorf("run read query: %w", err)
	}
	records, err := result.Collect(ctx)
	if err != nil {
		return nil, fmt.Errorf("collect read query: %w", err)
	}
	rows := make([]map[string]any, 0, len(records))
	for _, record := range records {
		row := make(map[string]any, len(record.Keys))
		for i, key := range record.Keys {
			row[key] = record.Values[i]
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// count runs a single-row COUNT query and returns the int64 value.
func (e liveExecutor) count(ctx context.Context, cypherText string, params map[string]any) (int64, error) {
	session := e.driver.NewSession(ctx, e.sessionConfig(neo4jdriver.AccessModeRead))
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, cypherText, params)
	if err != nil {
		return 0, fmt.Errorf("run count query: %w", err)
	}
	record, err := result.Single(ctx)
	if err != nil {
		return 0, fmt.Errorf("collect count query: %w", err)
	}
	value, ok := record.Values[0].(int64)
	if !ok {
		return 0, fmt.Errorf("count value is not int64: %T", record.Values[0])
	}
	return value, nil
}

// --- merged from offline_tier_test.go ---
// liveTierEnv gates the real-backend offline replay tier. The companion
// scripts/verify-replay-tier.sh sets it to 1 after the Neo4j container is
// healthy and the Bolt environment is exported.
const liveTierEnv = "ESHU_REPLAY_TIER_LIVE"

// cassetteRelPath is the committed nested-directory cassette, relative to this
// package directory (go/tools/internal/replay/offlinetier).
var cassetteRelPath = filepath.Join("..", "..", "..", "..", "..", "testdata", "cassettes", "replayoffline", "nested-directory-tree.json")

func liveTierEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(liveTierEnv))) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

// TestCassetteMaterializationMapsNestedTree is the offline, no-backend half of
// the tier. It proves the cassette -> CanonicalMaterialization seam produces the
// repository row and the depth-ordered directory rows the production writer
// consumes, so the live half is asserting against a correctly-built input rather
// than an accidentally-empty one. It runs in every default `go test` pass.
func TestCassetteMaterializationMapsNestedTree(t *testing.T) {
	t.Parallel()

	mat := loadCassetteMaterialization(t)

	if mat.Repository == nil {
		t.Fatal("materialization has no repository row")
	}
	if got, want := mat.Repository.RepoID, "replay-offline-nested-tree"; got != want {
		t.Fatalf("repo id = %q, want %q", got, want)
	}
	if got, want := len(mat.Directories), 3; got != want {
		t.Fatalf("directory rows = %d, want %d", got, want)
	}
	// Depth-ordered root-first so parents precede children.
	for i, dir := range mat.Directories {
		if dir.Depth != i {
			t.Fatalf("directory[%d] depth = %d, want %d (rows must be depth-ordered)", i, dir.Depth, i)
		}
	}
	// The depth-2 row is the #4019 trigger: its parent is itself a directory
	// MERGE'd in the same projection, not the repository.
	deepest := mat.Directories[2]
	if got, want := deepest.Path, "/repos/replay-offline-nested-tree/src/pkg/sub"; got != want {
		t.Fatalf("deepest dir path = %q, want %q", got, want)
	}
	if got, want := deepest.ParentPath, "/repos/replay-offline-nested-tree/src/pkg"; got != want {
		t.Fatalf("deepest dir parent = %q, want %q", got, want)
	}
}

// TestOfflineReplayTierGraphTruth is the real-backend half: cassette ->
// in-process canonical projector -> REAL Neo4j -> read back -> assert graph
// truth. It SKIPs cleanly unless ESHU_REPLAY_TIER_LIVE=1 and the Bolt
// environment is configured, so the default `go test` run never needs Docker.
// With a backend it fails on any mismatch and NEVER substitutes a fake graph.
func TestOfflineReplayTierGraphTruth(t *testing.T) {
	if !liveTierEnabled() {
		t.Skipf("set %s=1 (and NEO4J_URI/ESHU_NEO4J_DATABASE) to run the offline replay tier against a real Neo4j; run scripts/verify-replay-tier.sh", liveTierEnv)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	// REAL driver over the configured Neo4j Bolt backend. No fake, no in-memory graph.
	driver, cfg, err := runtimecfg.OpenNeo4jDriver(ctx, os.Getenv)
	if err != nil {
		t.Fatalf("open Bolt driver: %v", err)
	}
	t.Cleanup(func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer closeCancel()
		_ = driver.Close(closeCtx)
	})

	exec := newLiveExecutor(driver, cfg.DatabaseName)

	// Apply the REAL Neo4j schema.
	if err := graph.EnsureSchemaWithBackendStrict(ctx, exec, nil, graph.SchemaBackendNeo4j); err != nil {
		t.Fatalf("ensure schema: %v", err)
	}

	mat := loadCassetteMaterialization(t)

	// Deterministic re-runs: clear any prior scope state before and after.
	cleanupScope(ctx, t, exec, mat.RepoID)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		cleanupScope(cleanupCtx, t, exec, mat.RepoID)
	})

	// Drive the REAL production canonical projection writer over the cassette.
	writer := canonicalwriter.NewCanonicalNodeWriter(exec, 500, nil).
		WithEntityContainmentInEntityUpsert().
		WithBatchedEntityContainmentInEntityUpsert()
	if err := writer.Write(ctx, mat); err != nil {
		t.Fatalf("canonical node writer Write: %v", err)
	}

	assertGraphTruth(ctx, t, exec, mat.RepoID)
}

// loadCassetteMaterialization loads the committed cassette through the real
// cassette.Source and builds the canonical materialization for its single scope.
func loadCassetteMaterialization(t *testing.T) canonical.CanonicalMaterialization {
	t.Helper()

	src, err := cassette.NewSource(cassetteRelPath)
	if err != nil {
		t.Fatalf("load cassette %s: %v", cassetteRelPath, err)
	}
	gen, ok, err := src.Next(context.Background())
	if err != nil {
		t.Fatalf("read cassette generation: %v", err)
	}
	if !ok {
		t.Fatal("cassette yielded no generation")
	}
	mat, err := offlinetier.MaterializationFromGeneration(gen)
	if err != nil {
		t.Fatalf("build materialization from cassette: %v", err)
	}
	return mat
}

// assertGraphTruth reads the projected graph back over Cypher and asserts the
// repository node, all three directory nodes, and the full CONTAINS chain
// (repository -> depth-0, depth-0 -> depth-1, depth-1 -> depth-2) exist. The
// depth-2 assertions are the #4019 regression: if the nested directory or its
// parent edge were dropped, these counts come back 0 and the tier fails.
func assertGraphTruth(ctx context.Context, t *testing.T, exec liveExecutor, repoID string) {
	t.Helper()

	const (
		root  = "/repos/replay-offline-nested-tree"
		src   = root + "/src"
		pkg   = src + "/pkg"
		sub   = pkg + "/sub"
		relTo = "CONTAINS"
	)

	repoCount, err := exec.count(ctx, `MATCH (r:Repository {id: $repo_id}) RETURN count(r)`, map[string]any{"repo_id": repoID})
	if err != nil {
		t.Fatalf("count repository: %v", err)
	}
	if repoCount != 1 {
		t.Fatalf("Repository read-back count = %d, want 1", repoCount)
	}

	for _, path := range []string{src, pkg, sub} {
		dirCount, err := exec.count(ctx, `MATCH (d:Directory {path: $path}) RETURN count(d)`, map[string]any{"path": path})
		if err != nil {
			t.Fatalf("count directory %s: %v", path, err)
		}
		if dirCount != 1 {
			t.Fatalf("Directory %q read-back count = %d, want 1 (nested-directory drop?)", path, dirCount)
		}
		t.Logf("directory node present path=%s count=%d", path, dirCount)
	}

	edges := []struct {
		name      string
		fromMatch string
		fromKey   string
		fromVal   string
		toPath    string
	}{
		{"repo->depth0", "Repository", "id", repoID, src},
		{"depth0->depth1", "Directory", "path", src, pkg},
		{"depth1->depth2", "Directory", "path", pkg, sub},
	}
	for _, edge := range edges {
		query := "MATCH (a:" + edge.fromMatch + " {" + edge.fromKey + ": $from})-[r:" + relTo + "]->(d:Directory {path: $to}) RETURN count(r)"
		edgeCount, err := exec.count(ctx, query, map[string]any{"from": edge.fromVal, "to": edge.toPath})
		if err != nil {
			t.Fatalf("count edge %s: %v", edge.name, err)
		}
		if edgeCount != 1 {
			t.Fatalf("CONTAINS edge %s read-back count = %d, want 1 (nested-directory edge drop?)", edge.name, edgeCount)
		}
		t.Logf("CONTAINS edge present %s count=%d", edge.name, edgeCount)
	}
}

// cleanupScope removes the cassette's repository, directories, and their edges so
// re-runs are deterministic. It deletes by repo identity (Repository id and the
// directory repo_id property) so it touches only this tier's nodes.
func cleanupScope(ctx context.Context, t *testing.T, exec liveExecutor, repoID string) {
	t.Helper()

	if err := exec.Execute(ctx, cypher.Statement{
		Cypher:     `MATCH (d:Directory {repo_id: $repo_id}) DETACH DELETE d`,
		Parameters: map[string]any{"repo_id": repoID},
	}); err != nil {
		t.Fatalf("cleanup directories: %v", err)
	}
	if err := exec.Execute(ctx, cypher.Statement{
		Cypher:     `MATCH (r:Repository {id: $repo_id}) DETACH DELETE r`,
		Parameters: map[string]any{"repo_id": repoID},
	}); err != nil {
		t.Fatalf("cleanup repository: %v", err)
	}
}

// --- merged from whole_scope_retract_row_test.go ---
// wholeScopeRefreshRetractPayload builds the production payload shape of a
// whole-scope retract row for a FENCED repo-wide-retract domain: inheritance,
// rationale, SQL relationships, shell exec. That row is the per-repo refresh
// intent the domain's materializer emits -- inheritance.BuildRefreshIntents,
// buildRationaleRefreshIntents, sqlrelationship.BuildRefreshIntents and
// buildShellExecRefreshIntents, each in go/internal/reducer/*_intents.go, all
// of which stamp intent_type unconditionally -- and the refresh intent_type is
// the part the retract dispatch keys on.
//
// Live-tier retract proofs for those four domains MUST build their whole-repo
// row through this helper rather than leaving Payload nil or writing a bare
// map[string]any{"repo_id": ...}. Since #6166 the non-delta branch of each of
// the four binds collectWholeScopeRefreshRepoIDs
// (go/internal/storage/cypher/edge/writer/retract_scope.go), which requires
// that intent_type. A nil or bare payload is an unmarked legacy per-edge row --
// a shape no emitter can produce, because every per-edge intent is stamped
// retract_via_refresh at emission -- so the dispatch returns before it builds a
// statement. The proof then runs ZERO statements against the live backend, the
// edges it just wrote are still there, and every "the edges are gone" assertion
// fails. The gate does not go quietly green; it breaks, and it breaks a long
// way from the payload that caused it.
//
// It mirrors wholeScopeRefreshPayload in package cypher. The two cannot be
// shared: that one lives in an in-package test file of the writer's own
// package, and the "refresh" action string is unexported in reducer.
func wholeScopeRefreshRetractPayload(repoID string) map[string]any {
	return map[string]any{
		"repo_id":     repoID,
		"intent_type": model.RepoRefreshIntentType,
		"action":      "refresh",
	}
}
