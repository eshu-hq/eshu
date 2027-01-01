// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/facts"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
)

func openCrossStackLiveSchema(tb testing.TB, ctx context.Context) *sql.DB {
	tb.Helper()
	db := openDriftJSONBNullDB(tb)
	schemaName := fmt.Sprintf("cross_stack_live_%d", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		tb.Fatalf("create schema %s error = %v", schemaName, err)
	}
	tb.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), "DROP SCHEMA IF EXISTS "+schemaName+" CASCADE")
	})
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schemaName); err != nil {
		tb.Fatalf("set search_path error = %v", err)
	}
	applyTFStateBaselineForTest(tb, ctx, db)
	return db
}

func TestPostgresCrossStackLookupLiveQueriesAndIndexes(t *testing.T) {
	ctx := context.Background()
	db := openCrossStackLiveSchema(t, ctx)
	now := time.Date(2026, time.December, 7, 16, 0, 0, 0, time.UTC)

	mustExec := func(label, stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
	}

	// Seed repo-app and repo-net so BackendResolver + HCL remote_state fallback + external modules resolve!
	repoAppScope := "repository:repo-app-live"
	repoAppGen := "gen-repo-app-live"
	repoNetScope := "repository:repo-net-live"
	repoNetGen := "gen-repo-net-live"
	appLocator := "s3://tfstate-live/app/terraform.tfstate"
	netLocator := "s3://tfstate-live/net/terraform.tfstate"

	for _, r := range []struct {
		repoID, sc, gen, key, uid, modFile string
	}{
		{"repo-app-live", repoAppScope, repoAppGen, "app/terraform.tfstate", "tb-app-live", "main.tf"},
		{"repo-net-live", repoNetScope, repoNetGen, "net/terraform.tfstate", "tb-net-live", ""},
	} {
		mustExec("insert repo scope "+r.repoID, `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'repository', 'git', $2, 'git', $2, $3, $3, 'active', $4)`,
			r.sc, r.repoID, now, r.gen)
		mustExec("insert repo gen "+r.repoID, `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ($1, $2, 'sync', $3, $3, 'active', $3)`,
			r.gen, r.sc, now)
		repoPayload, _ := json.Marshal(map[string]any{"repo_id": r.repoID, "local_path": "/repos/" + r.repoID})
		mustExec("insert repo fact "+r.repoID, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ($1, $2, $3, 'repository', $2, 'git', $2, $4, $4, $5::jsonb, fact_domain_family('repository'))`,
			"f-repo-"+r.repoID, r.sc, r.gen, now, string(repoPayload))

		parsedData := map[string]any{
			"terraform_backends": []map[string]any{{
				"backend_kind":      "s3",
				"bucket":            "tfstate-live",
				"bucket_is_literal": true,
				"key":               r.key,
				"key_is_literal":    true,
				"region":            "us-east-1",
				"region_is_literal": true,
				"path":              "backend.tf",
				"line_number":       2,
				"uid":               r.uid,
			}},
		}
		if r.modFile != "" {
			parsedData["terraform_modules"] = []map[string]any{{
				"name":        "app",
				"source":      "terraform-aws-modules/autoscaling/aws",
				"path":        r.modFile,
				"uid":         "mod-app-live-uid",
				"line_number": 8,
			}}
			parsedData["terraform_data_sources"] = []map[string]any{{
				"name":                "terraform_remote_state.network",
				"data_type":           "terraform_remote_state",
				"data_name":           "network",
				"backend":             "s3",
				"remote_state_config": map[string]any{"bucket": "tfstate-live", "key": "net/terraform.tfstate", "region": "us-east-1"},
				"path":                r.modFile,
				"line_number":         12,
			}}
		}
		filePayload, _ := json.Marshal(map[string]any{
			"repo_id":          r.repoID,
			"relative_path":    "main.tf",
			"parsed_file_data": parsedData,
		})
		mustExec("insert file fact "+r.repoID, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ($1, $2, $3, 'file', $4, 'git', $4, $5, $5, $6::jsonb, fact_domain_family('file'))`,
			"f-file-"+r.repoID, r.sc, r.gen, "file:"+r.repoID+":main.tf", now, string(filePayload))
	}

	const (
		lineageApp = "lin-live-app-1"
		lineageNet = "lin-live-net-1"
		tgARN      = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/live/1"
	)

	// Scope 1: replayed from the parser-output cassette (NO lineage in resource payloads!)
	appScopeVal, err := scope.NewTerraformStateSnapshotScope(repoAppScope, "s3", appLocator, nil)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotScope(app): %v", err)
	}
	appGenVal, err := scope.NewTerraformStateSnapshotGeneration(appScopeVal.ScopeID, 10, lineageApp, now)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotGeneration(app): %v", err)
	}
	mustExec("insert app state scope", `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'state_snapshot', 'terraform-state', $2, 'terraform-state', $2, $3, $3, 'active', $4)`,
		appScopeVal.ScopeID, "app", now, appGenVal.GenerationID)
	mustExec("insert app state gen", `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ($1, $2, 'sync', $3, $3, 'active', $3)`,
		appGenVal.GenerationID, appScopeVal.ScopeID, now)

	// Replay the committed parser-output cassette (testdata) captured from
	// the production Terraform-state parser for this test's app state
	// fixture before the parser moved to the satellite collector (#13256).
	rawCassette, err := os.ReadFile("testdata/cross_stack_live_app_cassette.json")
	if err != nil {
		t.Fatalf("ReadFile(cassette): %v", err)
	}
	var cassetteFacts []facts.Envelope
	if err := json.Unmarshal(rawCassette, &cassetteFacts); err != nil {
		t.Fatalf("Unmarshal(cassette): %v", err)
	}
	for i, env := range cassetteFacts {
		raw, mErr := json.Marshal(env.Payload)
		if mErr != nil {
			t.Fatalf("Marshal(%s): %v", env.FactKind, mErr)
		}
		mustExec(fmt.Sprintf("insert app fact %d", i), `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ($1, $2, $3, $4, $5, 'terraform-state', $5, $6, $6, $7::jsonb, fact_domain_family($4))`,
			fmt.Sprintf("f-app-%03d", i), env.ScopeID, env.GenerationID, env.FactKind, env.StableFactKey, now, string(raw))
	}
	// Seed a tombstone row in appScopeVal matching tgARN to prove crossStackARNProbeSQL excludes is_tombstone=TRUE!
	mustExec("insert tombstone tg row", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES ('f-app-tombstone-tg', $1, $2, 'terraform_state_resource', 'tombstone-tg', 'terraform-state', 'tombstone-tg', $3, $3, TRUE, $4::jsonb, fact_domain_family('terraform_state_resource'))`,
		appScopeVal.ScopeID, appGenVal.GenerationID, now,
		`{"mode":"data","type":"aws_lb_target_group","address":"data.aws_lb_target_group.tombstone","attributes":{"arn":"`+tgARN+`"}}`)

	// Unredacted canonical tag observation + second active state scope so keyset pagination across scopes is exercised!
	mustExec("insert canonical unredacted obs", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('f-app-canon-obs-1', $1, $2, 'terraform_state_tag_observation', 'canon-obs-1', 'terraform-state', 'canon-obs-1', $3, $3,
        '{"resource_address":"aws_s3_bucket.tagged","tag_key":"TerraformStack","tag_value":"payments"}'::jsonb, fact_domain_family('terraform_state_tag_observation'))`,
		appScopeVal.ScopeID, appGenVal.GenerationID, now)

	// Scope 2 (netScopeVal): second scope holding another aws_s3_bucket & data.aws_lb_target_group for multi-scope keyset pagination proof!
	netScopeVal, err := scope.NewTerraformStateSnapshotScope(repoNetScope, "s3", netLocator, nil)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotScope(net): %v", err)
	}
	netGenVal, err := scope.NewTerraformStateSnapshotGeneration(netScopeVal.ScopeID, 5, lineageNet, now)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotGeneration(net): %v", err)
	}
	mustExec("insert net state scope", `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'state_snapshot', 'terraform-state', $2, 'terraform-state', $2, $3, $3, 'active', $4)`,
		netScopeVal.ScopeID, "net", now, netGenVal.GenerationID)
	mustExec("insert net state gen", `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ($1, $2, 'sync', $3, $3, 'active', $3)`,
		netGenVal.GenerationID, netScopeVal.ScopeID, now)
	mustExec("insert net snapshot", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('f-net-snap', $1, $2, 'terraform_state_snapshot', 'snap-net', 'terraform-state', 'snap-net', $3, $3, $4::jsonb, fact_domain_family('terraform_state_snapshot'))`,
		netScopeVal.ScopeID, netGenVal.GenerationID, now, fmt.Sprintf(`{"lineage":%q,"serial":5}`, lineageNet))
	mustExec("insert net s3 row", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('f-net-s3', $1, $2, 'terraform_state_resource', 'net-s3', 'terraform-state', 'net-s3', $3, $3,
        '{"mode":"managed","type":"aws_s3_bucket","address":"aws_s3_bucket.net_logs","attributes":{"id":"net-logs"}}'::jsonb, fact_domain_family('terraform_state_resource'))`,
		netScopeVal.ScopeID, netGenVal.GenerationID, now)
	mustExec("insert net tag obs", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('f-net-obs', $1, $2, 'terraform_state_tag_observation', 'net-obs', 'terraform-state', 'net-obs', $3, $3,
        '{"resource_address":"aws_s3_bucket.net_logs","tag_key":"TerraformStack","tag_value":"network"}'::jsonb, fact_domain_family('terraform_state_tag_observation'))`,
		netScopeVal.ScopeID, netGenVal.GenerationID, now)

	// Add background noise rows so planner statistics are non-degenerate and ANALYZE sees multiple rows.
	for i := 0; i < 64; i++ {
		mustExec("insert noise", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ($1, $2, $3, 'terraform_state_resource', $1, 'terraform-state', $1, $4, $4,
        '{"mode":"managed","type":"aws_iam_role","address":"aws_iam_role.noise","attributes":{"id":"noise"}}'::jsonb, fact_domain_family('terraform_state_resource'))`,
			fmt.Sprintf("f-noise-%03d", i), netScopeVal.ScopeID, netGenVal.GenerationID, now)
	}
	mustExec("analyze fact_records", "ANALYZE fact_records")
	mustExec("analyze scopes", "ANALYZE ingestion_scopes")

	// 1. Execute CrossStackStore with Limit=1 to exercise real keyset pagination across BOTH active scopes!
	store := NewCrossStackStore(tfstateSQLDB{db: db})
	store.Limit = 1
	asgAnchor := facts.StableID("TerraformStateCorrelationAnchor", map[string]any{"anchor_kind": "name", "value": "asg-live-app"})

	ev, err := store.LoadCrossStackEvidence(ctx, tfstatecloud.CrossStackQuery{
		CloudARNs:              []string{tgARN},
		CloudResourceIDs:       []string{"asg-live-app"},
		PhysicalAnchorHashes:   []string{asgAnchor},
		TagSearchEnabled:       true,
		CandidateResourceTypes: []string{"aws_s3_bucket"},
	})
	if err != nil {
		t.Fatalf("LoadCrossStackEvidence() live error = %v", err)
	}

	// Tombstone TG row must NOT be returned; only real data.aws_lb_target_group.shared with snapshot lineage UID survives!
	wantTGUID := facts.StableID("TerraformStateCanonicalNode", map[string]any{
		"kind": "resource", "scope": appScopeVal.ScopeID, "lineage": lineageApp, "key": "data.aws_lb_target_group.shared",
	})
	if len(ev.DataCloudMatches) != 1 || ev.DataCloudMatches[0].StateResourceUID != wantTGUID || ev.DataCloudMatches[0].Lineage != lineageApp {
		t.Fatalf("live DataCloudMatches = %+v, want 1 match UID=%q (tombstone must be excluded)", ev.DataCloudMatches, wantTGUID)
	}

	wantASGUID := facts.StableID("TerraformStateCanonicalNode", map[string]any{
		"kind": "resource", "scope": appScopeVal.ScopeID, "lineage": lineageApp, "key": "module.app.aws_autoscaling_group.this",
	})
	if len(ev.ManagedAnchorMatches) != 1 || ev.ManagedAnchorMatches[0].StateResourceUID != wantASGUID {
		t.Fatalf("live ManagedAnchorMatches = %+v, want 1 match UID=%q", ev.ManagedAnchorMatches, wantASGUID)
	}

	// Keyset pagination with Limit=1 must return BOTH scopes' aws_s3_bucket tag candidates (redacted observations skipped without error)!
	if len(ev.TagStateCandidates) != 2 {
		t.Fatalf("live TagStateCandidates = %+v, want 2 across both state scopes with Limit=1 pagination", ev.TagStateCandidates)
	}

	// Real collector redacted data.terraform_remote_state must survive cleanly and resolve target via HCL fallback!
	if len(ev.RemoteStateReads) != 1 || ev.RemoteStateReads[0].TargetBackendUID != "tb-net-live" || ev.RemoteStateReads[0].BackendKind != "s3" {
		t.Fatalf("live RemoteStateReads = %+v, want 1 targeting tb-net-live via HCL fallback", ev.RemoteStateReads)
	}
	if mod := ev.ExternalModulesByStateScope[appScopeVal.ScopeID]["module.app"]; mod.ModuleUID != "mod-app-live-uid" {
		t.Fatalf("live ExternalModulesByStateScope = %+v, want mod-app-live-uid", ev.ExternalModulesByStateScope)
	}

	// 2. EXPLAIN (ANALYZE, BUFFERS) check on all 3 index-backed cross-stack queries under custom and force_generic_plan!
	seqScanFactRe := regexp.MustCompile(`Seq Scan on .*fact_records`)
	assertIndexedPlan := func(mode, name, prepTypes, querySQL string, execArgs string, wantIdx string) {
		t.Helper()
		stmtName := name + "_" + mode
		mustExec("set plan_cache_mode "+mode, "SET plan_cache_mode = "+mode)
		mustExec("prepare "+stmtName, fmt.Sprintf("PREPARE %s %s AS %s", stmtName, prepTypes, querySQL))
		defer func() { _, _ = db.ExecContext(ctx, "DEALLOCATE "+stmtName) }()

		rows, qErr := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) EXECUTE "+stmtName+execArgs)
		if qErr != nil {
			t.Fatalf("EXPLAIN %s (%s): %v", name, mode, qErr)
		}
		defer func() { _ = rows.Close() }()
		var lines []string
		for rows.Next() {
			var line string
			if scanErr := rows.Scan(&line); scanErr != nil {
				t.Fatalf("scan EXPLAIN %s: %v", name, scanErr)
			}
			lines = append(lines, line)
		}
		plan := strings.Join(lines, "\n")
		if seqScanFactRe.MatchString(plan) {
			t.Fatalf("%s (%s) performed Seq Scan on fact_records:\n%s", name, mode, plan)
		}
		if !strings.Contains(plan, wantIdx) {
			// The v1 baseline also carries the cloud_infra scope/generation
			// leaf index and migration 009 adds the active fact_kind leaf
			// index; on this small fixture the planner can price either
			// B-tree leaf index below the GIN anchor index, and any of these
			// seeks proves the indexed read without a Seq Scan.
			alternatives := map[string][]string{
				"fact_records_tfstate_resource_anchor_keys_v1_idx": {
					"fact_records_cloud_infra_scope_id_generation_id_fact_kind_o_idx",
					"fact_records_cloud_infra_active_fact_kind_idx",
				},
			}
			accepted := false
			for _, alt := range alternatives[wantIdx] {
				if strings.Contains(plan, alt) {
					accepted = true
				}
			}
			if !accepted {
				t.Fatalf("%s (%s) did not use %s:\n%s", name, mode, wantIdx, plan)
			}
		}
	}

	for _, mode := range []string{"auto", "force_generic_plan"} {
		assertIndexedPlan(
			mode,
			"cs_arn",
			"(text[], int, text, text)",
			crossStackARNProbeSQL,
			fmt.Sprintf("('{%s}', 50, '', '')", strings.Join(array.StringArray([]string{tgARN}), ",")),
			"fact_records_terraform_state_resource_arn_idx",
		)
		assertIndexedPlan(
			mode,
			"cs_anchor",
			"(text[], text[], int, text, text)",
			crossStackIDAndAnchorSQL,
			fmt.Sprintf("('{asg-live-app}', '{%s}', 50, '', '')", asgAnchor),
			"fact_records_tfstate_resource_anchor_keys_v1_idx",
		)
		assertIndexedPlan(
			mode,
			"cs_tag",
			"(text[], int, text, text)",
			crossStackTagStateResourcesSQL,
			"('{aws_s3_bucket}', 50, '', '')",
			"fact_records_terraform_state_managed_type_idx",
		)
	}

	t.Run("backend_var_inputs_and_remote_state_reads", runPostgresBackendVarInputsAndRemoteStateReadsLive)
	t.Run("page2_cursor_keeps_selective_index_13803", runPostgresCrossStackProbePage2CursorKeepsSelectiveIndex13803)
}

