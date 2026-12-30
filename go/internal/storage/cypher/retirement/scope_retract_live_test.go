// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package retirement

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
	user := firstNonEmptyEnv("NEO4J_USERNAME", "ESHU_NEO4J_USERNAME", "ESHU_NEO4J_USER")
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

func profileNeo4jQuery(
	t *testing.T,
	ctx context.Context,
	driver neo4j.DriverWithContext,
	dbName string,
	accessMode neo4j.AccessMode,
	query string,
	params map[string]any,
) string {
	t.Helper()
	session := driver.NewSession(ctx, neo4j.SessionConfig{
		AccessMode:   accessMode,
		DatabaseName: dbName,
	})
	defer func() { _ = session.Close(ctx) }()
	res, err := session.Run(ctx, "PROFILE "+query, params)
	if err != nil {
		t.Fatalf("PROFILE %q: %v", query, err)
	}
	summary, err := res.Consume(ctx)
	if err != nil {
		t.Fatalf("PROFILE consume %q: %v", query, err)
	}
	return formatNeo4jPlan(summary.Profile(), 0)
}

func assertIndexedNoScanPlan(t *testing.T, label, planText string) {
	t.Helper()
	if !strings.Contains(planText, "NodeIndexSeek") {
		t.Fatalf("%s PROFILE missing NodeIndexSeek:\n%s", label, planText)
	}
	for _, forbidden := range []string{"AllRelationshipsScan", "NodeByLabelScan", "AllNodesScan"} {
		if strings.Contains(planText, forbidden) {
			t.Fatalf("%s PROFILE contains forbidden scan operator %s:\n%s", label, forbidden, planText)
		}
	}
}

