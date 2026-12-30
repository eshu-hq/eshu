// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package scoperetire_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/scoperetire"
	cypherretirement "github.com/eshu-hq/eshu/go/internal/storage/cypher/retirement"
	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

type liveNeo4jRunner struct {
	driver neo4j.DriverWithContext
	dbName string
}

func (r *liveNeo4jRunner) Run(ctx context.Context, query string, params map[string]any) ([]map[string]any, error) {
	session := r.driver.NewSession(ctx, neo4j.SessionConfig{
		AccessMode:   neo4j.AccessModeWrite,
		DatabaseName: r.dbName,
	})
	defer func() { _ = session.Close(ctx) }()
	res, err := session.ExecuteWrite(ctx, func(tx neo4j.ManagedTransaction) (any, error) {
		cursor, err := tx.Run(ctx, query, params)
		if err != nil {
			return nil, err
		}
		records, err := cursor.Collect(ctx)
		if err != nil {
			return nil, err
		}
		rows := make([]map[string]any, 0, len(records))
		for _, rec := range records {
			rows = append(rows, rec.AsMap())
		}
		return rows, nil
	})
	if err != nil {
		return nil, err
	}
	return res.([]map[string]any), nil
}

type liveNeo4jRetractor struct {
	runner *liveNeo4jRunner
}

func (r liveNeo4jRetractor) RetractScope(ctx context.Context, scopeID string, batchSize int) (scoperetire.GraphResult, error) {
	res, err := cypherretirement.RetractStandaloneScope(ctx, r.runner, scopeID, batchSize)
	if err != nil {
		return scoperetire.GraphResult{}, err
	}
	return scoperetire.GraphResult{
		RelationshipsDeleted: res.RelationshipsDeleted,
		NodesDeleted:         res.NodesDeleted,
		NodesDemoted:         res.NodesDemoted,
		StepCursor:           res.StepCursor,
	}, nil
}

type memoryRetirementStore struct {
	pending        *scoperetire.PendingRetirement
	events         []string
	nodesDeleted   int64
	relsDeleted    int64
	cursor         string
	purged         bool
	retryScheduled bool
}

func (s *memoryRetirementStore) ClaimNextPending(_ context.Context, _ string, _ time.Duration) (*scoperetire.PendingRetirement, error) {
	s.events = append(s.events, "claim")
	p := s.pending
	s.pending = nil
	return p, nil
}

func (s *memoryRetirementStore) RecordGraphRetracted(_ context.Context, _ string, _ string, nodesDeleted, relsDeleted int64, cursor string) error {
	s.events = append(s.events, "record_graph")
	s.nodesDeleted = nodesDeleted
	s.relsDeleted = relsDeleted
	s.cursor = cursor
	return nil
}

func (s *memoryRetirementStore) PurgeStandaloneScope(_ context.Context, _ string, _ string) (scoperetire.PurgeResult, error) {
	s.events = append(s.events, "purge")
	s.purged = true
	return scoperetire.PurgeResult{RowsDeleted: map[string]int64{"ingestion_scopes": 1}}, nil
}

func (s *memoryRetirementStore) ScheduleRetry(_ context.Context, _ string, _ string, _ string, _ time.Duration) error {
	s.events = append(s.events, "retry")
	s.retryScheduled = true
	return nil
}

func firstNonEmptyEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func TestRunnerEndToEndNeo4jLive(t *testing.T) {
	neoURI := firstNonEmptyEnv("NEO4J_URI", "ESHU_NEO4J_URI", "ESHU_CYPHER_BOLT_DSN")
	if neoURI == "" {
		t.Skip("set NEO4J_URI/ESHU_NEO4J_URI to run real Neo4j 5.26 scope retirement runner proof")
	}

	dbName := firstNonEmptyEnv("ESHU_NEO4J_DATABASE", "ESHU_LIVE_GRAPH_DATABASE", "ESHU_CYPHER_BOLT_DATABASE")
	if dbName == "" {
		dbName = "neo4j"
	}
	neoUser := firstNonEmptyEnv("NEO4J_USERNAME", "ESHU_NEO4J_USERNAME", "ESHU_NEO4J_USER")
	neoPass := firstNonEmptyEnv("NEO4J_PASSWORD", "ESHU_NEO4J_PASSWORD")
	auth := neo4j.NoAuth()
	if neoUser != "" || neoPass != "" {
		auth = neo4j.BasicAuth(neoUser, neoPass, "")
	}
	driver, err := neo4j.NewDriverWithContext(neoURI, auth)
	if err != nil {
		t.Fatalf("open neo4j driver: %v", err)
	}
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = driver.Close(closeCtx)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := driver.VerifyConnectivity(ctx); err != nil {
		t.Fatalf("verify neo4j connectivity: %v", err)
	}

	neoRunner := &liveNeo4jRunner{driver: driver, dbName: dbName}
	for _, ddl := range []string{
		`CREATE INDEX package_scope_id IF NOT EXISTS FOR (p:Package) ON (p.scope_id)`,
		`CREATE INDEX container_image_scope_id IF NOT EXISTS FOR (i:ContainerImage) ON (i.scope_id)`,
	} {
		if _, err := neoRunner.Run(ctx, ddl, nil); err != nil {
			t.Fatalf("ensure neo4j index: %v", err)
		}
	}
	if _, err := neoRunner.Run(ctx, `CALL db.awaitIndexes(30)`, nil); err != nil {
		t.Fatalf("db.awaitIndexes(30): %v", err)
	}

	tag := fmt.Sprintf("e2e12770neo-%d", time.Now().UnixNano())
	scopeA := "pkg-registry://npm/e2e-orphan-" + tag
	genA := "gen-e2e-a-" + tag
	scopeB := "pkg-registry://npm/e2e-sibling-" + tag
	genB := "gen-e2e-b-" + tag
	orphanPkgID := "pkg-e2e-orphan-" + tag
	sharedPkgID := "pkg-e2e-shared-" + tag
	activePkgID := "pkg-e2e-active-" + tag
	orphanImgID := "img-e2e-orphan-" + tag

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanCancel()
		_, _ = neoRunner.Run(cleanCtx, `MATCH (n) WHERE n.uid IN $uids DETACH DELETE n`, map[string]any{
			"uids": []string{orphanPkgID, sharedPkgID, activePkgID, orphanImgID},
		})
	})

	if _, err := neoRunner.Run(ctx, `
CREATE (op:Package {uid: $orphanPkgID, name: 'orphan', scope_id: $scopeA, generation_id: $genA})
CREATE (sp:Package {uid: $sharedPkgID, name: 'shared', scope_id: $scopeA, generation_id: $genA})
CREATE (ap:Package {uid: $activePkgID, name: 'active', scope_id: $scopeB, generation_id: $genB})
CREATE (oi:ContainerImage {uid: $orphanImgID, digest: 'sha256:e2e-orphan', scope_id: $scopeA, generation_id: $genA})
CREATE (op)-[:DEPENDS_ON {scope_id: $scopeA}]->(sp)
CREATE (ap)-[:DEPENDS_ON {scope_id: $scopeB}]->(sp)
`, map[string]any{
		"orphanPkgID": orphanPkgID,
		"sharedPkgID": sharedPkgID,
		"activePkgID": activePkgID,
		"orphanImgID": orphanImgID,
		"scopeA":      scopeA,
		"scopeB":      scopeB,
		"genA":        genA,
		"genB":        genB,
	}); err != nil {
		t.Fatalf("seed neo4j e2e graph: %v", err)
	}

	retID := "sr_e2e_neo_1"
	store := &memoryRetirementStore{
		pending: &scoperetire.PendingRetirement{
			RetirementID:  retID,
			ScopeID:       scopeA,
			ScopeIDHash:   sha256Hex(scopeA),
			CollectorKind: "package_registry",
			AttemptCount:  1,
		},
	}
	runner := &scoperetire.Runner{
		Store:          store,
		GraphRetractor: liveNeo4jRetractor{runner: neoRunner},
		Config: scoperetire.Config{
			LeaseOwner: "e2e-runner-neo-1",
			BatchSize:  100,
		},
	}
	cycleRes, err := runner.RunOnce(ctx)
	if err != nil {
		t.Fatalf("Runner.RunOnce: %v", err)
	}
	if !cycleRes.Claimed || cycleRes.RetirementID != retID || cycleRes.GraphNodesDeleted != 2 || cycleRes.GraphRelationshipsDeleted != 1 || cycleRes.GraphNodesDemoted != 1 {
		t.Fatalf("unexpected CycleResult: %+v", cycleRes)
	}
	if !store.purged || store.retryScheduled || store.nodesDeleted != 2 || store.relsDeleted != 1 {
		t.Fatalf("unexpected store state: %+v", store)
	}
	if strings.Join(store.events, ",") != "claim,record_graph,purge" {
		t.Fatalf("store transition order = %v, want [claim record_graph purge]", store.events)
	}

	neoRows, err := neoRunner.Run(ctx, `
OPTIONAL MATCH (op:Package {uid: $orphanPkgID})
OPTIONAL MATCH (oi:ContainerImage {uid: $orphanImgID})
OPTIONAL MATCH (sp:Package {uid: $sharedPkgID})
OPTIONAL MATCH (ap:Package {uid: $activePkgID})-[r:DEPENDS_ON]->(sp)
RETURN op IS NOT NULL AS orphanPkgExists,
       oi IS NOT NULL AS orphanImgExists,
       sp IS NOT NULL AS sharedPkgExists,
       sp.scope_id AS sharedScopeID,
       sp.generation_id AS sharedGenID,
       r.scope_id AS siblingEdgeScopeID
`, map[string]any{
		"orphanPkgID": orphanPkgID,
		"orphanImgID": orphanImgID,
		"sharedPkgID": sharedPkgID,
		"activePkgID": activePkgID,
	})
	if err != nil || len(neoRows) != 1 {
		t.Fatalf("verify neo4j post-e2e: rows=%+v err=%v", neoRows, err)
	}
	if neoRows[0]["orphanPkgExists"] != false || neoRows[0]["orphanImgExists"] != false {
		t.Fatalf("orphan Neo4j nodes survived: %+v", neoRows[0])
	}
	if neoRows[0]["sharedPkgExists"] != true || neoRows[0]["sharedScopeID"] != nil || neoRows[0]["sharedGenID"] != nil {
		t.Fatalf("shared Neo4j Package not properly demoted: %+v", neoRows[0])
	}
	if neoRows[0]["siblingEdgeScopeID"] != scopeB {
		t.Fatalf("sibling scopeB Neo4j edge damaged: %+v", neoRows[0])
	}
}