type scaledExplainPlanNode struct {
	NodeType     string                  `json:"Node Type"`
	ParentRel    string                  `json:"Parent Relationship"`
	RelationName string                  `json:"Relation Name"`
	IndexName    string                  `json:"Index Name"`
	IndexCond    string                  `json:"Index Cond"`
	SharedHit    int64                   `json:"Shared Hit Blocks"`
	SharedRead   int64                   `json:"Shared Read Blocks"`
	ActualRows   float64                 `json:"Actual Rows"`
	Plans        []scaledExplainPlanNode `json:"Plans"`
}

type scaledExplainJSONRoot struct {
	Plan          scaledExplainPlanNode `json:"Plan"`
	PlanningTime  float64               `json:"Planning Time"`
	ExecutionTime float64               `json:"Execution Time"`
}

func walkScaledPlan(node scaledExplainPlanNode, indexes map[string]struct{}, seqFactScans *int, nodeTypes map[string]struct{}) {
	nodeTypes[node.NodeType] = struct{}{}
	if node.IndexName != "" {
		indexes[node.IndexName] = struct{}{}
	}
	if node.NodeType == "Seq Scan" && node.RelationName == "fact_records" {
		*seqFactScans++
	}
	for _, child := range node.Plans {
		walkScaledPlan(child, indexes, seqFactScans, nodeTypes)
	}
}

func countSortNodes(node scaledExplainPlanNode) int {
	n := 0
	if node.NodeType == "Sort" {
		n++
	}
	for _, child := range node.Plans {
		n += countSortNodes(child)
	}
	return n
}

func findIndexCondForIndex(node scaledExplainPlanNode, indexName string) (string, bool) {
	if node.IndexName == indexName {
		return node.IndexCond, true
	}
	for _, child := range node.Plans {
		if cond, ok := findIndexCondForIndex(child, indexName); ok {
			return cond, true
		}
	}
	return "", false
}

