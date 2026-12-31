// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercloudinventory "github.com/eshu-hq/eshu/go/internal/reducer/cloud/inventory"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	clouddrift "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/drift"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
)

const cloudInventoryMultiCloudStateIndexName = "fact_records_terraform_state_resource_multicloud_identity_idx"

type tfstateOriginStateSeed struct {
	factID     string
	address    string
	mode       string
	resType    string
	attributes map[string]any
}

type tfstateObservedFactSeed struct {
	factID   string
	factKind string
	payload  string
}

type tfstateOriginsPlanFixture struct {
	awsARNs          []string
	multiCloudIDs    []string
	wantAWSMatched   int
	wantMultiMatched int
}

type cloudInventoryPlanStats struct {
	indexUsed     bool
	indexRows     float64
	seqScanFacts  bool
	maxFactLoops  float64
	sharedBuffers int64
}

func newProductionLikeCloudInventoryHandler(database *sql.DB) reducercloudinventory.CloudInventoryAdmissionHandler {
	sqlDB := liveSQLDB{DB: database}
	driftOverlay := clouddrift.TerraformDriftOverlay{DB: sqlDB}
	return reducercloudinventory.CloudInventoryAdmissionHandler{
		EvidenceLoader: PostgresCloudInventoryEvidenceLoader{
			DB:                            sqlDB,
			IncludeTerraformStateEvidence: true,
			ConfigResolver:                tfstatebackend.NewResolver(driftOverlay),
			OverlaidConfig:                driftOverlay.LoadDriftConfig,
		},
		Writer: reducercloudinventory.PostgresCloudInventoryAdmissionWriter{DB: sqlDB},
	}
}

