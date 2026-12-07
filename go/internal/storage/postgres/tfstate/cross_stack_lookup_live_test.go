// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/redact"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/terraformschema"
)

func openCrossStackLiveSchema(t *testing.T, ctx context.Context, dsn string) *sql.DB {
	t.Helper()
	schemaName := fmt.Sprintf("cross_stack_live_%d", time.Now().UnixNano())
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("sql.Open() error = %v, want nil", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create schema %s error = %v", schemaName, err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
	})
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schemaName); err != nil {
		t.Fatalf("set search_path error = %v", err)
	}
	for _, defName := range []string{
		"ingestion_scopes",
		"scope_generations",
		"fact_records",
		"ingestion_scopes_active_state_snapshot_index",
		"fact_records_terraform_state_resource_arn_idx",
		"eshu_tfstate_resource_anchor_keys_v1",
		"fact_records_tfstate_resource_anchor_keys_v1_idx",
		"fact_records_terraform_state_managed_type_idx",
	} {
		sqlStmt := tfstateMigrationSQL(t, defName)
		if _, err := db.ExecContext(ctx, sqlStmt); err != nil {
			t.Fatalf("apply migration %q error = %v", defName, err)
		}
	}
	return db
}

func TestPostgresCrossStackLookupLiveQueriesAndIndexes(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN is not set; skipping live cross-stack lookup proof")
	}

	ctx := context.Background()
	db := openCrossStackLiveSchema(t, ctx, dsn)
	now := time.Date(2026, time.December, 7, 16, 0, 0, 0, time.UTC)

	mustExec := func(label, stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
	}

	resolver, err := terraformstate.LoadPackagedSchemaResolver(terraformschema.DefaultSchemaDir())
	if err != nil {
		t.Fatalf("LoadPackagedSchemaResolver: %v", err)
	}
	rKey, err := redact.NewKey([]byte("cross-stack-live-proof-redaction-key"))
	if err != nil {
		t.Fatalf("NewKey: %v", err)
	}
	rRules, err := redact.NewRuleSet("live-v1", []string{"password"})
	if err != nil {
		t.Fatalf("NewRuleSet: %v", err)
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
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'repository', $2, 'git', $2, $4, $4, $5::jsonb)`,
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
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'file', $4, 'git', $4, $5, $5, $6::jsonb)`,
			"f-file-"+r.repoID, r.sc, r.gen, "file:"+r.repoID+":main.tf", now, string(filePayload))
	}

	const (
		lineageApp = "lin-live-app-1"
		lineageNet = "lin-live-net-1"
		tgARN      = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/live/1"
	)

	// Scope 1: parsed through real collector/terraformstate.Parse (NO lineage in resource payloads!)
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

	rawAppState := `{
		"version": 4,
		"serial": 10,
		"lineage": "` + lineageApp + `",
		"resources": [
			{
				"mode": "data",
				"type": "aws_lb_target_group",
				"name": "shared",
				"provider": "provider[\"registry.terraform.io/hashicorp/aws\"]",
				"instances": [{
					"attributes": {"id": "` + tgARN + `", "arn": "` + tgARN + `", "name": "live-tg"}
				}]
			},
			{
				"mode": "managed",
				"type": "aws_autoscaling_group",
				"name": "this",
				"module": "module.app",
				"provider": "provider[\"registry.terraform.io/hashicorp/aws\"]",
				"instances": [{
					"attributes": {"id": "asg-live-app", "name": "asg-live-app"}
				}]
			},
			{
				"mode": "managed",
				"type": "aws_s3_bucket",
				"name": "tagged",
				"provider": "provider[\"registry.terraform.io/hashicorp/aws\"]",
				"instances": [{
					"attributes": {
						"id": "live-tagged-bucket",
						"tags_all": {"TerraformStack": "payments", "Service": "checkout"}
					}
				}]
			},
			{
				"mode": "data",
				"type": "terraform_remote_state",
				"name": "network",
				"provider": "provider[\"terraform.io/builtin/terraform\"]",
				"instances": [{
					"attributes": {
						"backend": "s3",
						"config": {"value": {"bucket": "tfstate-live", "key": "net/terraform.tfstate"}}
					}
				}]
			}
		]
	}`
	parsedApp, err := terraformstate.Parse(ctx, strings.NewReader(rawAppState), terraformstate.ParseOptions{
		Scope:          appScopeVal,
		Generation:     appGenVal,
		Source:         terraformstate.StateKey{BackendKind: terraformstate.BackendS3, Locator: appLocator},
		ObservedAt:     now,
		RedactionKey:   rKey,
		RedactionRules: rRules,
		SchemaResolver: resolver,
		FencingToken:   1,
	})
	if err != nil {
		t.Fatalf("terraformstate.Parse(app): %v", err)
	}
	for i, env := range parsedApp.Facts {
		raw, mErr := json.Marshal(env.Payload)
		if mErr != nil {
			t.Fatalf("Marshal(%s): %v", env.FactKind, mErr)
		}
		mustExec(fmt.Sprintf("insert app fact %d", i), `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, $4, $5, 'terraform-state', $5, $6, $6, $7::jsonb)`,
			fmt.Sprintf("f-app-%03d", i), env.ScopeID, env.GenerationID, env.FactKind, env.StableFactKey, now, string(raw))
	}
	// Seed a tombstone row in appScopeVal matching tgARN to prove crossStackARNProbeSQL excludes is_tombstone=TRUE!
	mustExec("insert tombstone tg row", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ('f-app-tombstone-tg', $1, $2, 'terraform_state_resource', 'tombstone-tg', 'terraform-state', 'tombstone-tg', $3, $3, TRUE, $4::jsonb)`,
		appScopeVal.ScopeID, appGenVal.GenerationID, now,
		`{"mode":"data","type":"aws_lb_target_group","address":"data.aws_lb_target_group.tombstone","attributes":{"arn":"`+tgARN+`"}}`)

	// Unredacted canonical tag observation + second active state scope so keyset pagination across scopes is exercised!
	mustExec("insert canonical unredacted obs", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('f-app-canon-obs-1', $1, $2, 'terraform_state_tag_observation', 'canon-obs-1', 'terraform-state', 'canon-obs-1', $3, $3,
        '{"resource_address":"aws_s3_bucket.tagged","tag_key":"TerraformStack","tag_value":"payments"}'::jsonb)`,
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
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('f-net-snap', $1, $2, 'terraform_state_snapshot', 'snap-net', 'terraform-state', 'snap-net', $3, $3, $4::jsonb)`,
		netScopeVal.ScopeID, netGenVal.GenerationID, now, fmt.Sprintf(`{"lineage":%q,"serial":5}`, lineageNet))
	mustExec("insert net s3 row", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('f-net-s3', $1, $2, 'terraform_state_resource', 'net-s3', 'terraform-state', 'net-s3', $3, $3,
        '{"mode":"managed","type":"aws_s3_bucket","address":"aws_s3_bucket.net_logs","attributes":{"id":"net-logs"}}'::jsonb)`,
		netScopeVal.ScopeID, netGenVal.GenerationID, now)
	mustExec("insert net tag obs", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ('f-net-obs', $1, $2, 'terraform_state_tag_observation', 'net-obs', 'terraform-state', 'net-obs', $3, $3,
        '{"resource_address":"aws_s3_bucket.net_logs","tag_key":"TerraformStack","tag_value":"network"}'::jsonb)`,
		netScopeVal.ScopeID, netGenVal.GenerationID, now)

	// Add background noise rows so planner statistics are non-degenerate and ANALYZE sees multiple rows.
	for i := 0; i < 64; i++ {
		mustExec("insert noise", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'terraform_state_resource', $1, 'terraform-state', $1, $4, $4,
        '{"mode":"managed","type":"aws_iam_role","address":"aws_iam_role.noise","attributes":{"id":"noise"}}'::jsonb)`,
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
			t.Fatalf("%s (%s) did not use %s:\n%s", name, mode, wantIdx, plan)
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
}