func countNestedLoopInnerSorts(node scaledExplainPlanNode) (int, bool) {
	if node.NodeType == "Nested Loop" {
		for _, child := range node.Plans {
			if child.ParentRel == "Inner" {
				return countSortNodes(child), true
			}
		}
	}
	for _, child := range node.Plans {
		if sorts, found := countNestedLoopInnerSorts(child); found {
			return sorts, true
		}
	}
	return 0, false
}

func formatPGTextArrayLiteral(vals []string) string {
	var b strings.Builder
	b.WriteString("'{")
	for i, v := range vals {
		if i > 0 {
			b.WriteByte(',')
		}
		escaped := strings.ReplaceAll(v, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, `"`, `\"`)
		escaped = strings.ReplaceAll(escaped, `'`, `''`)
		b.WriteByte('"')
		b.WriteString(escaped)
		b.WriteByte('"')
	}
	b.WriteString("}'")
	return b.String()
}

func formatPGExecuteArgs(args []any) string {
	parts := make([]string, len(args))
	for i, a := range args {
		switch v := a.(type) {
		case array.StringArray:
			parts[i] = formatPGTextArrayLiteral([]string(v))
		case []string:
			parts[i] = formatPGTextArrayLiteral(v)
		case int:
			parts[i] = fmt.Sprintf("%d", v)
		case string:
			parts[i] = "'" + strings.ReplaceAll(v, "'", "''") + "'"
		default:
			panic(fmt.Sprintf("unsupported EXPLAIN EXECUTE arg type %T", a))
		}
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

func runScaledExplainJSON(
	b *testing.B,
	ctx context.Context,
	db *sql.DB,
	mode string,
	name string,
	prepTypes string,
	sqlText string,
	wantIdx string,
	args ...any,
) (execMs float64, sharedBuffers int64, rootRows float64) {
	b.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		b.Fatalf("acquire conn for EXPLAIN %s (%s): %v", name, mode, err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+mode); err != nil {
		b.Fatalf("SET plan_cache_mode=%s: %v", mode, err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "RESET plan_cache_mode") }()
	stmtName := "scaled_" + name + "_" + mode
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("PREPARE %s %s AS %s", stmtName, prepTypes, sqlText)); err != nil {
		b.Fatalf("PREPARE %s (%s): %v", name, mode, err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName) }()

	// EXPLAIN EXECUTE on a SQL-level PREPARE goes through PostgreSQL's plancache,
	// so SET plan_cache_mode = force_generic_plan genuinely plans and executes a generic plan.
	execSQL := "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE " + stmtName + formatPGExecuteArgs(args)
	var raw []byte
	if err := conn.QueryRowContext(ctx, execSQL).Scan(&raw); err != nil {
		b.Fatalf("exec EXPLAIN %s (%s): %v", name, mode, err)
	}
	if mode == "force_generic_plan" {
		var genericPlans int64
		if err := conn.QueryRowContext(ctx, "SELECT generic_plans FROM pg_prepared_statements WHERE name = $1", stmtName).Scan(&genericPlans); err != nil {
			b.Fatalf("check pg_prepared_statements for %s: %v", stmtName, err)
		}
		if genericPlans < 1 {
			b.Fatalf("%s (force_generic_plan) generic_plans = %d, want >= 1", name, genericPlans)
		}
	}
	var parsed []scaledExplainJSONRoot
	if err := json.Unmarshal(raw, &parsed); err != nil {
		b.Fatalf("decode EXPLAIN JSON %s (%s): %v\nraw=%s", name, mode, err, string(raw))
	}
	if len(parsed) != 1 {
		b.Fatalf("EXPLAIN JSON root len = %d, want 1", len(parsed))
	}
	root := parsed[0]
	indexes := make(map[string]struct{})
	nodeTypes := make(map[string]struct{})
	seqFactScans := 0
	walkScaledPlan(root.Plan, indexes, &seqFactScans, nodeTypes)

	if seqFactScans != 0 {
		b.Fatalf("%s (%s) performed %d Seq Scan(s) on fact_records:\n%s", name, mode, seqFactScans, string(raw))
	}
	if _, ok := indexes[wantIdx]; !ok {
		b.Fatalf("%s (%s) did not use %s (indexes=%v nodeTypes=%v)", name, mode, wantIdx, indexes, nodeTypes)
	}
	if wantIdx == "fact_records_tfstate_tag_observation_keyset_idx" {
		if innerSorts, ok := countNestedLoopInnerSorts(root.Plan); !ok || innerSorts != 0 {
			b.Fatalf("%s (%s) performed %d Sort(s) inside LATERAL (foundNestedLoopInner=%t):\n%s", name, mode, innerSorts, ok, string(raw))
		}
		cond, ok := findIndexCondForIndex(root.Plan, wantIdx)
		if !ok || !strings.Contains(cond, "scope_id") || !strings.Contains(cond, "generation_id") || !strings.Contains(cond, "fact_id") {
			b.Fatalf("%s (%s) Index Cond on %s missing (scope_id, generation_id, fact_id) seek: %q\n%s", name, mode, wantIdx, cond, string(raw))
		}
	}
	return root.ExecutionTime, root.Plan.SharedHit + root.Plan.SharedRead, root.Plan.ActualRows
}

func measureScaledWarmP95(
	b *testing.B,
	ctx context.Context,
	store CrossStackStore,
	sqlText string,
	iters int,
	isObs bool,
	args ...any,
) (p50Ms, p95Ms float64, rowCount int) {
	b.Helper()
	samples := make([]float64, 0, iters)
	for i := 0; i < iters; i++ {
		start := time.Now()
		if isObs {
			rows, err := store.queryTagObservationRows(ctx, sqlText, args...)
			if err != nil {
				b.Fatalf("warm queryTagObservationRows: %v", err)
			}
			rowCount = len(rows)
		} else {
			rows, err := store.queryStateRows(ctx, sqlText, args...)
			if err != nil {
				b.Fatalf("warm queryStateRows: %v", err)
			}
			rowCount = len(rows)
		}
		samples = append(samples, float64(time.Since(start).Nanoseconds())/1e6)
	}
	sort.Float64s(samples)
	p50 := samples[len(samples)/2]
	p95Idx := (len(samples)*95 + 99) / 100
	if p95Idx >= len(samples) {
		p95Idx = len(samples) - 1
	}
	return p50, samples[p95Idx], rowCount
}

// BenchmarkPostgresCrossStackLookupScaledLive seeds 15,000 terraform_state_resource
// facts (12,000 active across 50 state_snapshot scopes + 3,000 superseded) plus
// 4,000 terraform_state_tag_observation facts, then captures live PostgreSQL 18
// EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) plans on page 1 and page 10 plus warm
// p50/p95 query latencies across all cross-stack lookup paths.
func BenchmarkPostgresCrossStackLookupScaledLive(b *testing.B) {
	ctx := context.Background()
	db := openCrossStackLiveSchema(b, ctx)
	now := time.Date(2026, time.December, 7, 16, 0, 0, 0, time.UTC)

	hotARN := "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/hot-bench/001"
	hotAnchor := facts.StableID("TerraformStateCorrelationAnchor", map[string]any{"anchor_kind": "name", "value": "asg-hot-bench"})

	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT
    format('state_snapshot:s3:bench-%03s', g),
    'state_snapshot',
    'terraform_state',
    format('s3://tfstate-bench/scope-%03s/terraform.tfstate', g),
    'terraform_state',
    format('bench-%03s', g),
    $1,
    $1,
    'active',
    format('gen-active-%03s', g)
FROM generate_series(0, 49) AS g
`, now); err != nil {
		b.Fatalf("seed scopes: %v", err)
	}

	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
SELECT
    format('gen-active-%03s', g),
    format('state_snapshot:s3:bench-%03s', g),
    'sync',
    $1::timestamptz,
    $1::timestamptz,
    'active',
    $1::timestamptz
FROM generate_series(0, 49) AS g
UNION ALL
SELECT
    format('gen-sup-%03s', g),
    format('state_snapshot:s3:bench-%03s', g),
    'sync',
    $1::timestamptz,
    $1::timestamptz,
    'superseded',
    NULL::timestamptz
FROM generate_series(0, 49) AS g
`, now); err != nil {
		b.Fatalf("seed generations: %v", err)
	}

	// Seed 50 active snapshot lineage facts + 12,000 active terraform_state_resource facts
	// + 3,000 superseded terraform_state_resource facts + 4,000 tag observation facts.
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT
    format('f-snap-%03s', g),
    format('state_snapshot:s3:bench-%03s', g),
    format('gen-active-%03s', g),
    'terraform_state_snapshot',
    format('snapshot:bench-%03s', g),
    'terraform_state',
    format('snapshot:bench-%03s', g),
    $1,
    $1,
    jsonb_build_object('lineage', format('lin-bench-%03s', g), 'serial', 1), fact_domain_family('terraform_state_snapshot')
FROM generate_series(0, 49) AS g
`, now); err != nil {
		b.Fatalf("seed snapshots: %v", err)
	}

	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT
    format('f-res-%05s', i),
    format('state_snapshot:s3:bench-%03s', i % 50),
    format('gen-active-%03s', i % 50),
    'terraform_state_resource',
    format('res-%05s', i),
    'terraform_state',
    format('res-%05s', i),
    $1::timestamptz,
    $1::timestamptz,
    CASE
        WHEN i % 2 = 0 THEN jsonb_build_object(
            'mode', 'managed',
            'type', 'aws_s3_bucket',
            'name', format('b-%05s', i),
            'address', format('aws_s3_bucket.b_%05s', i),
            'attributes', jsonb_build_object(
                'id', format('bucket-%05s', i),
                'tags', jsonb_build_object('TerraformStack', format('stack-%05s', i), 'Environment', 'prod')
            )
        )
        WHEN i % 4 = 1 THEN jsonb_build_object(
            'mode', 'data',
            'type', 'aws_lb_target_group',
            'name', format('tg-%05s', i),
            'address', format('data.aws_lb_target_group.tg_%05s', i),
            'attributes', jsonb_build_object(
                'arn', CASE WHEN i <= 20 THEN format('arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/cold-%05s/1', i) ELSE $2::text END
            )
        )
        ELSE jsonb_build_object(
            'mode', 'managed',
            'type', 'aws_autoscaling_group',
            'name', format('asg-%05s', i),
            'module', 'module.app',
            'address', format('module.app.aws_autoscaling_group.asg_%05s', i),
            'attributes', jsonb_build_object('id', format('asg-id-%05s', i), 'name', 'asg-hot-bench'),
            'correlation_anchors', jsonb_build_array(jsonb_build_object('anchor_kind', 'name', 'value_hash', $3::text))
        )
    END, fact_domain_family('terraform_state_resource')
FROM generate_series(1, 12000) AS i
`, now, hotARN, hotAnchor); err != nil {
		b.Fatalf("seed 12,000 active state resources: %v", err)
	}

	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT
    format('f-sup-%05s', i),
    format('state_snapshot:s3:bench-%03s', i % 50),
    format('gen-sup-%03s', i % 50),
    'terraform_state_resource',
    format('sup-%05s', i),
    'terraform_state',
    format('sup-%05s', i),
    $1::timestamptz,
    $1::timestamptz,
    jsonb_build_object(
        'mode', 'managed',
        'type', 'aws_s3_bucket',
        'name', format('sup-%05s', i),
        'address', format('aws_s3_bucket.sup_%05s', i),
        'attributes', jsonb_build_object('arn', $2::text, 'id', 'asg-hot-bench'),
        'correlation_anchors', jsonb_build_array(jsonb_build_object('anchor_kind', 'name', 'value_hash', $3::text))
    ), fact_domain_family('terraform_state_resource')
