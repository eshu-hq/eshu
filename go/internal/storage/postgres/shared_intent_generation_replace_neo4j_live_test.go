// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12724 graph-truth proof on Neo4j Community: the real resolver replaces the reader generation, the real repo_dependency projection runner drains the live intents, and the real edge writer drops the stale READS_CONFIG_FROM edge after the owner drops the key, then moves it, then a second owner makes it ambiguous, while the unrelated DEPLOYS_FROM edge survives; disposable database from ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN, gated by the ESHU_NEO4J_URI env Skip (with a Neo4j backend the runner also requires ESHU_GRAPH_BACKEND=neo4j and ESHU_NEO4J_USERNAME/PASSWORD); under 1 s on local PostgreSQL 18.6 and Neo4j 2026.08.1 on 2026-12-13; enrolled in the live-postgres-readiness runner, which also provides the Neo4j service
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
)

// The #12724 graph-truth proof on Neo4j. The real resolver writes through the
// real replace, the real repo_dependency projection runner drains the live
// Postgres intents, and the real edge writer projects them into Neo4j. Each
// shrink of the reader's remote-state evidence (drop, then move, then
// ambiguity) must leave the stale READS_CONFIG_FROM edge absent in the graph
// while the unrelated DEPLOYS_FROM edge survives. Gated on the Postgres DSN of
// the replace proof plus the runtime ESHU_NEO4J_* connection env
// (ESHU_NEO4J_URI, USERNAME, PASSWORD, and optional DATABASE).

// replaceNeo4jExecutor mirrors the production reducer executor shape:
// ExecuteGroup runs every statement inside one managed write transaction and
// Execute runs one statement in its own.
type replaceNeo4jExecutor struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

func (e replaceNeo4jExecutor) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	return e.ExecuteGroup(ctx, []sourcecypher.Statement{stmt})
}

func (e replaceNeo4jExecutor) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
	session := e.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: e.database})
	defer func() { _ = session.Close(ctx) }()
	_, err := session.ExecuteWrite(ctx, func(tx neo4jdriver.ManagedTransaction) (any, error) {
		for _, stmt := range stmts {
			result, err := tx.Run(ctx, stmt.Cypher, stmt.Parameters)
			if err != nil {
				return nil, err
			}
			if _, err := result.Consume(ctx); err != nil {
				return nil, err
			}
		}
		return nil, nil
	})
	return err
}

func (e replaceNeo4jExecutor) edges(t *testing.T, ctx context.Context) []string {
	t.Helper()
	session := e.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeRead, DatabaseName: e.database})
	defer func() { _ = session.Close(ctx) }()
	got, err := session.ExecuteRead(ctx, func(tx neo4jdriver.ManagedTransaction) (any, error) {
		result, err := tx.Run(ctx, `
MATCH (s:Repository {id: $reader})-[r]->(t:Repository)
RETURN type(r) + '>' + t.id AS edge ORDER BY edge`, map[string]any{"reader": replaceLiveReader})
		if err != nil {
			return nil, err
		}
		var edges []string
		for result.Next(ctx) {
			edge, _ := result.Record().Get("edge")
			edges = append(edges, fmt.Sprint(edge))
		}
		return edges, result.Err()
	})
	if err != nil {
		t.Fatalf("read reader edges from Neo4j: %v", err)
	}
	edges, _ := got.([]string)
	return edges
}

func (e replaceNeo4jExecutor) sweep(t *testing.T, ctx context.Context) {
	t.Helper()
	if err := e.Execute(ctx, sourcecypher.Statement{
		Cypher:     `MATCH (n) WHERE n.id STARTS WITH $prefix OR n.repo_id STARTS WITH $prefix DETACH DELETE n`,
		Parameters: map[string]any{"prefix": "repo-12724-"},
	}); err != nil {
		t.Fatalf("sweep #12724 graph nodes: %v", err)
	}
}

func openReplaceNeo4j(t *testing.T, ctx context.Context) replaceNeo4jExecutor {
	t.Helper()
	if strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI")) == "" {
		t.Skip("set ESHU_GRAPH_BACKEND=neo4j and ESHU_NEO4J_URI/USERNAME/PASSWORD/DATABASE to run the #12724 Neo4j graph-truth proof")
	}
	driver, cfg, err := runtimecfg.OpenNeo4jDriver(ctx, os.Getenv)
	if err != nil {
		t.Fatalf("open Neo4j driver: %v", err)
	}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	exec := replaceNeo4jExecutor{driver: driver, database: cfg.DatabaseName}
	exec.sweep(t, ctx)
	t.Cleanup(func() { exec.sweep(t, context.Background()) })
	return exec
}

