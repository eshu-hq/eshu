// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package scoperetire_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/scoperetire"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

type livePGStoreAdapter struct {
	store postgres.ScopeRetirementStore
}

func (a livePGStoreAdapter) ClaimNextPending(ctx context.Context, leaseOwner string, leaseTTL time.Duration) (*scoperetire.PendingRetirement, error) {
	rec, err := a.store.ClaimNextPending(ctx, leaseOwner, leaseTTL)
	if err != nil || rec == nil {
		return nil, err
	}
	return &scoperetire.PendingRetirement{
		RetirementID:  rec.RetirementID,
		ScopeID:       rec.ScopeID,
		ScopeIDHash:   rec.ScopeIDHash,
		CollectorKind: rec.CollectorKind,
		AttemptCount:  rec.AttemptCount,
	}, nil
}

func (a livePGStoreAdapter) RecordGraphRetracted(ctx context.Context, retirementID, leaseOwner string, nodesDeleted, relsDeleted int64, cursor string) error {
	return a.store.RecordGraphRetracted(ctx, retirementID, leaseOwner, nodesDeleted, relsDeleted, cursor)
}

func (a livePGStoreAdapter) PurgeStandaloneScope(ctx context.Context, retirementID, leaseOwner string) (scoperetire.PurgeResult, error) {
	rec, err := a.store.PurgeStandaloneScope(ctx, retirementID, leaseOwner)
	if err != nil {
		if errors.Is(err, postgres.ErrScopeRetirementLiveWorkAdmitted) {
			return scoperetire.PurgeResult{}, fmt.Errorf("%w: %w", scoperetire.ErrLiveWorkAdmitted, err)
		}
		return scoperetire.PurgeResult{}, err
	}
	return scoperetire.PurgeResult{RowsDeleted: rec.RowsDeleted}, nil
}

func (a livePGStoreAdapter) ScheduleRetry(ctx context.Context, retirementID, leaseOwner, errorClass string, backoff time.Duration) error {
	return a.store.ScheduleRetry(ctx, retirementID, leaseOwner, errorClass, backoff)
}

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
	res, err := sourcecypher.RetractStandaloneScope(ctx, r.runner, scopeID, batchSize)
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

func firstNonEmptyEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func TestRunnerEndToEndPostgresAndNeo4jLive(t *testing.T) {
	pgDSN := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if pgDSN == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run real PG18 + Neo4j 5.26 scope retirement E2E proof")
	}
	optIn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DISPOSABLE"))
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run real PG18 + Neo4j 5.26 scope retirement E2E proof")
	}
	neoURI := firstNonEmptyEnv("NEO4J_URI", "ESHU_NEO4J_URI", "ESHU_CYPHER_BOLT_DSN")
	if neoURI == "" {
		t.Skip("set NEO4J_URI/ESHU_NEO4J_URI to run real PG18 + Neo4j 5.26 scope retirement E2E proof")
	}

	adminDSN, err := postgresproof.WithDatabase(pgDSN, "postgres")
	if err != nil {
		t.Fatalf("derive postgres admin DSN: %v", err)
	}
	_, pgDB := postgresproof.OpenDisposableBootstrapDatabase(t, adminDSN, optIn, 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
		return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
	})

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

	tag := fmt.Sprintf("e2e12770-%d", time.Now().UnixNano())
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

	// Seed real PG18 rows for scopeA and sibling scopeB.
	now := time.Now().UTC()
	for _, s := range []struct{ id, gen, suffix string }{{scopeA, genA, "a"}, {scopeB, genB, "b"}} {
		if _, err := pgDB.ExecContext(ctx, `INSERT INTO ingestion_scopes
			(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
			VALUES ($1, 'package_registry', 'package_registry', $1, 'package_registry', $1, $2, $2, 'active', $3, '{}'::jsonb)`,
			s.id, now, s.gen); err != nil {
			t.Fatalf("seed ingestion_scopes %s: %v", s.id, err)
		}
		if _, err := pgDB.ExecContext(ctx, `INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
			VALUES ($1, $2, 'snapshot', $3, $3, 'active', '{}'::jsonb)`,
			s.gen, s.id, now); err != nil {
			t.Fatalf("seed scope_generations %s: %v", s.id, err)
		}
		if _, err := pgDB.ExecContext(ctx, `INSERT INTO fact_records
			(fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, source_system, source_fact_key, domain_family, observed_at, ingested_at, is_tombstone, payload)
			VALUES ($1, $2, $3, 'sbom.component', $4, '1.0.0', 'package_registry', 'package_registry', $4, 'supply_chain', $5, $5, false, '{}'::jsonb)`,
			"fact-e2e-"+s.suffix, s.id, s.gen, "k-"+s.suffix, now); err != nil {
			t.Fatalf("seed fact_records %s: %v", s.id, err)
		}
		if _, err := pgDB.ExecContext(ctx, `INSERT INTO vulnerability_source_state_packages
			(collector_instance_id, scope_id, ecosystem, package_name)
			VALUES ('vuln-e2e-1', $1, 'npm', 'pkg-' || $2)`, s.id, s.suffix); err != nil {
			t.Fatalf("seed vulnerability_source_state_packages %s: %v", s.id, err)
		}
	}

	// Seed real Neo4j 5.26 graph for scopeA (orphan + shared) and sibling scopeB.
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

	// Producer: FenceScopes on real PG18.
	pgStore := postgres.NewScopeRetirementStore(postgres.SQLDB{DB: pgDB}, postgres.SQLDB{DB: pgDB})
	retID := "sr_e2e_1"
	fenced, err := pgStore.FenceScopes(ctx, postgres.ScopeRetirementFenceRequest{
		Items:              []postgres.ScopeRetirementMarkItem{{RetirementID: retID, ScopeID: scopeA, ScopeIDHash: sha256Hex(scopeA)}},
		ReasonCode:         postgres.RetirementReasonOperatorRetired,
		ReasonHash:         sha256Hex("e2e orphan cleanup"),
		ActorClass:         "operator",
		ActorIDHash:        sha256Hex("op-e2e"),
		IdempotencyKeyHash: sha256Hex("idem-e2e-" + tag),
	})
	if err != nil || len(fenced.Retirements) != 1 || fenced.Retirements[0].State != postgres.ScopeRetirementStatePending {
		t.Fatalf("FenceScopes = (%+v, %v), want 1 pending tombstone", fenced, err)
	}

	// Consumer: production Runner.RunOnce against real PG18 + real Neo4j 5.26.
	runner := &scoperetire.Runner{
		Store:          livePGStoreAdapter{store: pgStore},
		GraphRetractor: liveNeo4jRetractor{runner: neoRunner},
		Config: scoperetire.Config{
			LeaseOwner: "e2e-runner-1",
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

	// Status readback from real PG18.
	got, err := pgStore.GetByID(ctx, retID)
	if err != nil || got == nil {
		t.Fatalf("GetByID(%s) = (%+v, %v)", retID, got, err)
	}
	if got.State != postgres.ScopeRetirementStateComplete || got.Phase != postgres.ScopeRetirementPhaseComplete || got.RetiredAt == nil {
		t.Fatalf("tombstone status = %+v, want complete/complete with retired_at", got)
	}
	if got.GraphNodesDeleted != 2 || got.GraphRelationshipsDeleted != 1 || got.AttemptCount != 1 {
		t.Fatalf("tombstone counts = nodes:%d rels:%d attempts:%d, want 2/1/1", got.GraphNodesDeleted, got.GraphRelationshipsDeleted, got.AttemptCount)
	}
	if got.RowsDeleted["ingestion_scopes"] != 1 || got.RowsDeleted["vulnerability_source_state_packages"] != 1 {
		t.Fatalf("tombstone rows_deleted = %+v", got.RowsDeleted)
	}

	// Verify real Neo4j 5.26 state: orphans deleted, shared Package demoted, scopeB edge intact.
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

	// Verify real PG18 state: scopeA purged, sibling scopeB survived intact.
	for _, tbl := range []string{"ingestion_scopes", "scope_generations", "fact_records", "vulnerability_source_state_packages"} {
		var cntA, cntB int64
		if err := pgDB.QueryRowContext(ctx, "SELECT count(*) FROM "+tbl+" WHERE scope_id = $1", scopeA).Scan(&cntA); err != nil {
			t.Fatalf("count %s scopeA: %v", tbl, err)
		}
		if err := pgDB.QueryRowContext(ctx, "SELECT count(*) FROM "+tbl+" WHERE scope_id = $1", scopeB).Scan(&cntB); err != nil {
			t.Fatalf("count %s scopeB: %v", tbl, err)
		}
		if cntA != 0 || cntB != 1 {
			t.Fatalf("PG18 table %s counts = (scopeA:%d, scopeB:%d), want (0, 1)", tbl, cntA, cntB)
		}
	}
}