FROM generate_series(1, 3000) AS i
`, now, hotARN, hotAnchor); err != nil {
		b.Fatalf("seed 3,000 superseded resources: %v", err)
	}

	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT
    format('f-obs-%05s', i),
    format('state_snapshot:s3:bench-%03s', (i * 2) % 50),
    format('gen-active-%03s', (i * 2) % 50),
    'terraform_state_tag_observation',
    format('obs-%05s', i),
    'terraform_state',
    format('obs-%05s', i),
    $1,
    $1,
    jsonb_build_object(
        'resource_address', CASE WHEN i <= 2000 THEN format('aws_s3_bucket.b_%05s', i * 2) ELSE format('aws_s3_bucket.unselected_%05s', i) END,
        'tag_key', 'Service',
        'tag_value', format('svc-%05s', i)
    ), fact_domain_family('terraform_state_tag_observation')
FROM generate_series(1, 4000) AS i
`, now); err != nil {
		b.Fatalf("seed 4,000 tag observations: %v", err)
	}

	// Seed 1 large single active state generation holding 50,000 tag observations
	// across 5,000 aws_db_instance resources x 10 tags (plus 5,000 superseded rows)
	// so keyset seek and page-bounded buffer counts are proven without touching the
	// multi-scope aws_s3_bucket full-walk cardinality above.
	const (
		single50kScope  = "state_snapshot:s3:single-50k"
		single50kGen    = "gen-single-50k"
		single50kSupGen = "gen-single-50k-sup"
	)
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'state_snapshot', 'terraform_state', 's3://tfstate-bench/single-50k/terraform.tfstate', 'terraform_state', 'single-50k', $2, $2, 'active', $3)
`, single50kScope, now, single50kGen); err != nil {
		b.Fatalf("seed single-50k scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES
    ($1, $2, 'sync', $3::timestamptz, $3::timestamptz, 'active', $3::timestamptz),
    ($4, $2, 'sync', $3::timestamptz, $3::timestamptz, 'superseded', NULL::timestamptz)
`, single50kGen, single50kScope, now, single50kSupGen); err != nil {
		b.Fatalf("seed single-50k generations: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES
    ('f-snap-single-50k', $1, $2, 'terraform_state_snapshot', 'snapshot:single-50k', 'terraform_state', 'snapshot:single-50k', $3, $3, '{"lineage":"lin-single-50k","serial":1}'::jsonb, fact_domain_family('terraform_state_snapshot'))
`, single50kScope, single50kGen, now); err != nil {
		b.Fatalf("seed single-50k snapshot: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT
    'f-s50k-res-' || lpad(i::text, 5, '0'),
    $1,
    $2,
    'terraform_state_resource',
    's50k-res-' || lpad(i::text, 5, '0'),
    'terraform_state',
    's50k-res-' || lpad(i::text, 5, '0'),
    $3::timestamptz,
    $3::timestamptz,
    jsonb_build_object(
        'mode', 'managed',
        'type', 'aws_db_instance',
        'name', 'db_' || lpad(i::text, 4, '0'),
        'address', 'aws_db_instance.db_' || lpad(i::text, 4, '0'),
        'attributes', jsonb_build_object('id', 'db-' || lpad(i::text, 4, '0'))
    ), fact_domain_family('terraform_state_resource')
FROM generate_series(1, 5000) AS i
`, single50kScope, single50kGen, now); err != nil {
		b.Fatalf("seed 5,000 single-50k resources: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT
    'f-s50k-obs-' || lpad(i::text, 6, '0'),
    $1,
    $2,
    'terraform_state_tag_observation',
    's50k-obs-' || lpad(i::text, 6, '0'),
    'terraform_state',
    's50k-obs-' || lpad(i::text, 6, '0'),
    $3::timestamptz,
    $3::timestamptz,
    jsonb_build_object(
        'resource_address', 'aws_db_instance.db_' || lpad((((i - 1) / 10) + 1)::text, 4, '0'),
        'tag_key', 'Tag' || ((i - 1) % 10),
        'tag_value', 'val-' || lpad(i::text, 6, '0')
    ), fact_domain_family('terraform_state_tag_observation')
FROM generate_series(1, 50000) AS i
`, single50kScope, single50kGen, now); err != nil {
		b.Fatalf("seed 50,000 single-50k tag observations: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT
    'f-s50k-sup-obs-' || lpad(i::text, 5, '0'),
    $1,
    $2,
    'terraform_state_tag_observation',
    's50k-sup-obs-' || lpad(i::text, 5, '0'),
    'terraform_state',
    's50k-sup-obs-' || lpad(i::text, 5, '0'),
    $3::timestamptz,
    $3::timestamptz,
    jsonb_build_object(
        'resource_address', 'aws_db_instance.db_' || lpad((((i - 1) / 10) + 1)::text, 4, '0'),
        'tag_key', 'Superseded',
        'tag_value', 'old'
    ), fact_domain_family('terraform_state_tag_observation')
FROM generate_series(1, 5000) AS i
`, single50kScope, single50kSupGen, now); err != nil {
		b.Fatalf("seed 5,000 superseded single-50k tag observations: %v", err)
	}

	for _, stmt := range []string{
		"ANALYZE ingestion_scopes",
		"ANALYZE scope_generations",
		"ANALYZE fact_records",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			b.Fatalf("%s: %v", stmt, err)
		}
	}

	store := NewCrossStackStore(tfstateSQLDB{db: db})
	store.BackendResolver = nil
	const pageLimit = 100

	// Walk 9 pages of size 100 to capture authentic page 10 cursors cleanly.
	walkToPage10 := func(name, sqlText string, buildArgs func(limit int, cs, cf string) []any) (string, string) {
		b.Helper()
		var cs, cf string
		for page := 1; page <= 9; page++ {
			rows, err := store.queryStateRows(ctx, sqlText, buildArgs(pageLimit, cs, cf)...)
			if err != nil {
				b.Fatalf("walk %s page %d: %v", name, page, err)
			}
			if len(rows) < pageLimit {
				b.Fatalf("walk %s page %d returned %d rows, want full page %d to test deep page 10", name, page, len(rows), pageLimit)
			}
			last := rows[len(rows)-1]
			cs, cf = last.ScopeID, last.FactID
		}
		return cs, cf
	}

	arnTypes := array.StringArray([]string{hotARN})
	arnCS10, arnCF10 := walkToPage10("cs_arn", crossStackARNProbeSQL, func(lim int, cs, cf string) []any {
		return []any{arnTypes, lim, cs, cf}
	})

	idVals := array.StringArray([]string{"asg-hot-bench"})
	ancVals := array.StringArray([]string{hotAnchor})
	ancCS10, ancCF10 := walkToPage10("cs_anchor", crossStackIDAndAnchorSQL, func(lim int, cs, cf string) []any {
		return []any{idVals, ancVals, lim, cs, cf}
	})

	tagTypes := array.StringArray([]string{"aws_s3_bucket"})
	tagCS10, tagCF10 := walkToPage10("cs_tag", crossStackTagStateResourcesSQL, func(lim int, cs, cf string) []any {
		return []any{tagTypes, lim, cs, cf}
	})

	// Load the 2,000 multi-scope candidate observation triples matching seeded observations across 25 even active scopes,
	// then walk 9 full pages of size 100 to obtain a genuine page-10 cursor.
	var obsScopes, obsGens, obsAddrs array.StringArray
	obsTargetRows, err := db.QueryContext(ctx, `
		SELECT DISTINCT scope_id, generation_id, payload->>'resource_address'
		FROM fact_records
		WHERE fact_kind = 'terraform_state_tag_observation'
		  AND payload->>'resource_address' LIKE 'aws_s3_bucket.b_%'
		ORDER BY 1, 2, 3
	`)
	if err != nil {
		b.Fatalf("load obs targets: %v", err)
	}
	for obsTargetRows.Next() {
		var s, g, a string
		if err := obsTargetRows.Scan(&s, &g, &a); err != nil {
			_ = obsTargetRows.Close()
			b.Fatalf("scan obs target: %v", err)
		}
		obsScopes = append(obsScopes, s)
		obsGens = append(obsGens, g)
		obsAddrs = append(obsAddrs, a)
	}
	if err := obsTargetRows.Err(); err != nil {
		_ = obsTargetRows.Close()
		b.Fatalf("iterate obs targets: %v", err)
	}
	_ = obsTargetRows.Close()
	if len(obsScopes) < pageLimit*10 {
		b.Fatalf("loaded %d obs targets, want >= %d for deep page 10", len(obsScopes), pageLimit*10)
	}
	var obsCS10, obsCF10 string
	for page := 1; page <= 9; page++ {
		rows, err := store.queryTagObservationRows(ctx, crossStackTagObservationsSQL, obsScopes, obsGens, obsAddrs, pageLimit, obsCS10, obsCF10)
		if err != nil {
			b.Fatalf("walk cs_tag_obs page %d: %v", page, err)
		}
		if len(rows) < pageLimit {
			b.Fatalf("walk cs_tag_obs page %d returned %d rows, want full page %d to test deep page 10", page, len(rows), pageLimit)
		}
		last := rows[len(rows)-1]
		obsCS10, obsCF10 = last.ScopeID, last.FactID
	}

	type queryProbeSpec struct {
		name      string
		prepTypes string
		sqlText   string
		wantIdx   string
		isObs     bool
		p1Args    []any
		p10Args   []any
		budgetP95 float64
	}
	specs := []queryProbeSpec{
		{
			name:      "cs_arn",
			prepTypes: "(text[], int, text, text)",
			sqlText:   crossStackARNProbeSQL,
			wantIdx:   "fact_records_terraform_state_resource_arn_idx",
			p1Args:    []any{arnTypes, pageLimit, "", ""},
			p10Args:   []any{arnTypes, pageLimit, arnCS10, arnCF10},
			budgetP95: 50.0,
		},
		{
			name:      "cs_anchor",
			prepTypes: "(text[], text[], int, text, text)",
			sqlText:   crossStackIDAndAnchorSQL,
			wantIdx:   "fact_records_tfstate_resource_anchor_keys_v1_idx",
			p1Args:    []any{idVals, ancVals, pageLimit, "", ""},
			p10Args:   []any{idVals, ancVals, pageLimit, ancCS10, ancCF10},
			budgetP95: 50.0,
		},
		{
			name:      "cs_tag",
			prepTypes: "(text[], int, text, text)",
			sqlText:   crossStackTagStateResourcesSQL,
			wantIdx:   "fact_records_terraform_state_managed_type_idx",
			p1Args:    []any{tagTypes, pageLimit, "", ""},
			p10Args:   []any{tagTypes, pageLimit, tagCS10, tagCF10},
			budgetP95: 25.0,
		},
		{
			name:      "cs_tag_obs",
			prepTypes: "(text[], text[], text[], int, text, text)",
			sqlText:   crossStackTagObservationsSQL,
			wantIdx:   "fact_records_tfstate_tag_observation_keyset_idx",
			isObs:     true,
			p1Args:    []any{obsScopes, obsGens, obsAddrs, pageLimit, "", ""},
			p10Args:   []any{obsScopes, obsGens, obsAddrs, pageLimit, obsCS10, obsCF10},
			budgetP95: 25.0,
		},
	}

	for _, sp := range specs {
		for _, mode := range []string{"auto", "force_generic_plan"} {
			p1ExecMs, p1Buf, p1Rows := runScaledExplainJSON(b, ctx, db, mode, sp.name+"_p1", sp.prepTypes, sp.sqlText, sp.wantIdx, sp.p1Args...)
			p10ExecMs, p10Buf, p10Rows := runScaledExplainJSON(b, ctx, db, mode, sp.name+"_p10", sp.prepTypes, sp.sqlText, sp.wantIdx, sp.p10Args...)
			if int(p1Rows) != pageLimit || int(p10Rows) != pageLimit {
				b.Fatalf("%s (%s) rows p1=%.0f p10=%.0f, want full page %d on both", sp.name, mode, p1Rows, p10Rows, pageLimit)
			}
			b.Logf(
				"EXPLAIN_SCALE query=%s mode=%s p1_ms=%.3f p1_buffers=%d p1_rows=%.0f p10_ms=%.3f p10_buffers=%d p10_rows=%.0f index=%s seq_scans=0",
				sp.name, mode, p1ExecMs, p1Buf, p1Rows, p10ExecMs, p10Buf, p10Rows, sp.wantIdx,
			)
		}
		p1P50, p1P95, n1 := measureScaledWarmP95(b, ctx, store, sp.sqlText, 40, sp.isObs, sp.p1Args...)
		p10P50, p10P95, n10 := measureScaledWarmP95(b, ctx, store, sp.sqlText, 40, sp.isObs, sp.p10Args...)
		b.Logf(
			"WARM_LATENCY query=%s p1_p50_ms=%.3f p1_p95_ms=%.3f p1_rows=%d p10_p50_ms=%.3f p10_p95_ms=%.3f p10_rows=%d budget_p95_ms=%.1f",
			sp.name, p1P50, p1P95, n1, p10P50, p10P95, n10, sp.budgetP95,
		)
		if p1P95 > sp.budgetP95 || p10P95 > sp.budgetP95 {
			b.Fatalf("%s p95 latency exceeded budget %.1fms (p1_p95=%.3fms p10_p95=%.3fms)", sp.name, sp.budgetP95, p1P95, p10P95)
		}
	}

	if err := runSingleGen50kTagObsProof(b, ctx, db, store, single50kScope, single50kGen); err != nil {
		b.Fatal(err)
	}

	store.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	store.Limit = defaultCrossStackLookupLimit
	store.MaxRows = defaultCrossStackMaxRows
	walkSamples := make([]float64, 0, 16)
	var lastEvidence tfstatecloud.CrossStackEvidence
	b.ResetTimer()
	for b.Loop() {
		iterStart := time.Now()
		ev, err := store.LoadCrossStackEvidence(ctx, tfstatecloud.CrossStackQuery{
			CloudARNs:              []string{hotARN},
			CloudResourceIDs:       []string{"asg-hot-bench"},
			PhysicalAnchorHashes:   []string{hotAnchor},
			TagSearchEnabled:       true,
			CandidateResourceTypes: []string{"aws_s3_bucket"},
		})
		if err != nil {
			b.Fatalf("LoadCrossStackEvidence() scaled bench error = %v", err)
		}
		walkSamples = append(walkSamples, float64(time.Since(iterStart).Nanoseconds())/1e6)
		lastEvidence = ev
	}
	b.StopTimer()
	if len(walkSamples) > 0 {
		sort.Float64s(walkSamples)
		p50 := walkSamples[len(walkSamples)/2]
		p95Idx := (len(walkSamples)*95 + 99) / 100
		if p95Idx >= len(walkSamples) {
			p95Idx = len(walkSamples) - 1
		}
		b.Logf(
			"FULL_WALK_PROD_CEILING limit=%d max_rows=%d samples=%d p50_ms=%.3f p95_ms=%.3f data_matches=%d anchor_matches=%d tag_candidates=%d truncated=%t",
			store.Limit,
			store.MaxRows,
			len(walkSamples),
			p50,
			walkSamples[p95Idx],
			len(lastEvidence.DataCloudMatches),
			len(lastEvidence.ManagedAnchorMatches),
			len(lastEvidence.TagStateCandidates),
			lastEvidence.Truncated,
		)
	}
}

