// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package cypher

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

type boltScopeRetractRunner struct {
	driver neo4j.DriverWithContext
	dbName string
}

func (r *boltScopeRetractRunner) Run(ctx context.Context, query string, params map[string]any) ([]map[string]any, error) {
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

func openScopeRetirementNeo4j(t *testing.T) (neo4j.DriverWithContext, string) {
	t.Helper()
	uri := firstNonEmptyEnv("NEO4J_URI", "ESHU_NEO4J_URI", "ESHU_CYPHER_BOLT_DSN")
	if uri == "" {
		t.Skip("set NEO4J_URI/ESHU_NEO4J_URI to run live Neo4j scope retirement proof")
	}
	dbName := firstNonEmptyEnv("ESHU_NEO4J_DATABASE", "ESHU_LIVE_GRAPH_DATABASE", "ESHU_CYPHER_BOLT_DATABASE")
	if dbName == "" {
		dbName = "neo4j"
	}
	user := firstNonEmptyEnv("NEO4J_USERNAME", "ESHU_NEO4J_USERNAME")
	pass := firstNonEmptyEnv("NEO4J_PASSWORD", "ESHU_NEO4J_PASSWORD")
	auth := neo4j.NoAuth()
	if user != "" || pass != "" {
		auth = neo4j.BasicAuth(user, pass, "")
	}
	driver, err := neo4j.NewDriverWithContext(uri, auth)
	if err != nil {
		t.Fatalf("open neo4j driver %q: %v", uri, err)
	}
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = driver.Close(closeCtx)
	})
	verifyCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := driver.VerifyConnectivity(verifyCtx); err != nil {
		t.Fatalf("verify neo4j connectivity %q: %v", uri, err)
	}
	return driver, dbName
}

func firstNonEmptyEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func TestScopeRetirementGraphRetractLive(t *testing.T) {
	driver, dbName := openScopeRetirementNeo4j(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	w := &boltScopeRetractRunner{driver: driver, dbName: dbName}

	// Ensure all 11 new scope_id indexes exist and reach ONLINE.
	for _, ddl := range []string{
		`CREATE INDEX package_scope_id IF NOT EXISTS FOR (p:Package) ON (p.scope_id)`,
		`CREATE INDEX package_version_scope_id IF NOT EXISTS FOR (v:PackageVersion) ON (v.scope_id)`,
		`CREATE INDEX package_dependency_scope_id IF NOT EXISTS FOR (d:PackageDependency) ON (d.scope_id)`,
		`CREATE INDEX package_artifact_scope_id IF NOT EXISTS FOR (a:PackageArtifact) ON (a.scope_id)`,
		`CREATE INDEX container_image_scope_id IF NOT EXISTS FOR (i:ContainerImage) ON (i.scope_id)`,
		`CREATE INDEX container_image_index_scope_id IF NOT EXISTS FOR (i:ContainerImageIndex) ON (i.scope_id)`,
		`CREATE INDEX container_image_descriptor_scope_id IF NOT EXISTS FOR (d:ContainerImageDescriptor) ON (d.scope_id)`,
		`CREATE INDEX container_image_tag_observation_scope_id IF NOT EXISTS FOR (t:ContainerImageTagObservation) ON (t.scope_id)`,
		`CREATE INDEX sbom_document_scope_id IF NOT EXISTS FOR (s:SBOMDocument) ON (s.scope_id)`,
		`CREATE INDEX attestation_scope_id IF NOT EXISTS FOR (a:Attestation) ON (a.scope_id)`,
		`CREATE INDEX security_alert_scope_id IF NOT EXISTS FOR (a:SecurityAlert) ON (a.scope_id)`,
	} {
		if _, err := w.Run(ctx, ddl, nil); err != nil {
			t.Fatalf("ensure index %q: %v", ddl, err)
		}
	}
	_, _ = w.Run(ctx, `CALL db.awaitIndexes(30)`, nil)

	tag := fmt.Sprintf("sr12770-%d", time.Now().UnixNano())
	scopeA := "pkg-registry://npm/orphan-" + tag
	scopeB := "pkg-registry://npm/active-" + tag
	orphanPkgID := "pkg-orphan-" + tag
	sharedPkgID := "pkg-shared-" + tag
	activePkgID := "pkg-active-" + tag
	orphanImgID := "img-orphan-" + tag

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanCancel()
		_, _ = w.Run(cleanCtx, `MATCH (n) WHERE n.uid IN $uids DETACH DELETE n`, map[string]any{
			"uids": []string{orphanPkgID, sharedPkgID, activePkgID, orphanImgID},
		})
	})

	_, err := w.Run(ctx, `
CREATE (op:Package {uid: $orphanPkgID, name: 'orphan', scope_id: $scopeA, generation_id: 'gen-a'})
CREATE (sp:Package {uid: $sharedPkgID, name: 'shared', scope_id: $scopeA, generation_id: 'gen-a'})
CREATE (ap:Package {uid: $activePkgID, name: 'active', scope_id: $scopeB, generation_id: 'gen-b'})
CREATE (oi:ContainerImage {uid: $orphanImgID, digest: 'sha256:orphan', scope_id: $scopeA, generation_id: 'gen-a'})
CREATE (op)-[:DEPENDS_ON {scope_id: $scopeA}]->(sp)
CREATE (ap)-[:DEPENDS_ON {scope_id: $scopeB}]->(sp)
`, map[string]any{
		"orphanPkgID": orphanPkgID,
		"sharedPkgID": sharedPkgID,
		"activePkgID": activePkgID,
		"orphanImgID": orphanImgID,
		"scopeA":      scopeA,
		"scopeB":      scopeB,
	})
	if err != nil {
		t.Fatalf("seed neo4j graph: %v", err)
	}

	// Capture PROFILE proving NodeIndexSeek on new scope_id index.
	profileSession := driver.NewSession(ctx, neo4j.SessionConfig{
		AccessMode:   neo4j.AccessModeRead,
		DatabaseName: dbName,
	})
	defer func() { _ = profileSession.Close(ctx) }()
	profRes, err := profileSession.Run(ctx, "PROFILE "+ScopeRetirementCountLabelNodesCypher("Package"), map[string]any{"scope_id": scopeA})
	if err != nil {
		t.Fatalf("PROFILE Package scope_id seek: %v", err)
	}
	summary, err := profRes.Consume(ctx)
	if err != nil {
		t.Fatalf("PROFILE consume: %v", err)
	}
	planText := formatNeo4jPlan(summary.Profile(), 0)
	t.Logf("Neo4j PROFILE Package scope_id:\n%s", planText)
	if !strings.Contains(planText, "IndexSeek") {
		t.Fatalf("expected IndexSeek in Neo4j PROFILE, got:\n%s", planText)
	}

	// Read-only preview before retraction.
	preview, err := PreviewStandaloneScopeGraph(ctx, w, scopeA)
	if err != nil {
		t.Fatalf("PreviewStandaloneScopeGraph: %v", err)
	}
	if preview.Relationships != 1 || preview.Nodes != 3 {
		t.Fatalf("preview = %+v, want {Nodes:3 Relationships:1}", preview)
	}

	// First retraction run.
	first, err := RetractStandaloneScope(ctx, w, scopeA, 100)
	if err != nil {
		t.Fatalf("RetractStandaloneScope first: %v", err)
	}
	if first.RelationshipsDeleted != 1 || first.NodesDeleted != 2 || first.NodesDemoted != 1 {
		t.Fatalf("first retraction = %+v, want rels=1 nodesDeleted=2 nodesDemoted=1", first)
	}

	// Verify sharedPkg survived demoted with scopeB edge intact, and orphan nodes are gone.
	rows, err := w.Run(ctx, `
OPTIONAL MATCH (op:Package {uid: $orphanPkgID})
OPTIONAL MATCH (oi:ContainerImage {uid: $orphanImgID})
OPTIONAL MATCH (sp:Package {uid: $sharedPkgID})
OPTIONAL MATCH (ap:Package {uid: $activePkgID})-[r:DEPENDS_ON]->(sp)
RETURN op IS NOT NULL AS orphanPkgExists,
       oi IS NOT NULL AS orphanImgExists,
       sp IS NOT NULL AS sharedPkgExists,
       sp.scope_id AS sharedScopeID,
       sp.generation_id AS sharedGenID,
       r.scope_id AS activeEdgeScopeID
`, map[string]any{
		"orphanPkgID": orphanPkgID,
		"orphanImgID": orphanImgID,
		"sharedPkgID": sharedPkgID,
		"activePkgID": activePkgID,
	})
	if err != nil || len(rows) != 1 {
		t.Fatalf("verify post-retract graph: rows=%+v err=%v", rows, err)
	}
	row := rows[0]
	if row["orphanPkgExists"] != false || row["orphanImgExists"] != false {
		t.Fatalf("orphan nodes survived: %+v", row)
	}
	if row["sharedPkgExists"] != true || row["sharedScopeID"] != nil || row["sharedGenID"] != nil {
		t.Fatalf("shared Package not properly demoted: %+v", row)
	}
	if row["activeEdgeScopeID"] != scopeB {
		t.Fatalf("sibling scopeB edge damaged: %+v", row)
	}

	// Second retraction run is an idempotent no-op.
	second, err := RetractStandaloneScope(ctx, w, scopeA, 100)
	if err != nil {
		t.Fatalf("RetractStandaloneScope second: %v", err)
	}
	if second.RelationshipsDeleted != 0 || second.NodesDeleted != 0 || second.NodesDemoted != 0 {
		t.Fatalf("second retraction not a no-op: %+v", second)
	}
}

func formatNeo4jPlan(plan neo4j.ProfiledPlan, depth int) string {
	if plan == nil {
		return "<nil>"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s%s (dbHits=%d, rows=%d, idents=%v)\n",
		strings.Repeat("  ", depth), plan.Operator(), plan.DbHits(), plan.Records(), plan.Identifiers())
	for _, child := range plan.Children() {
		b.WriteString(formatNeo4jPlan(child, depth+1))
	}
	return b.String()
}