func TestScopeRetirementGraphRetractLive(t *testing.T) {
	driver, dbName := openScopeRetirementNeo4j(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	w := &boltScopeRetractRunner{driver: driver, dbName: dbName}

	// Ensure all 14 newly added scope_id indexes (plus digest indexes for SBOM
	// CONTAINS_COMPONENT anchoring) exist and reach ONLINE.
	newIndexLabels := []struct {
		label string
		ddl   string
	}{
		{"Package", `CREATE INDEX package_scope_id IF NOT EXISTS FOR (p:Package) ON (p.scope_id)`},
		{"PackageVersion", `CREATE INDEX package_version_scope_id IF NOT EXISTS FOR (v:PackageVersion) ON (v.scope_id)`},
		{"PackageDependency", `CREATE INDEX package_dependency_scope_id IF NOT EXISTS FOR (d:PackageDependency) ON (d.scope_id)`},
		{"PackageArtifact", `CREATE INDEX package_artifact_scope_id IF NOT EXISTS FOR (a:PackageArtifact) ON (a.scope_id)`},
		{"RegistryEvent", `CREATE INDEX registry_event_scope_id IF NOT EXISTS FOR (e:RegistryEvent) ON (e.scope_id)`},
		{"ContainerImage", `CREATE INDEX container_image_scope_id IF NOT EXISTS FOR (i:ContainerImage) ON (i.scope_id)`},
		{"ContainerImageIndex", `CREATE INDEX container_image_index_scope_id IF NOT EXISTS FOR (i:ContainerImageIndex) ON (i.scope_id)`},
		{"ContainerImageDescriptor", `CREATE INDEX container_image_descriptor_scope_id IF NOT EXISTS FOR (d:ContainerImageDescriptor) ON (d.scope_id)`},
		{"ContainerImageTagObservation", `CREATE INDEX container_image_tag_observation_scope_id IF NOT EXISTS FOR (t:ContainerImageTagObservation) ON (t.scope_id)`},
		{"OciRegistryRepository", `CREATE INDEX oci_registry_repository_scope_id IF NOT EXISTS FOR (r:OciRegistryRepository) ON (r.scope_id)`},
		{"OciImageReferrer", `CREATE INDEX oci_image_referrer_scope_id IF NOT EXISTS FOR (ref:OciImageReferrer) ON (ref.scope_id)`},
		{"SBOMDocument", `CREATE INDEX sbom_document_scope_id IF NOT EXISTS FOR (s:SBOMDocument) ON (s.scope_id)`},
		{"Attestation", `CREATE INDEX attestation_scope_id IF NOT EXISTS FOR (a:Attestation) ON (a.scope_id)`},
		{"SecurityAlert", `CREATE INDEX security_alert_scope_id IF NOT EXISTS FOR (a:SecurityAlert) ON (a.scope_id)`},
	}
	for _, idx := range newIndexLabels {
		if _, err := w.Run(ctx, idx.ddl, nil); err != nil {
			t.Fatalf("ensure index %s: %v", idx.label, err)
		}
	}
	for _, ddl := range []string{
		`CREATE INDEX container_image_digest IF NOT EXISTS FOR (i:ContainerImage) ON (i.digest)`,
		`CREATE INDEX container_image_index_digest IF NOT EXISTS FOR (i:ContainerImageIndex) ON (i.digest)`,
	} {
		if _, err := w.Run(ctx, ddl, nil); err != nil {
			t.Fatalf("ensure digest index %q: %v", ddl, err)
		}
	}
	if _, err := w.Run(ctx, `CALL db.awaitIndexes(30)`, nil); err != nil {
		t.Fatalf("db.awaitIndexes(30): %v", err)
	}

	tag := fmt.Sprintf("sr12770-%d", time.Now().UnixNano())
	scopeA := "pkg-registry://npm/orphan-" + tag
	scopeB := "pkg-registry://npm/active-" + tag
	scopeAlert := "security-alert://github/acme-" + tag
	scopeSBOM := "sbom://ghcr.io/acme/app-" + tag
	orphanPkgID := "pkg-orphan-" + tag
	orphanVerID := "pkgver-orphan-" + tag
	sharedPkgID := "pkg-shared-" + tag
	activePkgID := "pkg-active-" + tag
	orphanImgID := "img-orphan-" + tag
	activeImgID := "img-active-" + tag
	activeImgDigest := "sha256:active-" + tag
	repoID := "repo-survives-" + tag
	alertID := "alert-orphan-" + tag
	sbomID := "sbom-orphan-" + tag

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanCancel()
		_, _ = w.Run(cleanCtx, `MATCH (n) WHERE n.uid IN $uids OR n.id IN $ids DETACH DELETE n`, map[string]any{
			"uids": []string{orphanPkgID, orphanVerID, sharedPkgID, activePkgID, orphanImgID, activeImgID},
			"ids":  []string{repoID, alertID, sbomID},
		})
	})

	_, err := w.Run(ctx, `
CREATE (op:Package {uid: $orphanPkgID, name: 'orphan', scope_id: $scopeA, generation_id: 'gen-a'})
CREATE (ov:PackageVersion {uid: $orphanVerID, version: '1.0.0', scope_id: $scopeA, generation_id: 'gen-a'})
CREATE (sp:Package {uid: $sharedPkgID, name: 'shared', scope_id: $scopeA, generation_id: 'gen-a'})
CREATE (ap:Package {uid: $activePkgID, name: 'active', scope_id: $scopeB, generation_id: 'gen-b'})
CREATE (oi:ContainerImage {uid: $orphanImgID, digest: 'sha256:orphan', scope_id: $scopeA, generation_id: 'gen-a'})
CREATE (ai:ContainerImage {uid: $activeImgID, digest: $activeImgDigest, scope_id: $scopeB, generation_id: 'gen-b'})
CREATE (repo:Repository {id: $repoID, name: 'acme/app'})
CREATE (al:SecurityAlert {id: $alertID, scope_id: $scopeAlert, generation_id: 'gen-al'})
CREATE (sb:SBOMDocument {id: $sbomID, subject_digest: $activeImgDigest, scope_id: $scopeSBOM, generation_id: 'gen-sb'})
CREATE (op)-[:DEPENDS_ON {scope_id: $scopeA}]->(sp)
CREATE (op)-[:HAS_VERSION {scope_id: $scopeA}]->(ov)
CREATE (ap)-[:DEPENDS_ON {scope_id: $scopeB}]->(sp)
CREATE (al)-[:FLAGS_REPOSITORY {scope_id: $scopeAlert}]->(repo)
CREATE (ai)-[:HAS_SBOM {scope_id: $scopeSBOM}]->(sb)
CREATE (ai)-[:CONTAINS_COMPONENT {document_id: $sbomID, scope_id: $scopeSBOM}]->(ap)
`, map[string]any{
		"orphanPkgID":     orphanPkgID,
		"orphanVerID":     orphanVerID,
		"sharedPkgID":     sharedPkgID,
		"activePkgID":     activePkgID,
		"orphanImgID":     orphanImgID,
		"activeImgID":     activeImgID,
		"activeImgDigest": activeImgDigest,
		"repoID":          repoID,
		"alertID":         alertID,
		"sbomID":          sbomID,
		"scopeA":          scopeA,
		"scopeB":          scopeB,
		"scopeAlert":      scopeAlert,
		"scopeSBOM":       scopeSBOM,
	})
	if err != nil {
		t.Fatalf("seed neo4j graph: %v", err)
	}

	// F6: PROFILE ALL 14 newly added scope_id indexes and assert NodeIndexSeek
	// with zero label/all-node/all-relationship scans.
	for _, idx := range newIndexLabels {
		planText := profileNeo4jQuery(t, ctx, driver, dbName, neo4j.AccessModeRead,
			ScopeRetirementCountLabelNodesCypher(idx.label), map[string]any{"scope_id": scopeA})
		t.Logf("Neo4j PROFILE node seek %s:\n%s", idx.label, planText)
		assertIndexedNoScanPlan(t, "node:"+idx.label, planText)
	}

	// F4: PROFILE anchored incident-edge preview and anchored edge-delete queries.
	edgePreviewPlan := profileNeo4jQuery(t, ctx, driver, dbName, neo4j.AccessModeRead,
		ScopeRetirementCountLabelEdgesCypher("Package"), map[string]any{"scope_id": scopeA})
	t.Logf("Neo4j PROFILE anchored edge preview Package:\n%s", edgePreviewPlan)
	assertIndexedNoScanPlan(t, "edge-preview:Package", edgePreviewPlan)

	edgeDeletePlan := profileNeo4jQuery(t, ctx, driver, dbName, neo4j.AccessModeWrite,
		ScopeRetirementDeleteLabelEdgesCypher("Package"), map[string]any{"scope_id": "nonexistent-" + tag, "batch_size": 100})
	t.Logf("Neo4j PROFILE anchored edge delete Package:\n%s", edgeDeletePlan)
	assertIndexedNoScanPlan(t, "edge-delete:Package", edgeDeletePlan)

	sbomEdgeDeletePlan := profileNeo4jQuery(t, ctx, driver, dbName, neo4j.AccessModeWrite,
		ScopeRetirementDeleteSBOMComponentEdgesCypher("ContainerImage"), map[string]any{"scope_id": "nonexistent-" + tag, "batch_size": 100})
	t.Logf("Neo4j PROFILE anchored SBOM CONTAINS_COMPONENT delete:\n%s", sbomEdgeDeletePlan)
	assertIndexedNoScanPlan(t, "edge-delete:SBOM-CONTAINS_COMPONENT", sbomEdgeDeletePlan)

	// Read-only preview before retraction:
	// scopeA has 4 nodes (op, ov, sp, oi) and 2 edges:
	//   (op:Package)-[:DEPENDS_ON]->(sp:Package) and (op:Package)-[:HAS_VERSION]->(ov:PackageVersion).
	// Cross-label edge (op -> ov) MUST be counted once (not twice!).
	preview, err := PreviewStandaloneScopeGraph(ctx, w, scopeA)
	if err != nil {
		t.Fatalf("PreviewStandaloneScopeGraph(scopeA): %v", err)
	}
	if preview.Relationships != 2 || preview.Nodes != 4 {
		t.Fatalf("preview(scopeA) = %+v, want {Nodes:4 Relationships:2}", preview)
	}

	// Retract scopeA.
	first, err := RetractStandaloneScope(ctx, w, scopeA, 100)
	if err != nil {
		t.Fatalf("RetractStandaloneScope(scopeA) first: %v", err)
	}
	if first.RelationshipsDeleted != 2 || first.NodesDeleted != 3 || first.NodesDemoted != 1 {
		t.Fatalf("first retraction(scopeA) = %+v, want rels=2 nodesDeleted=3 nodesDemoted=1", first)
	}

	// Verify sharedPkg survived demoted with scopeB edge intact, and orphan nodes are gone.
	rows, err := w.Run(ctx, `
OPTIONAL MATCH (op:Package {uid: $orphanPkgID})
OPTIONAL MATCH (ov:PackageVersion {uid: $orphanVerID})
OPTIONAL MATCH (oi:ContainerImage {uid: $orphanImgID})
OPTIONAL MATCH (sp:Package {uid: $sharedPkgID})
OPTIONAL MATCH (ap:Package {uid: $activePkgID})-[r:DEPENDS_ON]->(sp)
RETURN op IS NOT NULL AS orphanPkgExists,
       ov IS NOT NULL AS orphanVerExists,
       oi IS NOT NULL AS orphanImgExists,
       sp IS NOT NULL AS sharedPkgExists,
       sp.scope_id AS sharedScopeID,
       sp.generation_id AS sharedGenID,
       r.scope_id AS activeEdgeScopeID
`, map[string]any{
		"orphanPkgID": orphanPkgID,
		"orphanVerID": orphanVerID,
		"orphanImgID": orphanImgID,
		"sharedPkgID": sharedPkgID,
		"activePkgID": activePkgID,
	})
	if err != nil || len(rows) != 1 {
		t.Fatalf("verify post-retract graph: rows=%+v err=%v", rows, err)
	}
	row := rows[0]
	if row["orphanPkgExists"] != false || row["orphanVerExists"] != false || row["orphanImgExists"] != false {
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
		t.Fatalf("RetractStandaloneScope(scopeA) second: %v", err)
	}
	if second.RelationshipsDeleted != 0 || second.NodesDeleted != 0 || second.NodesDemoted != 0 {
		t.Fatalf("second retraction not a no-op: %+v", second)
	}

	// Verify SecurityAlert -> FLAGS_REPOSITORY -> Repository anchor coverage:
	// retracting scopeAlert deletes FLAGS_REPOSITORY and SecurityAlert while Repository survives.
	alertPreview, err := PreviewStandaloneScopeGraph(ctx, w, scopeAlert)
	if err != nil {
		t.Fatalf("PreviewStandaloneScopeGraph(scopeAlert): %v", err)
	}
	if alertPreview.Nodes != 1 || alertPreview.Relationships != 1 {
		t.Fatalf("preview(scopeAlert) = %+v, want {Nodes:1 Relationships:1}", alertPreview)
	}
	alertRes, err := RetractStandaloneScope(ctx, w, scopeAlert, 100)
	if err != nil {
		t.Fatalf("RetractStandaloneScope(scopeAlert): %v", err)
	}
	if alertRes.RelationshipsDeleted != 1 || alertRes.NodesDeleted != 1 || alertRes.NodesDemoted != 0 {
		t.Fatalf("retract(scopeAlert) = %+v, want rels=1 nodesDeleted=1 nodesDemoted=0", alertRes)
	}
	repoRows, err := w.Run(ctx, `MATCH (repo:Repository {id: $repoID}) RETURN count(repo) AS c`, map[string]any{"repoID": repoID})
	if err != nil || len(repoRows) != 1 || repoRows[0]["c"] != int64(1) {
		t.Fatalf("Repository did not survive SecurityAlert retraction: rows=%+v err=%v", repoRows, err)
	}

	// Verify SBOMDocument + cross-endpoint CONTAINS_COMPONENT anchor coverage:
	// retracting scopeSBOM deletes both HAS_SBOM and CONTAINS_COMPONENT plus SBOMDocument
	// while ContainerImage(scopeB) and Package(scopeB) survive untouched.
	sbomPreview, err := PreviewStandaloneScopeGraph(ctx, w, scopeSBOM)
	if err != nil {
		t.Fatalf("PreviewStandaloneScopeGraph(scopeSBOM): %v", err)
	}
	if sbomPreview.Nodes != 1 || sbomPreview.Relationships != 2 {
		t.Fatalf("preview(scopeSBOM) = %+v, want {Nodes:1 Relationships:2}", sbomPreview)
	}
	sbomRes, err := RetractStandaloneScope(ctx, w, scopeSBOM, 100)
	if err != nil {
		t.Fatalf("RetractStandaloneScope(scopeSBOM): %v", err)
	}
	if sbomRes.RelationshipsDeleted != 2 || sbomRes.NodesDeleted != 1 || sbomRes.NodesDemoted != 0 {
		t.Fatalf("retract(scopeSBOM) = %+v, want rels=2 nodesDeleted=1 nodesDemoted=0", sbomRes)
	}
	sbomVerify, err := w.Run(ctx, `
OPTIONAL MATCH (sb:SBOMDocument {id: $sbomID})
OPTIONAL MATCH (ai:ContainerImage {uid: $activeImgID})
OPTIONAL MATCH (ap:Package {uid: $activePkgID})
OPTIONAL MATCH (ai)-[cc:CONTAINS_COMPONENT {document_id: $sbomID}]->(ap)
RETURN sb IS NOT NULL AS sbomExists,
       ai IS NOT NULL AS imgExists,
       ap IS NOT NULL AS pkgExists,
       cc IS NOT NULL AS compEdgeExists
`, map[string]any{"sbomID": sbomID, "activeImgID": activeImgID, "activePkgID": activePkgID})
	if err != nil || len(sbomVerify) != 1 {
		t.Fatalf("verify post-SBOM retract: rows=%+v err=%v", sbomVerify, err)
	}
	if sbomVerify[0]["sbomExists"] != false || sbomVerify[0]["compEdgeExists"] != false {
		t.Fatalf("SBOM residue remained: %+v", sbomVerify[0])
	}
	if sbomVerify[0]["imgExists"] != true || sbomVerify[0]["pkgExists"] != true {
		t.Fatalf("active image/package damaged by SBOM retraction: %+v", sbomVerify[0])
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