func runSingleGen50kTagObsProof(
	b *testing.B,
	ctx context.Context,
	db *sql.DB,
	store CrossStackStore,
	scopeID string,
	genID string,
) error {
	b.Helper()

	const resourceCount = 5000
	singleScopes := make(array.StringArray, resourceCount)
	singleGens := make(array.StringArray, resourceCount)
	singleAddrs := make(array.StringArray, resourceCount)
	for i := 0; i < resourceCount; i++ {
		singleScopes[i] = scopeID
		singleGens[i] = genID
		singleAddrs[i] = fmt.Sprintf("aws_db_instance.db_%04d", i+1)
	}

	const prodPageLimit = defaultCrossStackLookupLimit
	var cs10, cf10 string
	for page := 1; page <= 9; page++ {
		rows, err := store.queryTagObservationRows(ctx, crossStackTagObservationsSQL, singleScopes, singleGens, singleAddrs, prodPageLimit, cs10, cf10)
		if err != nil {
			return fmt.Errorf("single-50k walk page %d: %w", page, err)
		}
		if len(rows) != prodPageLimit {
			return fmt.Errorf("single-50k walk page %d returned %d rows, want %d", page, len(rows), prodPageLimit)
		}
		last := rows[len(rows)-1]
		cs10, cf10 = last.ScopeID, last.FactID
	}

	const (
		prepTypes       = "(text[], text[], text[], int, text, text)"
		wantIdx         = "fact_records_tfstate_tag_observation_keyset_idx"
		maxPageBufs     = 256
		singlePageBudMs = 50.0
	)
	p1Args := []any{singleScopes, singleGens, singleAddrs, prodPageLimit, "", ""}
	p10Args := []any{singleScopes, singleGens, singleAddrs, prodPageLimit, cs10, cf10}

	for _, mode := range []string{"auto", "force_generic_plan"} {
		p1ExecMs, p1Buf, p1Rows := runScaledExplainJSON(b, ctx, db, mode, "cs_tag_obs_single_50k_p1", prepTypes, crossStackTagObservationsSQL, wantIdx, p1Args...)
		p10ExecMs, p10Buf, p10Rows := runScaledExplainJSON(b, ctx, db, mode, "cs_tag_obs_single_50k_p10", prepTypes, crossStackTagObservationsSQL, wantIdx, p10Args...)
		if int(p1Rows) != prodPageLimit || int(p10Rows) != prodPageLimit {
			return fmt.Errorf("cs_tag_obs_single_50k (%s) rows p1=%.0f p10=%.0f, want %d", mode, p1Rows, p10Rows, prodPageLimit)
		}
		if p1Buf > maxPageBufs || p10Buf > maxPageBufs {
			return fmt.Errorf("cs_tag_obs_single_50k (%s) buffers exceeded O(page) bound %d (p1=%d p10=%d)", mode, maxPageBufs, p1Buf, p10Buf)
		}
		b.Logf(
			"EXPLAIN_SINGLE_GEN_50K query=cs_tag_obs_single_50k mode=%s p1_ms=%.3f p1_buffers=%d p1_rows=%.0f p10_ms=%.3f p10_buffers=%d p10_rows=%.0f index=%s seq_scans=0 lateral_sorts=0",
			mode, p1ExecMs, p1Buf, p1Rows, p10ExecMs, p10Buf, p10Rows, wantIdx,
		)
	}

	p1P50, p1P95, n1 := measureScaledWarmP95(b, ctx, store, crossStackTagObservationsSQL, 20, true, p1Args...)
	p10P50, p10P95, n10 := measureScaledWarmP95(b, ctx, store, crossStackTagObservationsSQL, 20, true, p10Args...)
	b.Logf(
		"WARM_LATENCY_SINGLE_GEN_50K query=cs_tag_obs_single_50k p1_p50_ms=%.3f p1_p95_ms=%.3f p1_rows=%d p10_p50_ms=%.3f p10_p95_ms=%.3f p10_rows=%d budget_p95_ms=%.1f",
		p1P50, p1P95, n1, p10P50, p10P95, n10, singlePageBudMs,
	)
	if p1P95 > singlePageBudMs || p10P95 > singlePageBudMs {
		return fmt.Errorf("cs_tag_obs_single_50k p95 latency exceeded %.1fms (p1=%.3fms p10=%.3fms)", singlePageBudMs, p1P95, p10P95)
	}

	walkStore := store
	walkStore.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	walkStore.Limit = defaultCrossStackLookupLimit
	walkStore.MaxRows = defaultCrossStackMaxRows
	const walkSamplesCount = 10
	walkSamples := make([]float64, 0, walkSamplesCount)
	for i := 0; i < walkSamplesCount; i++ {
		start := time.Now()
		rows, truncated, err := walkStore.queryPaginatedTagObservationRows(ctx, singleScopes, singleGens, singleAddrs, walkStore.Limit, walkStore.MaxRows)
		if err != nil {
			return fmt.Errorf("single-50k full walk iter %d: %w", i, err)
		}
		elapsedMs := float64(time.Since(start).Nanoseconds()) / 1e6
		if len(rows) != walkStore.MaxRows || !truncated {
			return fmt.Errorf("single-50k full walk got %d rows truncated=%t, want %d truncated=true", len(rows), truncated, walkStore.MaxRows)
		}
		if i == 0 {
			for idx, row := range rows {
				if row.ScopeID != scopeID || row.GenerationID != genID {
					return fmt.Errorf("single-50k row[%d] scope/gen = (%q, %q), want (%q, %q)", idx, row.ScopeID, row.GenerationID, scopeID, genID)
				}
				if idx > 0 && row.FactID <= rows[idx-1].FactID {
					return fmt.Errorf("single-50k non-monotonic fact_id at [%d]: %q <= %q", idx, row.FactID, rows[idx-1].FactID)
				}
			}
		}
		walkSamples = append(walkSamples, elapsedMs)
	}
	sort.Float64s(walkSamples)
	p50 := walkSamples[len(walkSamples)/2]
	p95Idx := (len(walkSamples)*95 + 99) / 100
	if p95Idx >= len(walkSamples) {
		p95Idx = len(walkSamples) - 1
	}
	b.Logf(
		"SINGLE_GEN_50K_WALK_PROD_CEILING rows_in_gen=50000 limit=%d max_rows=%d pages=%d samples=%d p50_ms=%.3f p95_ms=%.3f returned=%d truncated=true",
		walkStore.Limit,
		walkStore.MaxRows,
		walkStore.MaxRows/walkStore.Limit,
		len(walkSamples),
		p50,
		walkSamples[p95Idx],
		walkStore.MaxRows,
	)

	// Each resource holds 10 tag observations and no inline tags, so MaxRows=10000
	// populates exactly 1,000 resources (10,000 / 10) with Truncated=true.
	const wantE2ECandidates = defaultCrossStackMaxRows / 10
	e2eStart := time.Now()
	ev, err := walkStore.LoadCrossStackEvidence(ctx, tfstatecloud.CrossStackQuery{
		TagSearchEnabled:       true,
		CandidateResourceTypes: []string{"aws_db_instance"},
	})
	if err != nil {
		return fmt.Errorf("single-50k LoadCrossStackEvidence: %w", err)
	}
	if len(ev.TagStateCandidates) != wantE2ECandidates || !ev.Truncated {
		return fmt.Errorf("single-50k LoadCrossStackEvidence got %d candidates truncated=%t, want %d truncated=true", len(ev.TagStateCandidates), ev.Truncated, wantE2ECandidates)
	}
	for idx, cand := range ev.TagStateCandidates {
		if len(cand.RawTags) != 10 {
			return fmt.Errorf("single-50k candidate[%d] (%s) has %d tags, want 10", idx, cand.Address, len(cand.RawTags))
		}
	}
	b.Logf(
		"SINGLE_GEN_50K_END_TO_END elapsed_ms=%.3f tag_candidates=%d truncated=%t",
		float64(time.Since(e2eStart).Nanoseconds())/1e6,
		len(ev.TagStateCandidates),
		ev.Truncated,
	)
	return nil
}