func seedCloudInventoryScaleFixture(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	stateScopes int,
	staleStatistics bool,
) tfstateOriginsPlanFixture {
	t.Helper()
	setup := []string{
		fmt.Sprintf(`INSERT INTO ingestion_scopes
  (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
   observed_at, ingested_at, status, active_generation_id, payload)
SELECT 'state_snapshot:s3:mc-h' || i, 'state_snapshot', 'terraform_state', 's3://mc/' || i, 'terraform_state',
       'p' || i, now(), now(), 'active', 'mc-state:' || i || ':g3', '{}'::jsonb
FROM generate_series(1, %d) AS i`, stateScopes),
		fmt.Sprintf(`INSERT INTO scope_generations
  (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
SELECT 'mc-state:' || i || ':g' || g, 'state_snapshot:s3:mc-h' || i, 'snapshot',
       now() - ((4 - g) || ' hours')::interval, now(),
       CASE WHEN g = 3 THEN 'active' ELSE 'superseded' END, '{}'::jsonb
FROM generate_series(1, %d) AS i, generate_series(1, %d) AS g`, stateScopes, awsDriftARNFixtureGenerations),
		fmt.Sprintf(`INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
   source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT 'mc-snap:' || i || ':' || g, 'state_snapshot:s3:mc-h' || i, 'mc-state:' || i || ':g' || g,
       'terraform_state_snapshot', 'snap:' || i || ':' || g, 'terraform_state', 'ss:' || i || ':' || g, now(), now(),
       jsonb_build_object('lineage', 'mc-lin-' || i, 'serial', g, 'backend_kind', 's3'), fact_domain_family('terraform_state_snapshot')
FROM generate_series(1, %d) AS i, generate_series(1, %d) AS g`, stateScopes, awsDriftARNFixtureGenerations),
	}
	stateRows := fmt.Sprintf(`INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
   source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT 'mc-tf:' || i || ':' || g || ':' || j, 'state_snapshot:s3:mc-h' || i, 'mc-state:' || i || ':g' || g,
       'terraform_state_resource', 'mk:' || i || ':' || j, 'terraform_state', 'msk:' || i || ':' || j, now(), now(),
       CASE
         WHEN j %% 8 = 0 THEN jsonb_build_object(
           'address', 'aws_s3_bucket.b' || j, 'type', 'aws_s3_bucket', 'mode', 'managed',
           'attributes', jsonb_build_object('arn', 'arn:aws:s3:::mc-b-' || i || '-' || j, 'id', 'mc-b-' || i || '-' || j))
         WHEN j %% 8 = 2 THEN jsonb_build_object(
           'address', 'google_compute_instance.vm' || j, 'type', 'google_compute_instance', 'mode', 'managed',
           'attributes', jsonb_build_object(
             'id', 'projects/proj-1/zones/us-central1-a/instances/vm-' || i || '-' || j,
             'self_link', 'https://www.googleapis.com/compute/v1/projects/proj-1/zones/us-central1-a/instances/vm-' || i || '-' || j))
         WHEN j %% 8 = 4 THEN jsonb_build_object(
           'address', 'azurerm_virtual_machine.az' || j, 'type', 'azurerm_virtual_machine', 'mode', 'managed',
           'attributes', jsonb_build_object('id', '/subscriptions/sub-1/resourceGroups/rg-' || i || '/providers/Microsoft.Compute/virtualMachines/vm-' || j))
         WHEN j %% 8 = 6 THEN jsonb_build_object(
           'address', 'data.google_compute_instance.d' || j, 'type', 'google_compute_instance', 'mode', 'data',
           'attributes', jsonb_build_object(
             'id', 'projects/proj-1/zones/us-central1-a/instances/vm-' || i || '-2',
             'self_link', 'https://www.googleapis.com/compute/v1/projects/proj-1/zones/us-central1-a/instances/vm-' || i || '-2'))
         ELSE jsonb_build_object(
           'address', 'random_id.r' || j, 'type', 'random_id', 'mode', 'managed',
           'attributes', jsonb_build_object('id', 'rand-' || i || '-' || j))
       END, fact_domain_family('terraform_state_resource')
FROM generate_series(1, %d) AS i, generate_series(1, %d) AS g, generate_series(1, 24) AS j`,
		stateScopes, awsDriftARNFixtureGenerations)
	analyze := []string{`ANALYZE ingestion_scopes`, `ANALYZE scope_generations`, `ANALYZE fact_records`}

	var statements []string
	if staleStatistics {
		// Post-522 fact_records is a partitioned parent, which
		// rejects storage parameters (42809); freeze autovacuum on
		// each of the 8 leaves instead.
		for _, leaf := range []string{"code", "documentation", "cloud_infra", "identity_secrets", "kubernetes_runtime", "supply_chain", "operations", "reducer_derived"} {
			statements = append(statements, `ALTER TABLE fact_records_`+leaf+` SET (autovacuum_enabled = false)`)
		}
		statements = append(statements, setup...)
		statements = append(statements, analyze...)
		statements = append(statements, stateRows)
	} else {
		statements = append(statements, setup...)
		statements = append(statements, stateRows)
		statements = append(statements, analyze...)
	}
	for _, stmt := range statements {
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed scale fixture: %v\n%s", err, stmt)
		}
	}

	const probeCount = 60
	awsSet := map[string]struct{}{}
	multiSet := map[string]struct{}{}
	for k := 1; k <= probeCount; k++ {
		scopeIdx := 1 + (k*7)%stateScopes
		awsJ := 8 * (1 + k%3) // 8, 16, 24 -> j%8 == 0
		gcpJ := 2 + 8*(k%3)   // 2, 10, 18 -> j%8 == 2
		azureJ := 4 + 8*(k%3) // 4, 12, 20 -> j%8 == 4
		awsSet[fmt.Sprintf("arn:aws:s3:::mc-b-%d-%d", scopeIdx, awsJ)] = struct{}{}
		awsSet[fmt.Sprintf("arn:aws:s3:::mc-unmatched-%d", k)] = struct{}{}
		multiSet[fmt.Sprintf("//compute.googleapis.com/projects/proj-1/zones/us-central1-a/instances/vm-%d-%d", scopeIdx, gcpJ)] = struct{}{}
		multiSet[fmt.Sprintf("//compute.googleapis.com/projects/proj-1/zones/us-central1-a/instances/unmatched-%d", k)] = struct{}{}
		// Exercise mixed Azure subscription casing against stored lowercase/mixed-case state IDs.
		multiSet[fmt.Sprintf("/SUBSCRIPTIONS/sub-1/resourceGroups/rg-%d/providers/Microsoft.Compute/virtualMachines/vm-%d", scopeIdx, azureJ)] = struct{}{}
		multiSet[fmt.Sprintf("/subscriptions/sub-1/resourceGroups/rg-unmatched/providers/Microsoft.Compute/virtualMachines/vm-%d", k)] = struct{}{}
	}
	awsARNs := sortedStringKeys(awsSet)
	multiIDs := sortedStringKeys(multiSet)

	// Recompute exact expected matched counts because modular k mapping can collide cleanly.
	var wantAWS, wantMulti int
	for arn := range awsSet {
		if !strings.Contains(arn, "unmatched-") {
			wantAWS++
		}
	}
	for id := range multiSet {
		if !strings.Contains(id, "unmatched-") && !strings.Contains(id, "rg-unmatched") {
			wantMulti++
		}
	}
	return tfstateOriginsPlanFixture{
		awsARNs:          awsARNs,
		multiCloudIDs:    multiIDs,
		wantAWSMatched:   wantAWS,
		wantMultiMatched: wantMulti,
	}
}

func sortedStringKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func explainCloudInventoryStateQueryText(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	stmtName string,
	query string,
	encodedParam string,
	generic bool,
) string {
	t.Helper()
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("pin connection: %v", err)
	}
	defer func() { _ = conn.Close() }()

	statement := "EXPLAIN (ANALYZE, BUFFERS) " + query
	args := []any{encodedParam}
	if generic {
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("PREPARE %s(jsonb) AS %s", stmtName, query)); err != nil {
			t.Fatalf("prepare %s: %v", stmtName, err)
		}
		defer func() { _, _ = conn.ExecContext(context.Background(), "DEALLOCATE "+stmtName) }()
		if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = force_generic_plan"); err != nil {
			t.Fatalf("force generic plan: %v", err)
		}
		defer func() { _, _ = conn.ExecContext(context.Background(), "RESET plan_cache_mode") }()
		statement = fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS) EXECUTE %s(%s)", stmtName, awsDriftQuoteLiteral(encodedParam))
		args = nil
	}

	rows, err := conn.QueryContext(ctx, statement, args...)
	if err != nil {
		t.Fatalf("explain text %s (generic=%t): %v", stmtName, generic, err)
	}
	defer func() { _ = rows.Close() }()

	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan explain text %s (generic=%t): %v", stmtName, generic, err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate explain text %s (generic=%t): %v", stmtName, generic, err)
	}
	return strings.Join(lines, "\n")
}

func explainCloudInventoryStateQuery(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	stmtName string,
	query string,
	encodedParam string,
	generic bool,
) testfixtures.DriftARNPlanNode {
	t.Helper()
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("pin connection: %v", err)
	}
	defer func() { _ = conn.Close() }()

	statement := "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) " + query
	args := []any{encodedParam}
	if generic {
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("PREPARE %s(jsonb) AS %s", stmtName, query)); err != nil {
			t.Fatalf("prepare %s: %v", stmtName, err)
		}
		defer func() { _, _ = conn.ExecContext(context.Background(), "DEALLOCATE "+stmtName) }()
		if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = force_generic_plan"); err != nil {
			t.Fatalf("force generic plan: %v", err)
		}
		defer func() { _, _ = conn.ExecContext(context.Background(), "RESET plan_cache_mode") }()
		statement = fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE %s(%s)", stmtName, awsDriftQuoteLiteral(encodedParam))
		args = nil
	}

	var raw string
	if err := conn.QueryRowContext(ctx, statement, args...).Scan(&raw); err != nil {
		t.Fatalf("explain %s (generic=%t): %v", stmtName, generic, err)
	}
	var plans []struct {
		Plan testfixtures.DriftARNPlanNode `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &plans); err != nil || len(plans) != 1 {
		t.Fatalf("decode explain %s (generic=%t): %v\n%s", stmtName, generic, err, raw)
	}
	return plans[0].Plan
}

func collectCloudInventoryPlanStats(plan testfixtures.DriftARNPlanNode, indexName string) cloudInventoryPlanStats {
	stats := cloudInventoryPlanStats{
		sharedBuffers: plan.SharedHitBlocks + plan.SharedReadBlocks,
	}
	plan.Walk(func(node testfixtures.DriftARNPlanNode) {
		if node.IndexName == indexName {
			stats.indexUsed = true
			stats.indexRows += node.ActualRows * node.ActualLoops
		}
		if node.RelationName == "fact_records" && strings.Contains(node.NodeType, "Seq Scan") {
			stats.seqScanFacts = true
		}
		touchesFacts := node.RelationName == "fact_records" || strings.HasPrefix(node.IndexName, "fact_records_")
		if touchesFacts && node.ActualLoops > stats.maxFactLoops {
			stats.maxFactLoops = node.ActualLoops
		}
	})
	return stats
}

func seedCloudInventoryScopeAndFacts(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	scopeID string,
	genID string,
	seeds []tfstateObservedFactSeed,
) {
	t.Helper()
	now := time.Now().UTC()
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'cloud', 'aws', $1, 'aws', $1, $2, $2, 'active', $3, '{}'::jsonb)
ON CONFLICT (scope_id) DO NOTHING`, scopeID, now, genID); err != nil {
		t.Fatalf("seed cloud scope %s: %v", scopeID, err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'snapshot', $3, $3, $3, 'active', '{}'::jsonb)`, genID, scopeID, now); err != nil {
		t.Fatalf("seed cloud gen %s: %v", genID, err)
	}
	if _, err := database.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scopeID, genID); err != nil {
		t.Fatalf("activate cloud gen %s: %v", genID, err)
	}
	for _, s := range seeds {
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ($1, $2, $3, $4, $1, 'cloud', $1, $5, $5, $6::jsonb, fact_domain_family($4))`,
			s.factID, scopeID, genID, s.factKind, now, s.payload); err != nil {
			t.Fatalf("seed cloud fact %s: %v", s.factID, err)
		}
	}
}