// drainReplaceLiveLane runs the production repo_dependency lane until every
// intent of the reader's generation is completed.
func drainReplaceLiveLane(t *testing.T, ctx context.Context, db *sql.DB, w replaceLiveWorld, exec replaceNeo4jExecutor, round string) {
	t.Helper()
	queue := reducerqueue.NewReducerQueue(SQLDB{DB: db}, "lane-12724-"+round, time.Minute)
	runner := refinalizeResetLaneRunner(db, queue, edgewriter.NewEdgeWriter(exec, 0), "12724-"+round)
	stop := startCausalFenceRunner(ctx, t, runner)
	defer stop()
	waitForCausalFence(t, ctx, func() bool {
		var pending int
		if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM shared_projection_intents
WHERE generation_id = $1 AND projection_domain = $2 AND completed_at IS NULL`,
			w.reader.genID, reducercontract.DomainRepoDependency).Scan(&pending); err != nil {
			t.Errorf("count pending intents: %v", err)
			return false
		}
		return pending == 0
	})
}

func TestSharedIntentGenerationReplaceNeo4jGraphTruthLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #12724 Neo4j graph-truth proof")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	exec := openReplaceNeo4j(t, ctx)
	db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
	w := seedReplaceLiveWorld(t, ctx, db)

	if err := w.store.UpsertEvidenceFacts(ctx, w.reader.genID, []relationships.EvidenceFact{
		replaceLiveRemoteState(replaceLiveOwnerA, "a"),
		replaceLiveRemoteState(replaceLiveOwnerB, "b"),
		replaceLiveUnrelatedFact(),
	}); err != nil {
		t.Fatalf("UpsertEvidenceFacts() error = %v", err)
	}
	mustResolveReplaceLive(t, ctx, db, w)
	drainReplaceLiveLane(t, ctx, db, w, exec, "baseline")
	assertReplaceLiveStrings(t, "baseline graph", exec.edges(t, ctx), []string{
		"DEPLOYS_FROM>" + replaceLiveConfig, "READS_CONFIG_FROM>" + replaceLiveOwnerA, "READS_CONFIG_FROM>" + replaceLiveOwnerB,
	})

	// Drop: owner-b no longer owns key b.
	if deleted := retractReplaceLive(t, ctx, w, replaceLiveRemoteState(replaceLiveOwnerA, "a")); deleted != 1 {
		t.Fatalf("drop retracted %d evidence rows, want 1", deleted)
	}
	mustResolveReplaceLive(t, ctx, db, w)
	drainReplaceLiveLane(t, ctx, db, w, exec, "drop")
	assertReplaceLiveStrings(t, "graph after drop", exec.edges(t, ctx), []string{
		"DEPLOYS_FROM>" + replaceLiveConfig, "READS_CONFIG_FROM>" + replaceLiveOwnerA,
	})

	// Move: key a moves from owner-a to owner-moved.
	moved := replaceLiveRemoteState(replaceLiveMoved, "a")
	if err := w.store.UpsertEvidenceFacts(ctx, w.reader.genID, []relationships.EvidenceFact{moved}); err != nil {
		t.Fatalf("UpsertEvidenceFacts(moved) error = %v", err)
	}
	if deleted := retractReplaceLive(t, ctx, w, moved); deleted != 1 {
		t.Fatalf("move retracted %d evidence rows, want 1", deleted)
	}
	mustResolveReplaceLive(t, ctx, db, w)
	drainReplaceLiveLane(t, ctx, db, w, exec, "move")
	assertReplaceLiveStrings(t, "graph after move", exec.edges(t, ctx), []string{
		"DEPLOYS_FROM>" + replaceLiveConfig, "READS_CONFIG_FROM>" + replaceLiveMoved,
	})

	// Ambiguity: a second owner claims key a, so no read survives.
	if deleted := retractReplaceLive(t, ctx, w); deleted != 1 {
		t.Fatalf("ambiguity retracted %d evidence rows, want 1", deleted)
	}
	mustResolveReplaceLive(t, ctx, db, w)
	drainReplaceLiveLane(t, ctx, db, w, exec, "ambiguity")
	assertReplaceLiveStrings(t, "graph after ambiguity", exec.edges(t, ctx), []string{"DEPLOYS_FROM>" + replaceLiveConfig})
}