// runPostgresBackendVarInputsAndRemoteStateReadsLive proves against real
// Postgres that listBackendVarInputFilesForGenerationsQuery resolves
// interpolated S3 backend buckets from fact_kind='content' *.tfvars facts
// (content_path/content_body, REDACTED_ skeleton lines scrubbed) and from
// fact_kind='file' terragrunt_inputs through both
// ListTerraformBackendsByLocators and ListTerraformBackendsByStateKeys, and
// that LoadCrossStackEvidence loads RemoteStateReads across active
// state_snapshot scopes with no prior cloud ARN matches, disambiguating a
// shared state_key to QA vs prod owners via listStateSnapshotScopeContextSQL
// live scope context.
func runPostgresBackendVarInputsAndRemoteStateReadsLive(t *testing.T) {
	ctx := context.Background()
	db := openCrossStackLiveSchema(t, ctx)
	now := time.Date(2026, time.December, 8, 10, 0, 0, 0, time.UTC)
	mustExec := func(label, stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
	}
	seedRepo := func(repoID string, parsed map[string]any) (string, string) {
		t.Helper()
		sc := "repository:" + repoID
		gen := "gen-" + repoID
		mustExec("scope "+repoID, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'repository', 'git', $2, 'git', $2, $3, $3, 'active', $4)`, sc, repoID, now, gen)
		mustExec("gen "+repoID, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ($1, $2, 'sync', $3, $3, 'active', $3)`, gen, sc, now)
		repoPayload, _ := json.Marshal(map[string]any{"repo_id": repoID, "local_path": "/repos/" + repoID})
		mustExec("repo fact "+repoID, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ($1, $2, $3, 'repository', $2, 'git', $2, $4, $4, $5::jsonb, fact_domain_family('repository'))`, "f-repo-"+repoID, sc, gen, now, string(repoPayload))
		filePayload, _ := json.Marshal(map[string]any{"repo_id": repoID, "relative_path": "main.tf", "parsed_file_data": parsed})
		mustExec("file fact "+repoID, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ($1, $2, $3, 'file', $4, 'git', $4, $5, $5, $6::jsonb, fact_domain_family('file'))`, "f-file-"+repoID, sc, gen, "file:"+repoID+":main.tf", now, string(filePayload))
		return sc, gen
	}
	backend := func(bucket string, literal bool, key, uid string) map[string]any {
		return map[string]any{"backend_kind": "s3", "bucket": bucket, "bucket_is_literal": literal, "key": key, "key_is_literal": true, "region": "us-east-1", "region_is_literal": true, "path": "backend.tf", "line_number": 2, "uid": uid}
	}

	wantTargetByScope := map[string]string{}
	for _, env := range []string{"qa", "prod"} {
		account := "111122223333"
		if env == "prod" {
			account = "999988887777"
		}
		// Net owner: interpolated bucket resolved only via var inputs.
		netRepo := "repo-net-" + env + "-varlive"
		netScope, netGen := seedRepo(netRepo, map[string]any{
			"terraform_backends": []map[string]any{backend("${var.aws_profile}-terraform-state", false, "net/terraform.tfstate", "tb-net-"+env+"-varlive")},
		})
		switch env {
		case "qa":
			contentPayload, _ := json.Marshal(map[string]any{
				"repo_id": netRepo, "content_path": "envs/qa.tfvars",
				"content_body": "REDACTED_secret_literal\naws_profile = \"acme-qa\"\naccount_id = \"111122223333\"\ndb_pass = REDACTED_password_literal\n",
			})
			mustExec("content tfvars qa", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('f-content-net-qa-varlive', $1, $2, 'content', 'content:net-qa:qa.tfvars', 'git', 'content:net-qa:qa.tfvars', $3, $3, $4::jsonb, fact_domain_family('content'))`, netScope, netGen, now, string(contentPayload))
		case "prod":
			tgPayload, _ := json.Marshal(map[string]any{
				"repo_id": netRepo, "relative_path": "envs/prod/terragrunt.hcl",
				"parsed_file_data": map[string]any{"terragrunt_inputs": []map[string]any{
					{"name": "aws_profile", "value": "acme-prod", "path": "envs/prod/terragrunt.hcl"},
					{"name": "aws_account_id", "value": account, "path": "envs/prod/terragrunt.hcl"},
				}},
			})
			mustExec("terragrunt prod", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('f-tg-net-prod-varlive', $1, $2, 'file', 'file:net-prod:terragrunt.hcl', 'git', 'file:net-prod:terragrunt.hcl', $3, $3, $4::jsonb, fact_domain_family('file'))`, netScope, netGen, now, string(tgPayload))
		}
		// App consumer: literal own backend + interpolated-bucket remote-state HCL read of the shared net key.
		appRepo := "repo-app-" + env + "-varlive"
		appRepoScope, _ := seedRepo(appRepo, map[string]any{
			"terraform_backends": []map[string]any{backend("acme-"+env+"-terraform-state", true, "app/terraform.tfstate", "tb-app-"+env+"-varlive")},
			"terraform_data_sources": []map[string]any{{
				"name": "terraform_remote_state.network", "data_type": "terraform_remote_state", "data_name": "network", "backend": "s3",
				"remote_state_config":  map[string]any{"key": "net/terraform.tfstate"},
				"remote_state_locator": map[string]any{"bucket": "${var.aws_profile}-terraform-state", "bucket_is_literal": false, "key": "net/terraform.tfstate", "key_is_literal": true},
				"path":                 "main.tf", "line_number": 12,
			}},
		})
		// Active state snapshot scope for the app stack (no ARN matches seeded).
		locator := "s3://acme-" + env + "-terraform-state/app/terraform.tfstate"
		stateScope, err := scope.NewTerraformStateSnapshotScope(appRepoScope, "s3", locator, nil)
		if err != nil {
			t.Fatalf("NewTerraformStateSnapshotScope(%s): %v", env, err)
		}
		lineage := "lin-app-" + env + "-varlive"
		stateGen, err := scope.NewTerraformStateSnapshotGeneration(stateScope.ScopeID, 3, lineage, now)
		if err != nil {
			t.Fatalf("NewTerraformStateSnapshotGeneration(%s): %v", env, err)
		}
		mustExec("state scope "+env, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'state_snapshot', 'terraform-state', $2, 'terraform-state', $3, $4, $4, 'active', $5)`, stateScope.ScopeID, locator, env, now, stateGen.GenerationID)
		mustExec("state gen "+env, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ($1, $2, 'sync', $3, $3, 'active', $3)`, stateGen.GenerationID, stateScope.ScopeID, now)
		mustExec("snapshot "+env, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ($1, $2, $3, 'terraform_state_snapshot', $4, 'terraform-state', $4, $5, $5, $6::jsonb, fact_domain_family('terraform_state_snapshot'))`,
			"f-snap-"+env+"-varlive", stateScope.ScopeID, stateGen.GenerationID, "snap-"+env+"-varlive", now, fmt.Sprintf(`{"lineage":%q,"serial":3}`, lineage))
		mustExec("remote read "+env, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ($1, $2, $3, 'terraform_state_resource', $4, 'terraform-state', $4, $5, $5, $6::jsonb, fact_domain_family('terraform_state_resource'))`,
			"f-rs-"+env+"-varlive", stateScope.ScopeID, stateGen.GenerationID, "rs-"+env+"-varlive", now,
			`{"mode":"data","type":"terraform_remote_state","address":"data.terraform_remote_state.network","attributes":{"backend":"s3","config":{},"outputs":{}}}`)
		wantTargetByScope[stateScope.ScopeID] = "tb-net-" + env + "-varlive"
	}

	query := PostgresTerraformBackendQuery{DB: tfstateSQLDB{db: db}}
	stateKey := tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: "net/terraform.tfstate"}
	ownersByKey, err := query.ListTerraformBackendsByStateKeys(ctx, []tfstatebackend.BackendStateKey{stateKey})
	if err != nil {
		t.Fatalf("ListTerraformBackendsByStateKeys() live error = %v", err)
	}
	owners := ownersByKey[stateKey]
	if len(owners) != 2 {
		t.Fatalf("live state-key owners = %+v, want QA and prod owners", owners)
	}
	byEnv := map[string]tfstatebackend.StateKeyOwner{}
	for _, owner := range owners {
		if strings.Contains(owner.Bucket, "REDACTED") {
			t.Fatalf("owner bucket leaked REDACTED marker: %+v", owner)
		}
		byEnv[owner.Environment] = owner
	}
	if qa := byEnv["qa"]; qa.Bucket != "acme-qa-terraform-state" || !qa.BucketExact || qa.Account != "111122223333" || qa.Row.BackendUID != "tb-net-qa-varlive" {
		t.Fatalf("live QA owner from content tfvars = %+v, want acme-qa exact tb-net-qa-varlive", qa)
	}
	if prod := byEnv["prod"]; prod.Bucket != "acme-prod-terraform-state" || !prod.BucketExact || prod.Account != "999988887777" || prod.Row.BackendUID != "tb-net-prod-varlive" {
		t.Fatalf("live prod owner from terragrunt inputs = %+v, want acme-prod exact tb-net-prod-varlive", prod)
	}

	qaHash := coretfstate.ScopeLocatorHash(coretfstate.BackendS3, "s3://acme-qa-terraform-state/net/terraform.tfstate")
	locatorKey := tfstatebackend.BackendLocatorKey{BackendKind: "s3", LocatorHash: qaHash}
	byLocator, err := query.ListTerraformBackendsByLocators(ctx, []tfstatebackend.BackendLocatorKey{locatorKey})
	if err != nil {
		t.Fatalf("ListTerraformBackendsByLocators() live error = %v", err)
	}
	if rows := byLocator[locatorKey]; len(rows) != 1 || rows[0].RepoID != "repo-net-qa-varlive" {
		t.Fatalf("live locator rows = %+v, want single repo-net-qa-varlive row", byLocator[locatorKey])
	}

	store := NewCrossStackStore(tfstateSQLDB{db: db})
	ev, err := store.LoadCrossStackEvidence(ctx, tfstatecloud.CrossStackQuery{})
	if err != nil {
		t.Fatalf("LoadCrossStackEvidence() live without ARN matches error = %v", err)
	}
	if len(ev.RemoteStateReads) != 2 {
		t.Fatalf("live RemoteStateReads = %+v, want QA and prod reads across active scopes", ev.RemoteStateReads)
	}
	for _, read := range ev.RemoteStateReads {
		want := wantTargetByScope[read.StateScopeID]
		if read.Ambiguous || read.TargetBackendUID != want {
			t.Fatalf("live read for scope %q = %#v, want TargetBackendUID=%q", read.StateScopeID, read, want)
		}
		if read.ResolutionMode != string(tfstatebackend.StateKeyModeUniqueKeyFallback) {
			t.Fatalf("live read ResolutionMode = %q, want unique_key_fallback (%#v)", read.ResolutionMode, read)
		}
	}
}