func seedStateSnapshotScopeWithResources(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	bucket string,
	key string,
	stateGenID string,
	lineage string,
	resources []tfstateOriginStateSeed,
) (string, string) {
	t.Helper()
	stateScopeID, workID := seedLiveStateScope(t, ctx, database, bucket, key, stateGenID)
	insertStateSnapshotAndResources(t, ctx, database, stateScopeID, stateGenID, lineage, 1, resources)
	return stateScopeID, workID
}

func activateNextStateSnapshotGeneration(
	ctx context.Context,
	database *sql.DB,
	stateScopeID string,
	prevGenID string,
	nextGenID string,
	lineage string,
	serial int,
	resources []tfstateOriginStateSeed,
) error {
	now := time.Now().UTC()
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin state activation tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
UPDATE scope_generations SET status = 'superseded', superseded_at = $3
WHERE scope_id = $1 AND generation_id = $2`, stateScopeID, prevGenID, now); err != nil {
		return fmt.Errorf("supersede state gen %s: %w", prevGenID, err)
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'snapshot', $3, $3, $3, 'active', '{}'::jsonb)`, nextGenID, stateScopeID, now); err != nil {
		return fmt.Errorf("insert next state gen %s: %w", nextGenID, err)
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, stateScopeID, nextGenID); err != nil {
		return fmt.Errorf("activate state gen %s: %w", nextGenID, err)
	}
	snapPayload, err := json.Marshal(map[string]any{"lineage": lineage, "serial": serial, "backend_kind": "s3"})
	if err != nil {
		return fmt.Errorf("marshal state snapshot: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ($1, $2, $3, 'terraform_state_snapshot', $1, 'terraform_state', $1, $4, $4, $5::jsonb, fact_domain_family('terraform_state_snapshot'))`,
		"snap-"+nextGenID, stateScopeID, nextGenID, now, string(snapPayload)); err != nil {
		return fmt.Errorf("insert state snapshot %s: %w", nextGenID, err)
	}
	for _, r := range resources {
		body, err := json.Marshal(map[string]any{
			"address":    r.address,
			"mode":       r.mode,
			"type":       r.resType,
			"attributes": r.attributes,
		})
		if err != nil {
			return fmt.Errorf("marshal state resource %s: %w", r.factID, err)
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ($1, $2, $3, $4, $5, 'terraform_state', $5, $6, $6, $7::jsonb, fact_domain_family($4))`,
			r.factID, stateScopeID, nextGenID, cloud.TerraformStateResourceFactKind, "res:"+r.factID, now, string(body)); err != nil {
			return fmt.Errorf("insert state resource %s: %w", r.factID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit state activation %s: %w", nextGenID, err)
	}
	return nil
}

func insertStateSnapshotAndResources(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	stateScopeID string,
	stateGenID string,
	lineage string,
	serial int,
	resources []tfstateOriginStateSeed,
) {
	t.Helper()
	now := time.Now().UTC()
	snapPayload, err := json.Marshal(map[string]any{"lineage": lineage, "serial": serial, "backend_kind": "s3"})
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ($1, $2, $3, 'terraform_state_snapshot', $1, 'terraform_state', $1, $4, $4, $5::jsonb, fact_domain_family('terraform_state_snapshot'))`,
		"snap-"+stateGenID, stateScopeID, stateGenID, now, string(snapPayload)); err != nil {
		t.Fatalf("insert snapshot %s: %v", stateGenID, err)
	}
	for _, r := range resources {
		body, err := json.Marshal(map[string]any{
			"address":    r.address,
			"mode":       r.mode,
			"type":       r.resType,
			"attributes": r.attributes,
		})
		if err != nil {
			t.Fatalf("marshal state resource %s: %v", r.factID, err)
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ($1, $2, $3, $4, $5, 'terraform_state', $5, $6, $6, $7::jsonb, fact_domain_family($4))`,
			r.factID, stateScopeID, stateGenID, cloud.TerraformStateResourceFactKind, "res:"+r.factID, now, string(body)); err != nil {
			t.Fatalf("insert state resource %s: %v", r.factID, err)
		}
	}
}

func readAdmittedOriginsByRawIdentity(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	scopeID string,
	genID string,
) map[string]map[string]any {
	t.Helper()
	rows, err := database.QueryContext(ctx, `
SELECT payload
FROM fact_records
WHERE scope_id = $1
  AND generation_id = $2
  AND fact_kind = 'reducer_cloud_resource_identity'
  AND is_tombstone = FALSE
ORDER BY fact_id ASC`, scopeID, genID)
	if err != nil {
		t.Fatalf("query admitted origins: %v", err)
	}
	defer func() { _ = rows.Close() }()

	out := map[string]map[string]any{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			t.Fatalf("scan admitted payload: %v", err)
		}
		var payload map[string]any
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatalf("unmarshal admitted payload: %v", err)
		}
		id, _ := payload["raw_identity"].(string)
		out[id] = payload
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate admitted origins: %v", err)
	}
	return out
}