const (
	cursorLiveHotARN    = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/hot-13803/001"
	cursorLiveHotAnchor = "hot-13803-id"
)

// seedCrossStackCursorFixture loads enough terraform_state_resource rows across
// many active state_snapshot scopes that the planner has a real choice between
// the selective ARN / anchor indexes and the scope_id-led leaf indexes. Five
// scopes (s005, s015, s025, s035, s058) each hold one row matching the hot ARN and
// the hot anchor key; every other row is unique noise. It returns the
// expected fact ids of the hot rows in (scope_id, fact_id) order.
func seedCrossStackCursorFixture(t *testing.T, ctx context.Context, db *sql.DB) []string {
	t.Helper()
	now := time.Date(2026, time.December, 7, 16, 0, 0, 0, time.UTC)
	exec := func(label, stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
	}
	exec("scopes", `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 's' || lpad(n::text, 3, '0'), 'state_snapshot', 'terraform-state', 's' || n, 'terraform-state', 's' || n, $1, $1, 'active', 'g' || lpad(n::text, 3, '0')
FROM generate_series(0, 59) AS n`, now)
	exec("generations", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
SELECT 'g' || lpad(n::text, 3, '0'), 's' || lpad(n::text, 3, '0'), 'sync', $1, $1, 'active', $1
FROM generate_series(0, 59) AS n`, now)
	exec("noise resources", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT 'f-' || lpad(n::text, 3, '0') || '-' || lpad(r::text, 4, '0'),
       's' || lpad(n::text, 3, '0'), 'g' || lpad(n::text, 3, '0'),
       'terraform_state_resource',
       'k-' || n || '-' || r, 'terraform-state', 'k-' || n || '-' || r, $1, $1,
       jsonb_build_object('mode', 'managed', 'type', 'aws_s3_bucket',
           'address', 'aws_s3_bucket.b' || r,
           'attributes', jsonb_build_object(
               'id', 'noise-' || n || '-' || r,
               'arn', 'arn:aws:s3:::noise-' || n || '-' || r)),
       fact_domain_family('terraform_state_resource')
FROM generate_series(0, 59) AS n, generate_series(0, 899) AS r`, now)
	var want []string
	for _, n := range []int{5, 15, 25, 35, 58} {
		scopeID := fmt.Sprintf("s%03d", n)
		factID := fmt.Sprintf("f-%s-hot", scopeID)
		payload, err := json.Marshal(map[string]any{
			"mode": "data", "type": "aws_lb_target_group", "address": "data.aws_lb_target_group.hot",
			"attributes": map[string]any{"id": cursorLiveHotAnchor, "arn": cursorLiveHotARN},
		})
		if err != nil {
			t.Fatalf("marshal hot payload: %v", err)
		}
		exec("hot resource "+scopeID, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ($1, $2, $3, 'terraform_state_resource', $1, 'terraform-state', $1, $4, $4, $5::jsonb, fact_domain_family('terraform_state_resource'))`,
			factID, scopeID, fmt.Sprintf("g%03d", n), now, string(payload))
		want = append(want, factID)
	}
	exec("analyze fact_records", "ANALYZE fact_records")
	exec("analyze ingestion_scopes", "ANALYZE ingestion_scopes")
	return want
}

// runCursorProbePage executes the production SQL for one page and returns the
// ordered fact ids.
func runCursorProbePage(t *testing.T, ctx context.Context, db *sql.DB, sqlText string, args ...any) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx, sqlText, args...)
	if err != nil {
		t.Fatalf("query page: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var factID, scopeID, generationID, lineage string
		var payload []byte
		if err := rows.Scan(&factID, &scopeID, &generationID, &lineage, &payload); err != nil {
			t.Fatalf("scan page row: %v", err)
		}
		ids = append(ids, factID)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate page: %v", err)
	}
	return ids
}

// runPostgresCrossStackProbePage2CursorKeepsSelectiveIndex13803 proves on a
// live PostgreSQL that a non-empty keyset cursor (page 2+) does not let the
// planner swap the selective ARN / anchor index for a scope_id-led B-tree leaf
// index, and that cursor pagination returns exactly the expected rows.
func runPostgresCrossStackProbePage2CursorKeepsSelectiveIndex13803(t *testing.T) {
	ctx := context.Background()
	db := openCrossStackLiveSchema(t, ctx)
	hot := seedCrossStackCursorFixture(t, ctx, db)

	arnArgs := func(limit int, cursorScope, cursorFact string) []any {
		return []any{array.StringArray{cursorLiveHotARN}, limit, cursorScope, cursorFact}
	}
	anchorArgs := func(limit int, cursorScope, cursorFact string) []any {
		return []any{array.StringArray{cursorLiveHotAnchor}, array.StringArray{}, limit, cursorScope, cursorFact}
	}
	probes := []struct {
		name    string
		prep    string
		sqlText string
		args    func(int, string, string) []any
		wantIdx string
	}{
		{"cs_arn", "(text[], int, text, text)", crossStackARNProbeSQL, arnArgs, "fact_records_terraform_state_resource_arn_idx"},
		{"cs_anchor", "(text[], text[], int, text, text)", crossStackIDAndAnchorSQL, anchorArgs, "fact_records_tfstate_resource_anchor_keys_v1_idx"},
	}

	for _, p := range probes {
		t.Run(p.name+"/pagination", func(t *testing.T) {
			page1 := runCursorProbePage(t, ctx, db, p.sqlText, p.args(2, "", "")...)
			if !slices.Equal(page1, hot[:2]) {
				t.Fatalf("page 1 = %v, want %v", page1, hot[:2])
			}
			page2 := runCursorProbePage(t, ctx, db, p.sqlText, p.args(2, "s015", page1[1])...)
			if !slices.Equal(page2, hot[2:4]) {
				t.Fatalf("page 2 = %v, want %v", page2, hot[2:4])
			}
			page3 := runCursorProbePage(t, ctx, db, p.sqlText, p.args(2, "s035", page2[1])...)
			if !slices.Equal(page3, hot[4:]) {
				t.Fatalf("page 3 = %v, want %v", page3, hot[4:])
			}
			page4 := runCursorProbePage(t, ctx, db, p.sqlText, p.args(2, "s058", page3[0])...)
			if len(page4) != 0 {
				t.Fatalf("page 4 = %v, want empty", page4)
			}
			// Same scope, fact_id tie-break: cursor inside a scope must skip only
			// rows at or before the cursor fact_id.
			sameScope := runCursorProbePage(t, ctx, db, p.sqlText, p.args(2, "s015", "f-s015-hot")...)
			if !slices.Equal(sameScope, hot[2:4]) {
				t.Fatalf("same-scope cursor = %v, want %v", sameScope, hot[2:4])
			}
			before := runCursorProbePage(t, ctx, db, p.sqlText, p.args(2, "s015", "f-s015-a")...)
			if !slices.Equal(before, hot[1:3]) {
				t.Fatalf("cursor before fact in scope = %v, want %v", before, hot[1:3])
			}
		})

		for _, cursor := range []string{"s015", "s057", "s059", "s999"} {
			for _, mode := range []string{"auto", "force_generic_plan"} {
				t.Run(p.name+"/explain_cursor_"+cursor+"/"+mode, func(t *testing.T) {
					plan, raw := explainCursorProbe(t, ctx, db, mode, p.name, p.prep, p.sqlText, p.args(2, cursor, "f-"+cursor+"-hot"))
					for idx := range plan.resourceScans {
						for _, banned := range []string{"scope_id_generation_id_fact_kind", "active_fact_kind_idx"} {
							if strings.Contains(idx, banned) {
								t.Fatalf("%s cursor %s (%s) planner hijacked by %s (resource-row indexes=%v):\n%s", p.name, cursor, mode, idx, plan.resourceScans, raw)
							}
						}
					}
					if _, ok := plan.resourceScans[p.wantIdx]; !ok {
						t.Fatalf("%s cursor %s (%s) did not use %s (resource-row indexes=%v):\n%s", p.name, cursor, mode, p.wantIdx, plan.resourceScans, raw)
					}
				})
			}
		}
	}
}

// explainCursorProbe runs EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) for a prepared
// statement under plan_cache_mode=mode on a dedicated connection and returns the
// set of index names used plus the raw plan text for failure output.
func explainCursorProbe(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	mode, name, prepTypes, sqlText string,
	args []any,
) (cursorProbePlan, string) {
	t.Helper()
	stmt := fmt.Sprintf("cursor_%s_%s", name, mode)
	if _, err := db.ExecContext(ctx, "SET plan_cache_mode = "+mode); err != nil {
		t.Fatalf("SET plan_cache_mode: %v", err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), "RESET plan_cache_mode") })
	if _, err := db.ExecContext(ctx, fmt.Sprintf("PREPARE %s %s AS %s", stmt, prepTypes, sqlText)); err != nil {
		t.Fatalf("PREPARE %s: %v", stmt, err)
	}
	t.Cleanup(func() { _, _ = db.ExecContext(context.Background(), "DEALLOCATE "+stmt) })
	var raw []byte
	exec := "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE " + stmt + formatPGExecuteArgs(args)
	if err := db.QueryRowContext(ctx, exec).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN %s: %v", stmt, err)
	}
	var parsed []scaledExplainJSONRoot
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed) != 1 {
		t.Fatalf("decode EXPLAIN %s: err=%v raw=%s", stmt, err, raw)
	}
	indexes := map[string]struct{}{}
	seq := 0
	walkScaledPlan(parsed[0].Plan, indexes, &seq, map[string]struct{}{})
	if seq != 0 {
		t.Fatalf("%s (%s) seq-scanned fact_records %d time(s):\n%s", name, mode, seq, raw)
	}
	var detailed []struct {
		Plan cursorPlanNode `json:"Plan"`
	}
	if err := json.Unmarshal(raw, &detailed); err != nil || len(detailed) != 1 {
		t.Fatalf("decode EXPLAIN nodes %s: err=%v", stmt, err)
	}
	plan := cursorProbePlan{resourceScans: map[string]struct{}{}}
	detailed[0].Plan.collectResourceScans(plan.resourceScans)
	return plan, string(raw)
}

// cursorProbePlan holds the indexes the planner chose to read
// terraform_state_resource rows, excluding the per-row snapshot lineage lookup
// that legitimately seeks the scope_id-led leaf index.
type cursorProbePlan struct {
	resourceScans map[string]struct{}
}

type cursorPlanNode struct {
	IndexName string           `json:"Index Name"`
	IndexCond string           `json:"Index Cond"`
	Plans     []cursorPlanNode `json:"Plans"`
}

func (n cursorPlanNode) collectResourceScans(into map[string]struct{}) {
	if n.IndexName != "" && !strings.Contains(n.IndexCond, "terraform_state_snapshot") &&
		!strings.Contains(n.IndexName, "scope_generations") && !strings.Contains(n.IndexName, "ingestion_scopes") {
		into[n.IndexName] = struct{}{}
	}
	for _, child := range n.Plans {
		child.collectResourceScans(into)
	}
}
