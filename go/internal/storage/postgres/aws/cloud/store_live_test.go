// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	cloudjoin "github.com/eshu-hq/eshu/go/internal/reducer/aws/endpoint/join"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	awscloud "github.com/eshu-hq/eshu/go/internal/storage/postgres/aws/cloud"
	clouddrift "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/drift"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/eshu-hq/eshu/go/internal/tfstate"
)

func openAWSCloudProofDB(t *testing.T, opts ...postgresproof.OpenOption) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_AWS_CLOUD_STORE_PROOF_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_AWS_CLOUD_STORE_PROOF_DISPOSABLE"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
		optIn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DISPOSABLE"))
	}
	if dsn != "" {
		var err error
		dsn, err = postgresproof.WithDatabase(dsn, "postgres")
		if err != nil {
			t.Fatalf("retarget aws/cloud proof DSN to postgres: %v", err)
		}
	}
	template := postgresproof.OpenBootstrapTemplate(t, dsn, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	return postgresproof.OpenBootstrapTemplateClone(t, dsn, optIn, 5*time.Minute, template, opts...)
}

func mustExecLiveSQL(ctx context.Context, t *testing.T, execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, label, stmt string, args ...any,
) {
	t.Helper()
	if _, err := execer.ExecContext(ctx, stmt, args...); err != nil {
		t.Fatalf("%s: %v", label, err)
	}
}

func seedRepoWithS3Backend(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	repoID, bucket, key string,
	now time.Time,
) {
	t.Helper()
	scopeID := "repository:" + repoID
	genID := "gen-" + repoID + "-1"
	mustExecLiveSQL(ctx, t, db, "seed repo scope "+repoID, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $2, 'git', $2, $3, $3, 'active', $4, '{}'::jsonb)`, scopeID, repoID, now, genID)
	mustExecLiveSQL(ctx, t, db, "seed repo gen "+repoID, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, source_commit_sha, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'sync', $3, $4, $4, $4, 'active', '{}'::jsonb)`, genID, scopeID, "sha-"+repoID, now)
	repoPayload, _ := json.Marshal(map[string]any{"repo_id": repoID, "local_path": "/" + repoID})
	mustExecLiveSQL(ctx, t, db, "seed repo fact "+repoID, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'repository', fact_domain_family('repository'), $4, 'git', $4, $5, $5, $6::jsonb)`, "fact-"+repoID+"-repo", scopeID, genID, scopeID, now, string(repoPayload))
	backendPayload, _ := json.Marshal(map[string]any{
		"repo_id":       repoID,
		"relative_path": "backend.tf",
		"parsed_file_data": map[string]any{
			"terraform_backends": []map[string]any{{
				"backend_kind":      "s3",
				"bucket":            bucket,
				"bucket_is_literal": true,
				"key":               key,
				"key_is_literal":    true,
				"region":            "us-east-1",
				"region_is_literal": true,
			}},
		},
	})
	mustExecLiveSQL(ctx, t, db, "seed backend fact "+repoID, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'file', fact_domain_family('file'), $4, 'git', $4, $5, $5, $6::jsonb)`, "fact-"+repoID+"-backend", scopeID, genID, "file:"+repoID+":backend.tf", now, string(backendPayload))
}

// insertTfstateGenerationFacts seeds one state-snapshot generation whose
// terraform_state_resource fact replicates, field for field, the envelope
// shape captured from the production Terraform-state parser for an
// aws_ecs_service resource (address, attributes, correlation anchors,
// stable fact identity) before the parser moved to the satellite
// collector (#13256). Only the parameters vary per generation, so the
// shape is synthesized locally instead of replaying one cassette per call.
func insertTfstateGenerationFacts(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	stScope scope.IngestionScope,
	serial int64,
	lineage string,
	status string,
	bucket, key, svcName, clusterARN, serviceARN string,
	tombstone bool,
	now time.Time,
) {
	t.Helper()
	stGen, err := scope.NewTerraformStateSnapshotGeneration(stScope.ScopeID, serial, lineage, now)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotGeneration: %v", err)
	}
	locator := fmt.Sprintf("s3://%s/%s", bucket, key)
	address := "module.ecs.aws_ecs_service." + svcName
	stableKey := "terraform_state_resource:resource:" + address
	schemaVersion, _ := cloud.TerraformStateSchemaVersion("terraform_state_resource")
	resourceFact := facts.Envelope{
		FactID: facts.StableID("TerraformStateFact", map[string]any{
			"fact_kind":     "terraform_state_resource",
			"stable_key":    stableKey,
			"scope_id":      stScope.ScopeID,
			"generation_id": stGen.GenerationID,
		}),
		ScopeID:          stScope.ScopeID,
		GenerationID:     stGen.GenerationID,
		FactKind:         "terraform_state_resource",
		StableFactKey:    stableKey,
		SchemaVersion:    schemaVersion,
		CollectorKind:    string(scope.CollectorTerraformState),
		FencingToken:     serial,
		SourceConfidence: facts.SourceConfidenceObserved,
		ObservedAt:       now,
		Payload: map[string]any{
			"address": address,
			"attributes": map[string]any{
				"id":      serviceARN,
				"name":    svcName,
				"cluster": clusterARN,
			},
			"correlation_anchors": []any{
				map[string]any{
					"anchor_kind": "id",
					"value_hash": facts.StableID("TerraformStateCorrelationAnchor", map[string]any{
						"anchor_kind": "id",
						"value":       serviceARN,
					}),
				},
				map[string]any{
					"anchor_kind": "name",
					"value_hash": facts.StableID("TerraformStateCorrelationAnchor", map[string]any{
						"anchor_kind": "name",
						"value":       svcName,
					}),
				},
			},
			"mode":     "managed",
			"module":   "module.ecs",
			"name":     svcName,
			"provider": `provider["registry.terraform.io/hashicorp/aws"]`,
			"type":     "aws_ecs_service",
		},
		SourceRef: facts.Ref{
			SourceSystem:   string(scope.CollectorTerraformState),
			ScopeID:        stScope.ScopeID,
			GenerationID:   stGen.GenerationID,
			FactKey:        stableKey,
			SourceURI:      "terraform_state:s3:" + tfstate.LocatorHash(tfstate.StateKey{BackendKind: tfstate.BackendS3, Locator: locator}),
			SourceRecordID: address,
		},
	}
	parsedFacts := []facts.Envelope{resourceFact}

	mustExecLiveSQL(ctx, t, db, "upsert state scope", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'state_snapshot', 'terraform_state', $2, 'terraform_state', $3, $4, $4, 'active', CASE WHEN $5 = 'active' THEN $6 ELSE NULL END, '{}'::jsonb)
ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = CASE WHEN $5 = 'active' THEN EXCLUDED.active_generation_id ELSE ingestion_scopes.active_generation_id END`,
		stScope.ScopeID, fmt.Sprintf("s3://%s/%s", bucket, key), stScope.PartitionKey, now, status, stGen.GenerationID)
	mustExecLiveSQL(ctx, t, db, "insert state gen", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'snapshot', $3, $3, $3, $4, '{}'::jsonb)`, stGen.GenerationID, stScope.ScopeID, now, status)

	for _, env := range parsedFacts {
		if env.FactKind != "terraform_state_resource" {
			continue
		}
		if _, hasRepo := env.Payload["repo_id"]; hasRepo {
			t.Fatalf("real terraform_state_resource unexpectedly contains repo_id: %+v", env.Payload)
		}
		if _, hasPath := env.Payload["path"]; hasPath {
			t.Fatalf("real terraform_state_resource unexpectedly contains path: %+v", env.Payload)
		}
		rawPayload, mErr := json.Marshal(env.Payload)
		if mErr != nil {
			t.Fatalf("marshal payload: %v", mErr)
		}
		mustExecLiveSQL(ctx, t, db, "insert real tfstate resource fact", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, $4, fact_domain_family($4), $5, 'terraform_state', $6, $7, $7, $8, $9::jsonb)`,
			fmt.Sprintf("%s-serial-%d", env.FactID, serial), stScope.ScopeID, stGen.GenerationID,
			env.FactKind, env.StableFactKey, env.SourceRef.SourceRecordID, now, tombstone, string(rawPayload))
	}
}

func TestECSTfstateStoreLiveRealParseAndSupersededGenerations(t *testing.T) {
	ctx, db := openAWSCloudProofDB(t)
	now := time.Now().UTC()

	const (
		bucket     = "orders-tfstate"
		keyOwned   = "prod/orders.tfstate"
		keyAmbig   = "shared/ambig.tfstate"
		clusterARN = "arn:aws:ecs:us-east-1:123456789012:cluster/prod"
	)
	seedRepoWithS3Backend(ctx, t, db, "repo-orders", bucket, keyOwned, now)
	seedRepoWithS3Backend(ctx, t, db, "repo-shared-a", bucket, keyAmbig, now)
	seedRepoWithS3Backend(ctx, t, db, "repo-shared-b", bucket, keyAmbig, now)

	ownedScope, err := scope.NewTerraformStateSnapshotScope("", "s3", "s3://"+bucket+"/"+keyOwned, nil)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotScope(owned): %v", err)
	}
	ambigScope, err := scope.NewTerraformStateSnapshotScope("", "s3", "s3://"+bucket+"/"+keyAmbig, nil)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotScope(ambig): %v", err)
	}

	// Superseded serial 1 (stale service name + old ARN) MUST NOT be returned.
	insertTfstateGenerationFacts(ctx, t, db, ownedScope, 1, "lin-owned", "superseded",
		bucket, keyOwned, "orders-stale", clusterARN,
		"arn:aws:ecs:us-east-1:123456789012:service/prod/orders-stale", false, now.Add(-time.Hour))
	// Active serial 2 with real AWS provider v5 attributes.id ARN.
	wantARN := "arn:aws:ecs:us-east-1:123456789012:service/prod/orders"
	insertTfstateGenerationFacts(ctx, t, db, ownedScope, 2, "lin-owned", "active",
		bucket, keyOwned, "orders", clusterARN, wantARN, false, now)
	// Active tombstoned service MUST NOT be returned.
	insertTfstateGenerationFacts(ctx, t, db, ownedScope, 3, "lin-tomb", "superseded",
		bucket, keyOwned, "orders-tomb", clusterARN,
		"arn:aws:ecs:us-east-1:123456789012:service/prod/orders-tomb", true, now)
	// Ambiguous backend scope (two config repos own the same state locator).
	insertTfstateGenerationFacts(ctx, t, db, ambigScope, 1, "lin-ambig", "active",
		bucket, keyAmbig, "billing", clusterARN,
		"arn:aws:ecs:us-east-1:123456789012:service/prod/billing", false, now)

	store := awscloud.NewECSTfstateStore(postgres.SQLDB{DB: db}, 0)
	store.BackendResolver = tfstatebackend.NewResolver(clouddrift.TerraformDriftOverlay{
		DB: postgres.SQLDB{DB: db},
	})

	res, err := store.ListECSTfstateClaims(ctx, []string{"orders", "orders-stale", "orders-tomb", "billing"})
	if err != nil {
		t.Fatalf("ListECSTfstateClaims: %v", err)
	}
	if !res.Complete || len(res.Claims) != 2 {
		t.Fatalf("claims = %+v (complete=%v), want exactly 2 active non-tombstoned claims", res.Claims, res.Complete)
	}
	byName := map[string]cloudjoin.ECSTfstateClaim{}
	for _, c := range res.Claims {
		byName[c.Name] = c
	}
	ordersClaim, ok := byName["orders"]
	if !ok || ordersClaim.ServiceARN != wantARN || ordersClaim.RepoID != "repo-orders" || ordersClaim.RepoAmbiguous {
		t.Fatalf("ordersClaim = %+v, want ServiceARN=%s RepoID=repo-orders RepoAmbiguous=false", ordersClaim, wantARN)
	}
	billingClaim, ok := byName["billing"]
	if !ok || !billingClaim.RepoAmbiguous || billingClaim.RepoID != "" {
		t.Fatalf("billingClaim = %+v, want RepoAmbiguous=true RepoID=\"\"", billingClaim)
	}
}

const (
	scaledAWSAccountCount           = 64
	scaledAWSRegionCount            = 4
	scaledAWSServiceScopesPerRegion = 8
	scaledAWSTotalScopeCount        = scaledAWSAccountCount * scaledAWSRegionCount * scaledAWSServiceScopesPerRegion // 2,048 AWS scopes
	scaledAWSTargetScopeCount       = scaledAWSServiceScopesPerRegion                                                // 8 scopes in target (account, region)
	scaledAWSTargetCommittedCount   = 6
)

func seedScaledAWSAndTfstateCorpus(ctx context.Context, t *testing.T, db *sql.DB) ([]string, []string) {
	t.Helper()
	now := time.Now().UTC()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	// 500 decoy repo scopes.
	mustExecLiveSQL(ctx, t, tx, "seed decoy repo scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT 'repo:decoy-' || i, 'repository', 'git', 'decoy-' || i, 'git', 'decoy-' || i, $1, $1, 'active', 'gen-decoy-' || i, '{}'::jsonb
FROM generate_series(1, 500) AS g(i)`, now)
	mustExecLiveSQL(ctx, t, tx, "seed decoy repo gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
SELECT 'gen-decoy-' || i, 'repo:decoy-' || i, 'sync', $1, $1, $1, 'active', '{}'::jsonb
FROM generate_series(1, 500) AS g(i)`, now)
	mustExecLiveSQL(ctx, t, tx, "seed decoy repo facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'fact-decoy-' || i, 'repo:decoy-' || i, 'gen-decoy-' || i, 'file', fact_domain_family('file'), 'f-' || i, 'git', 'f-' || i, $1, $1, FALSE, '{"repo_id":"repo:decoy","relative_path":"main.tf"}'::jsonb
FROM generate_series(1, 500) AS g(i)`, now)

	// 2,048 multi-account, multi-region AWS scopes: 64 accounts x 4 regions x 8 service scopes.
	// Account 1 is target '123456789012'; region 1 is target 'us-east-1'.
	mustExecLiveSQL(ctx, t, tx, "seed aws scopes (2,048)", `
WITH grid AS (
    SELECT
        a,
        CASE WHEN a = 1 THEN '123456789012' ELSE '12345678' || lpad((9011 + a)::text, 4, '0') END AS account_id,
        r.region,
        s
    FROM generate_series(1, 64) AS a
    CROSS JOIN (VALUES ('us-east-1'), ('us-west-2'), ('eu-west-1'), ('ap-southeast-1')) AS r(region)
    CROSS JOIN generate_series(1, 8) AS s
)
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT
    'aws:' || account_id || ':' || region || ':svc' || s,
    'aws_account_region',
    'aws',
    account_id || ':' || region,
    'aws',
    'aws:' || account_id || ':' || region,
    $1, $1, 'active',
    'gen-aws-act-' || account_id || '-' || region || '-' || s,
    '{}'::jsonb
FROM grid`, now)
	mustExecLiveSQL(ctx, t, tx, "seed aws active gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
SELECT active_generation_id, scope_id, 'sync', $1, $1, $1, 'active', '{}'::jsonb
FROM ingestion_scopes
WHERE source_system = 'aws' AND active_generation_id IS NOT NULL`, now)
	mustExecLiveSQL(ctx, t, tx, "seed aws superseded gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
SELECT replace(active_generation_id, 'gen-aws-act-', 'gen-aws-sup-'), scope_id, 'sync', $1, $1, $1, 'superseded', '{}'::jsonb
FROM ingestion_scopes
WHERE source_system = 'aws' AND active_generation_id IS NOT NULL`, now)
	mustExecLiveSQL(ctx, t, tx, "seed aws committed phases", `
INSERT INTO graph_projection_phase_state (scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase, committed_at, updated_at)
SELECT
    scope_id,
    'aws_resource_materialization:' || scope_id,
    active_generation_id,
    active_generation_id,
    'cloud_resource_uid',
    'canonical_nodes_committed',
    $1, $1
FROM ingestion_scopes
WHERE source_system = 'aws'
  AND active_generation_id IS NOT NULL
  AND (
      NOT starts_with(scope_id, 'aws:123456789012:us-east-1:')
      OR split_part(scope_id, ':', 4) IN ('svc1', 'svc2', 'svc3', 'svc4', 'svc5', 'svc6')
  )
ON CONFLICT DO NOTHING`, now)
	// Seed 40 active aws_resource facts per target (123456789012, us-east-1) scope (320 rows)
	// plus 3 active aws_resource facts per sibling account/region scope (6,120 rows; 6,440 total)
	// including overlapping target keys in other accounts/regions so active_scopes filtering is non-vacuous.
	mustExecLiveSQL(ctx, t, tx, "seed aws target active facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT
    'fact-aws-' || s || '-' || r,
    'aws:123456789012:us-east-1:svc' || s,
    'gen-aws-act-123456789012-us-east-1-' || s,
    'aws_resource',
    fact_domain_family('aws_resource'),
    'aws:target:' || s || ':' || r,
    'aws',
    'aws:target:' || s || ':' || r,
    $1, $1, FALSE,
    jsonb_build_object(
        'account_id', '123456789012',
        'region', 'us-east-1',
        'resource_type', 'aws_kms_key',
        'resource_id', 'key-' || s || '-' || r,
        'arn', 'arn:aws:kms:us-east-1:123456789012:key/k-' || s || '-' || r,
        'correlation_anchors', CASE WHEN r = 1 THEN jsonb_build_array('subnet-' || s) ELSE '[]'::jsonb END
    )
FROM generate_series(1, 8) AS s, generate_series(1, 40) AS r`, now)
	mustExecLiveSQL(ctx, t, tx, "seed aws sibling active facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT
    'fact-aws-sib-' || sc.scope_id || '-' || r,
    sc.scope_id,
    sc.active_generation_id,
    'aws_resource',
    fact_domain_family('aws_resource'),
    'aws:sib:' || sc.scope_id || ':' || r,
    'aws',
    'aws:sib:' || sc.scope_id || ':' || r,
    $1, $1, FALSE,
    jsonb_build_object(
        'account_id', split_part(sc.scope_id, ':', 2),
        'region', split_part(sc.scope_id, ':', 3),
        'resource_type', 'aws_kms_key',
        'resource_id', CASE WHEN r = 1 AND (hashtext(sc.scope_id) & 31) = 0 THEN 'key-5-10' ELSE 'sib-key-' || sc.scope_id || '-' || r END,
        'arn', 'arn:aws:kms:' || split_part(sc.scope_id, ':', 3) || ':' || split_part(sc.scope_id, ':', 2) || ':key/sib-' || r,
        'correlation_anchors', CASE WHEN r = 2 AND (hashtext(sc.scope_id) & 31) = 0 THEN jsonb_build_array('subnet-5') ELSE '[]'::jsonb END
    )
FROM ingestion_scopes AS sc
CROSS JOIN generate_series(1, 3) AS r
WHERE sc.source_system = 'aws'
  AND NOT starts_with(sc.scope_id, 'aws:123456789012:us-east-1:')`, now)
	mustExecLiveSQL(ctx, t, tx, "seed aws superseded facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT
    'fact-aws-sup-' || s || '-' || r,
    'aws:123456789012:us-east-1:svc' || s,
    'gen-aws-sup-123456789012-us-east-1-' || s,
    'aws_resource',
    fact_domain_family('aws_resource'),
    'aws-sup:' || s || ':' || r,
    'aws',
    'aws-sup:' || s || ':' || r,
    $1, $1, FALSE,
    jsonb_build_object('account_id', '123456789012', 'region', 'us-east-1', 'resource_type', 'aws_kms_key', 'resource_id', 'key-sup-' || s || '-' || r, 'arn', 'arn:aws:kms:us-east-1:123456789012:key/k-sup-' || s || '-' || r)
FROM generate_series(1, 8) AS s, generate_series(1, 10) AS r`, now)

	// 128 state_snapshot scopes x 25 terraform_state_resource rows (3,200 active + 128 superseded ECS rows).
	mustExecLiveSQL(ctx, t, tx, "seed tf scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT 'state_snapshot:s3:scaled-' || s, 'state_snapshot', 'terraform_state', 's3://b/scaled-' || s, 'terraform_state', 'terraform_state:s3:scaled-' || s, $1, $1, 'active', 'gen-tf-act-' || s, '{}'::jsonb
FROM generate_series(1, 128) AS s`, now)
	mustExecLiveSQL(ctx, t, tx, "seed tf active gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
SELECT 'gen-tf-act-' || s, 'state_snapshot:s3:scaled-' || s, 'snapshot', $1, $1, $1, 'active', '{}'::jsonb
FROM generate_series(1, 128) AS s`, now)
	mustExecLiveSQL(ctx, t, tx, "seed tf superseded gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
SELECT 'gen-tf-sup-' || s, 'state_snapshot:s3:scaled-' || s, 'snapshot', $1, $1, $1, 'superseded', '{}'::jsonb
FROM generate_series(1, 128) AS s`, now)
	mustExecLiveSQL(ctx, t, tx, "seed tf active facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT
    'fact-tf-act-' || s || '-' || r,
    'state_snapshot:s3:scaled-' || s,
    'gen-tf-act-' || s,
    'terraform_state_resource',
    fact_domain_family('terraform_state_resource'),
    'tf:' || s || ':' || r,
    'terraform_state',
    'tf:' || s || ':' || r,
    $1, $1, FALSE,
    CASE WHEN r = 1 THEN
        jsonb_build_object(
            'address', 'aws_ecs_service.svc_' || s,
            'mode', 'managed',
            'type', 'aws_ecs_service',
            'name', 'svc_' || s,
            'provider', 'provider["registry.terraform.io/hashicorp/aws"]',
            'attributes', jsonb_build_object(
                'id', 'arn:aws:ecs:us-east-1:123456789012:service/prod/orders-' || s,
                'name', 'orders-' || s,
                'cluster', 'arn:aws:ecs:us-east-1:123456789012:cluster/prod'
            )
        )
    ELSE
        jsonb_build_object(
            'address', 'aws_s3_bucket.b_' || s || '_' || r,
            'mode', 'managed',
            'type', 'aws_s3_bucket',
            'name', 'b_' || s || '_' || r,
            'provider', 'provider["registry.terraform.io/hashicorp/aws"]',
            'attributes', jsonb_build_object('id', 'b-' || s || '-' || r, 'bucket', 'b-' || s || '-' || r)
        )
    END
FROM generate_series(1, 128) AS s, generate_series(1, 25) AS r`, now)
	mustExecLiveSQL(ctx, t, tx, "seed tf superseded ecs facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT
    'fact-tf-sup-' || s,
    'state_snapshot:s3:scaled-' || s,
    'gen-tf-sup-' || s,
    'terraform_state_resource',
    fact_domain_family('terraform_state_resource'),
    'tf-sup:' || s,
    'terraform_state',
    'tf-sup:' || s,
    $1, $1, FALSE,
    jsonb_build_object(
        'address', 'aws_ecs_service.svc_' || s,
        'mode', 'managed',
        'type', 'aws_ecs_service',
        'name', 'svc_' || s,
        'provider', 'provider["registry.terraform.io/hashicorp/aws"]',
        'attributes', jsonb_build_object('id', 'arn:aws:ecs:us-east-1:123456789012:service/prod/orders-' || s, 'name', 'orders-' || s, 'cluster', 'arn:aws:ecs:us-east-1:123456789012:cluster/old')
    )
FROM generate_series(1, 128) AS s`, now)

	// Shared-name fan-out corpus: 64 state_snapshot scopes all deploying service
	// name "api", each with 4 retained superseded generations inserted before
	// 1 active generation per scope (320 "api" rows total: 64 active + 256 superseded),
	// so capped lookups must skip interleaved superseded generations in index order.
	mustExecLiveSQL(ctx, t, tx, "seed shared-name tf scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT 'state_snapshot:s3:shared-' || s, 'state_snapshot', 'terraform_state', 's3://b/shared-' || s, 'terraform_state', 'terraform_state:s3:shared-' || s, $1, $1, 'active', 'gen-tf-shared-' || s || '-5', '{}'::jsonb
FROM generate_series(1, 64) AS s`, now)
	mustExecLiveSQL(ctx, t, tx, "seed shared-name tf gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
SELECT
    'gen-tf-shared-' || s || '-' || g,
    'state_snapshot:s3:shared-' || s,
    'snapshot',
    $1, $1, $1,
    CASE WHEN g = 5 THEN 'active' ELSE 'superseded' END,
    '{}'::jsonb
FROM generate_series(1, 64) AS s, generate_series(1, 5) AS g`, now)
	mustExecLiveSQL(ctx, t, tx, "seed shared-name tf ecs facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT
    'fact-tf-shared-' || s || '-' || g,
    'state_snapshot:s3:shared-' || s,
    'gen-tf-shared-' || s || '-' || g,
    'terraform_state_resource',
    fact_domain_family('terraform_state_resource'),
    'tf-shared:' || s || ':' || g,
    'terraform_state',
    'tf-shared:' || s || ':' || g,
    $1, $1, FALSE,
    jsonb_build_object(
        'address', 'aws_ecs_service.api',
        'mode', 'managed',
        'type', 'aws_ecs_service',
        'name', 'api',
        'provider', 'provider["registry.terraform.io/hashicorp/aws"]',
        'attributes', CASE WHEN g = 5 THEN
            jsonb_build_object(
                'id', 'arn:aws:ecs:us-east-1:123456789012:service/shared-' || s || '/api',
                'name', 'api',
                'cluster', 'arn:aws:ecs:us-east-1:123456789012:cluster/shared-' || s
            )
        ELSE
            jsonb_build_object(
                'id', 'arn:aws:ecs:us-east-1:123456789012:service/shared-sup-' || s || '-' || g || '/api',
                'name', 'api',
                'cluster', 'arn:aws:ecs:us-east-1:123456789012:cluster/shared-sup-' || s || '-' || g
            )
        END
    )
FROM generate_series(1, 64) AS s, generate_series(1, 5) AS g
ORDER BY s, g`, now)

	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit scaled fixture: %v", err)
	}
	mustExecLiveSQL(ctx, t, db, "ANALYZE scaled corpus", `ANALYZE`)

	scopeIDs := make([]string, scaledAWSTargetCommittedCount)
	genIDs := make([]string, scaledAWSTargetCommittedCount)
	for i := range scopeIDs {
		scopeIDs[i] = fmt.Sprintf("aws:123456789012:us-east-1:svc%d", i+1)
		genIDs[i] = fmt.Sprintf("gen-aws-act-123456789012-us-east-1-%d", i+1)
	}
	return scopeIDs, genIDs
}

type explainQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func runExplainLines(ctx context.Context, t *testing.T, q explainQueryer, label, stmtPrefix, query string, args ...any) string {
	t.Helper()
	rows, err := q.QueryContext(ctx, stmtPrefix+query, args...)
	if err != nil {
		t.Fatalf("%s explain: %v", label, err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var line string
		if sErr := rows.Scan(&line); sErr != nil {
			t.Fatalf("%s scan explain: %v", label, sErr)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("%s rows.Err: %v", label, err)
	}
	joined := strings.Join(lines, "\n")
	t.Logf("=== %s ===\n%s", label, joined)
	return joined
}

func percentileDuration(samples []time.Duration, pct int) time.Duration {
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	idx := (len(sorted)*pct+99)/100 - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

var (
	explainRootBuffersPattern = regexp.MustCompile(`(?m)^ {8}Buffers: shared ([^\n]+)`)
	explainHitPattern         = regexp.MustCompile(`hit=(\d+)`)
	explainReadPattern        = regexp.MustCompile(`read=(\d+)`)
	explainExecTimePattern    = regexp.MustCompile(`Execution Time:\s+([0-9.]+)\s+ms`)
)

// explainActualRowsPattern extracts the actual per-loop row count from one
// EXPLAIN (ANALYZE) plan line, anchored on the trailing loops= so the cost
// estimate's rows= earlier on the line never matches.
var explainActualRowsPattern = regexp.MustCompile(`rows=([0-9]+(?:\.[0-9]+)?) loops=`)

// explainScansFactRows reports whether any plan line matching needle is a
// sequential scan that violates its rule. A leaf-specific needle
// ("Seq Scan on fact_records_<family>") bans the owning leaf outright:
// any executed scan of it is a plan regression, because the leaf holding
// the answer must be index-served. Broad needles ("Seq Scan",
// "Seq Scan on fact_records") apply the sibling rule to fact_records
// lines — only a scan returning a row or more per loop counts, since
// zero-row probes of leaves the query cannot prune (including small
// populated siblings) are expected — and ban every other sequential
// scan outright: unpartitioned tables are never exempt by row count.
// Non-scan needles match any containing line.
func explainScansFactRows(explain, needle string) bool {
	leafSpecific := needle != "Seq Scan on fact_records" && strings.HasPrefix(needle, "Seq Scan on fact_records")
	for line := range strings.Lines(explain) {
		if !strings.Contains(line, needle) {
			continue
		}
		if !strings.Contains(line, "Seq Scan") {
			return true
		}
		if strings.Contains(line, "never executed") {
			continue
		}
		if !strings.Contains(line, "fact_records") {
			return true
		}
		if leafSpecific {
			return true
		}
		match := explainActualRowsPattern.FindStringSubmatch(line)
		if len(match) != 2 {
			return true
		}
		rows, err := strconv.ParseFloat(match[1], 64)
		if err != nil || rows > 0 {
			return true
		}
	}
	return false
}

// globalIndexChildStems maps each parent-attached fact_records global to
// the name stem its auto children share. PostgreSQL derives child names
// from the leaf plus index columns at the 63-byte cap, so the parent name
// never renders in a plan. All three globals lead with (scope_id,
// generation_id) and the planner legitimately picks any of them per leaf,
// so every global accepts the shared stem.
var globalIndexChildStems = map[string]string{
	"fact_records_scope_generation_idx":        "_scope_id_generation_id_",
	"fact_records_scope_generation_keyset_idx": "_scope_id_generation_id_",
	"fact_records_collector_status_active_idx": "_scope_id_generation_id_",
}

// explainUsesRequiredIndex reports whether the plan uses requiredIndex,
// accepting any auto child of a parent-attached global post-cutover.
func explainUsesRequiredIndex(explain, requiredIndex string) bool {
	if strings.Contains(explain, requiredIndex) {
		return true
	}
	stem, ok := globalIndexChildStems[requiredIndex]
	return ok && strings.Contains(explain, stem)
}

// explainJSONUsesRequiredIndex is explainUsesRequiredIndex over the index
// names a FORMAT JSON plan walk collected.
func explainJSONUsesRequiredIndex(used map[string]struct{}, requiredIndex string) bool {
	if _, ok := used[requiredIndex]; ok {
		return true
	}
	stem, ok := globalIndexChildStems[requiredIndex]
	if !ok {
		return false
	}
	for name := range used {
		if strings.Contains(name, stem) {
			return true
		}
	}
	return false
}

func assertExplainBudgets(t *testing.T, label, explain, requiredIndex string, forbidden []string, maxSharedBuffers int) {
	t.Helper()
	if requiredIndex != "" && !explainUsesRequiredIndex(explain, requiredIndex) {
		t.Errorf("%s did not use expected index %q:\n%s", label, requiredIndex, explain)
	}
	for _, bad := range forbidden {
		// Leaf-specific needles ban the owning leaf outright; broad
		// needles excuse only zero-row sibling probes while banning
		// every unpartitioned-table scan regardless of row count.
		if strings.Contains(bad, "Seq Scan") {
			if explainScansFactRows(explain, bad) {
				t.Errorf("%s unexpectedly contained violating %q:\n%s", label, bad, explain)
			}
			continue
		}
		if strings.Contains(explain, bad) {
			t.Errorf("%s unexpectedly contained %q:\n%s", label, bad, explain)
		}
	}
	if strings.Contains(explain, "temp read=") || strings.Contains(explain, "temp written=") {
		t.Errorf("%s spilled to temp storage:\n%s", label, explain)
	}
	bufMatch := explainRootBuffersPattern.FindStringSubmatch(explain)
	if len(bufMatch) < 2 {
		// Fallback to first Buffers: shared line after root node.
		firstBuf := regexp.MustCompile(`Buffers: shared ([^\n]+)`).FindStringSubmatch(explain)
		if len(firstBuf) < 2 {
			t.Fatalf("%s missing root Buffers line:\n%s", label, explain)
		}
		bufMatch = firstBuf
	}
	totalBuffers := 0
	if m := explainHitPattern.FindStringSubmatch(bufMatch[1]); len(m) == 2 {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("%s parse hit buffers %q: %v", label, m[1], err)
		}
		totalBuffers += n
	}
	if m := explainReadPattern.FindStringSubmatch(bufMatch[1]); len(m) == 2 {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("%s parse read buffers %q: %v", label, m[1], err)
		}
		totalBuffers += n
	}
	if totalBuffers == 0 || totalBuffers > maxSharedBuffers {
		t.Errorf("%s shared buffers=%d (line %q), want in [1, %d]:\n%s", label, totalBuffers, bufMatch[1], maxSharedBuffers, explain)
	}
	execMatch := explainExecTimePattern.FindStringSubmatch(explain)
	if len(execMatch) != 2 {
		t.Fatalf("%s missing Execution Time:\n%s", label, explain)
	}
	t.Logf("%s summary: shared_buffers=%d execution_time_ms=%s", label, totalBuffers, execMatch[1])
}

func TestAWSCloudStoreLiveScaledExplainAndLatency(t *testing.T) {
	ctx, db := openAWSCloudProofDB(t, postgresproof.WithClientReceiveBuffer(2<<20))
	scopeIDs, genIDs := seedScaledAWSAndTfstateCorpus(ctx, t, db)

	var seededAWSScopes int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM ingestion_scopes WHERE source_system = 'aws'`).Scan(&seededAWSScopes); err != nil {
		t.Fatalf("count seeded aws scopes: %v", err)
	}
	if seededAWSScopes != scaledAWSTotalScopeCount {
		t.Fatalf("seeded aws scopes = %d, want %d", seededAWSScopes, scaledAWSTotalScopeCount)
	}

	candExplain := runExplainLines(ctx, t, db, "AFTER scaled candidateSiblingScopesQuery",
		"EXPLAIN (ANALYZE, BUFFERS) ", awscloud.CandidateSiblingScopesQuerySQL,
		"123456789012", "us-east-1", "aws:123456789012:us-east-1:caller")
	assertExplainBudgets(t, "custom candidateSiblingScopesQuery", candExplain,
		"ingestion_scopes_aws_account_region_idx",
		[]string{"Seq Scan on ingestion_scopes"},
		150)

	keys := []string{"arn:aws:kms:us-east-1:123456789012:key/k-1-1", "subnet-5", "key-5-10"}
	sibExplain := runExplainLines(ctx, t, db, "AFTER scaled batchedSiblingTargetFactsQuery",
		"EXPLAIN (ANALYZE, BUFFERS) ", awscloud.BatchedSiblingTargetFactsQuerySQL,
		array.StringArray(scopeIDs), array.StringArray(genIDs), "aws_resource", array.StringArray(keys))
	assertExplainBudgets(t, "custom batchedSiblingTargetFactsQuery", sibExplain,
		"fact_records_aws_resource_target_keys_v1_idx",
		[]string{"SubPlan", "Seq Scan on fact_records", "Seq Scan on fact_records_cloud_infra"},
		250)

	tfNames := []string{"orders-1", "orders-42", "orders-120"}
	tfExplain := runExplainLines(ctx, t, db, "AFTER scaled ecsTfstateLookupSQL",
		"EXPLAIN (ANALYZE, BUFFERS) ", awscloud.ECSTfstateLookupSQL,
		array.StringArray(tfNames), 5001)
	assertExplainBudgets(t, "custom ecsTfstateLookupSQL", tfExplain,
		"fact_records_terraform_state_ecs_service_name_idx",
		[]string{"Seq Scan", "SubPlan", "CTE Scan", "Seq Scan on fact_records_cloud_infra"},
		150)

	// Verify generic cached plans under force_generic_plan on a dedicated connection.
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("db.Conn: %v", err)
	}
	defer conn.Close()
	mustExecLiveSQL(ctx, t, conn, "force_generic_plan", `SET plan_cache_mode = force_generic_plan`)
	mustExecLiveSQL(ctx, t, conn, "prepare cand generic", `PREPARE p_cand (text, text, text) AS `+awscloud.CandidateSiblingScopesQuerySQL)
	genCandExplain := runExplainLines(ctx, t, conn, "AFTER generic candidateSiblingScopesQuery",
		"EXPLAIN (ANALYZE, BUFFERS) ",
		"EXECUTE p_cand('123456789012', 'us-east-1', 'aws:123456789012:us-east-1:caller')")
	assertExplainBudgets(t, "generic candidateSiblingScopesQuery", genCandExplain,
		"ingestion_scopes_aws_account_region_idx",
		[]string{"Seq Scan on ingestion_scopes"},
		150)

	scopeArrLiteral := "ARRAY['" + strings.Join(scopeIDs, "','") + "']::text[]"
	genArrLiteral := "ARRAY['" + strings.Join(genIDs, "','") + "']::text[]"
	mustExecLiveSQL(ctx, t, conn, "prepare sib generic", `PREPARE p_sib (text[], text[], text, text[]) AS `+awscloud.BatchedSiblingTargetFactsQuerySQL)
	genSibExplain := runExplainLines(ctx, t, conn, "AFTER generic batchedSiblingTargetFactsQuery",
		"EXPLAIN (ANALYZE, BUFFERS) ",
		"EXECUTE p_sib("+scopeArrLiteral+", "+genArrLiteral+", 'aws_resource', ARRAY['arn:aws:kms:us-east-1:123456789012:key/k-1-1','subnet-5','key-5-10']::text[])")
	assertExplainBudgets(t, "generic batchedSiblingTargetFactsQuery", genSibExplain,
		"fact_records_aws_resource_target_keys_v1_idx",
		[]string{"SubPlan", "Seq Scan on fact_records", "Seq Scan on fact_records_cloud_infra"},
		250)

	mustExecLiveSQL(ctx, t, conn, "prepare tf generic", `PREPARE p_tf (text[], integer) AS `+awscloud.ECSTfstateLookupSQL)
	genTFExplain := runExplainLines(ctx, t, conn, "AFTER generic ecsTfstateLookupSQL",
		"EXPLAIN (ANALYZE, BUFFERS) ",
		"EXECUTE p_tf(ARRAY['orders-1','orders-42','orders-120']::text[], 5001)")
	assertExplainBudgets(t, "generic ecsTfstateLookupSQL", genTFExplain,
		"fact_records_terraform_state_ecs_service_name_idx",
		[]string{"Seq Scan", "SubPlan", "CTE Scan", "Seq Scan on fact_records_cloud_infra"},
		150)

	// Measure warm p50/p95 across 25 calls through production stores.
	targetStore := awscloud.RelationshipTargetStore{DB: postgres.SQLDB{DB: db}}
	tfStore := awscloud.NewECSTfstateStore(postgres.SQLDB{DB: db}, 0)

	sibTimes := make([]time.Duration, 0, 25)
	tfTimes := make([]time.Duration, 0, 25)
	for i := 0; i < 25; i++ {
		start := time.Now()
		snap, sErr := targetStore.LoadSiblingTargets(ctx, cloudjoin.SiblingTargetRequest{
			AccountID: "123456789012", Region: "us-east-1", ExcludeScopeID: "aws:123456789012:us-east-1:caller", TargetKeys: keys,
		})
		if sErr != nil {
			t.Fatalf("LoadSiblingTargets iter %d: %v", i, sErr)
		}
		if len(snap.Scopes) != scaledAWSTargetScopeCount {
			t.Fatalf("snap.Scopes=%d, want %d", len(snap.Scopes), scaledAWSTargetScopeCount)
		}
		if len(snap.Resources) != 2 {
			t.Fatalf("snap.Resources matched %d scopes, want 2 (only target account/region committed scopes)", len(snap.Resources))
		}
		sibTimes = append(sibTimes, time.Since(start))

		tStart := time.Now()
		claims, tErr := tfStore.ListECSTfstateClaims(ctx, tfNames)
		if tErr != nil || !claims.Complete || len(claims.Claims) != 3 {
			t.Fatalf("ListECSTfstateClaims iter %d: err=%v complete=%v len=%d", i, tErr, claims.Complete, len(claims.Claims))
		}
		tfTimes = append(tfTimes, time.Since(tStart))
	}
	sibP50 := percentileDuration(sibTimes, 50)
	sibP95 := percentileDuration(sibTimes, 95)
	tfP50 := percentileDuration(tfTimes, 50)
	tfP95 := percentileDuration(tfTimes, 95)
	t.Logf("WARM LATENCY (25 runs, %d AWS scopes across %dx%dx%d / 6,440 active aws_resource + 3,200 tfstate): LoadSiblingTargets p50=%s p95=%s; ListECSTfstateClaims p50=%s p95=%s",
		seededAWSScopes, scaledAWSAccountCount, scaledAWSRegionCount, scaledAWSServiceScopesPerRegion,
		sibP50, sibP95, tfP50, tfP95)
	const maxWarmP95 = 50 * time.Millisecond
	if sibP95 >= maxWarmP95 {
		t.Errorf("LoadSiblingTargets p95=%s exceeded %s budget at %d AWS scopes", sibP95, maxWarmP95, seededAWSScopes)
	}
	if tfP95 >= maxWarmP95 {
		t.Errorf("ListECSTfstateClaims p95=%s exceeded %s budget", tfP95, maxWarmP95)
	}

	// Shared-name fan-out ("api" across 64 scopes x (1 active + 4 superseded) = 320 rows):
	// verify only active generations return, cap truncation fails closed cleanly,
	// custom and force_generic_plan stay anchored on fact_records_terraform_state_ecs_service_name_idx
	// with zero Seq Scan, zero SubPlan, zero CTE Scan, and warm p95 < 50ms.
	var sharedAPIRows int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM fact_records
WHERE fact_kind = 'terraform_state_resource'
  AND is_tombstone = FALSE
  AND payload->>'type' = 'aws_ecs_service'
  AND btrim(COALESCE(payload->'attributes'->>'name', '')) = 'api'`).Scan(&sharedAPIRows); err != nil {
		t.Fatalf("count shared api rows: %v", err)
	}
	if sharedAPIRows != 320 {
		t.Fatalf("seeded shared api rows = %d, want 320 (64 active + 256 superseded)", sharedAPIRows)
	}

	sharedAllRes, err := tfStore.ListECSTfstateClaims(ctx, []string{"api"})
	if err != nil {
		t.Fatalf("ListECSTfstateClaims(api, default cap): %v", err)
	}
	if !sharedAllRes.Complete || len(sharedAllRes.Claims) != 64 {
		t.Fatalf("shared api claims = %d (complete=%v), want 64 complete active claims", len(sharedAllRes.Claims), sharedAllRes.Complete)
	}
	seenScopes := make(map[string]struct{}, 64)
	for _, c := range sharedAllRes.Claims {
		if c.Name != "api" || !strings.HasPrefix(c.ScopeID, "state_snapshot:s3:shared-") {
			t.Fatalf("unexpected shared claim: %+v", c)
		}
		if strings.Contains(c.Cluster, "shared-sup-") || !strings.Contains(c.Cluster, ":cluster/shared-") {
			t.Fatalf("superseded generation leaked into active claims: %+v", c)
		}
		seenScopes[c.ScopeID] = struct{}{}
	}
	if len(seenScopes) != 64 {
		t.Fatalf("distinct active shared scopes = %d, want 64", len(seenScopes))
	}

	cappedStore := awscloud.NewECSTfstateStore(postgres.SQLDB{DB: db}, 16)
	cappedRes, err := cappedStore.ListECSTfstateClaims(ctx, []string{"api"})
	if err != nil {
		t.Fatalf("ListECSTfstateClaims(api, cap=16): %v", err)
	}
	if cappedRes.Complete || len(cappedRes.Claims) != 0 {
		t.Fatalf("expected Complete=false (truncated) and nil Claims when active rows (64) > cap (16), got complete=%v len=%d",
			cappedRes.Complete, len(cappedRes.Claims))
	}

	exactCapStore := awscloud.NewECSTfstateStore(postgres.SQLDB{DB: db}, 64)
	exactRes, err := exactCapStore.ListECSTfstateClaims(ctx, []string{"api"})
	if err != nil {
		t.Fatalf("ListECSTfstateClaims(api, cap=64): %v", err)
	}
	if !exactRes.Complete || len(exactRes.Claims) != 64 {
		t.Fatalf("exact cap=64 claims = %d (complete=%v), want 64 complete", len(exactRes.Claims), exactRes.Complete)
	}

	sharedExplain := runExplainLines(ctx, t, db, "AFTER shared-name fanout custom ecsTfstateLookupSQL (cap=5000)",
		"EXPLAIN (ANALYZE, BUFFERS) ", awscloud.ECSTfstateLookupSQL,
		array.StringArray([]string{"api"}), 5001)
	assertExplainBudgets(t, "custom shared-name ecsTfstateLookupSQL (cap=5000)", sharedExplain,
		"fact_records_terraform_state_ecs_service_name_idx",
		[]string{"Seq Scan", "SubPlan", "CTE Scan", "Seq Scan on fact_records_cloud_infra"},
		1300)

	sharedCappedExplain := runExplainLines(ctx, t, db, "AFTER shared-name fanout custom ecsTfstateLookupSQL (cap=16)",
		"EXPLAIN (ANALYZE, BUFFERS) ", awscloud.ECSTfstateLookupSQL,
		array.StringArray([]string{"api"}), 17)
	assertExplainBudgets(t, "custom shared-name ecsTfstateLookupSQL (cap=16)", sharedCappedExplain,
		"fact_records_terraform_state_ecs_service_name_idx",
		[]string{"Seq Scan", "SubPlan", "CTE Scan", "Seq Scan on fact_records_cloud_infra"},
		450)

	genSharedExplain := runExplainLines(ctx, t, conn, "AFTER shared-name fanout generic ecsTfstateLookupSQL (cap=5000)",
		"EXPLAIN (ANALYZE, BUFFERS) ",
		"EXECUTE p_tf(ARRAY['api']::text[], 5001)")
	assertExplainBudgets(t, "generic shared-name ecsTfstateLookupSQL (cap=5000)", genSharedExplain,
		"fact_records_terraform_state_ecs_service_name_idx",
		[]string{"Seq Scan", "SubPlan", "CTE Scan", "Seq Scan on fact_records_cloud_infra"},
		1300)

	genSharedCappedExplain := runExplainLines(ctx, t, conn, "AFTER shared-name fanout generic ecsTfstateLookupSQL (cap=16)",
		"EXPLAIN (ANALYZE, BUFFERS) ",
		"EXECUTE p_tf(ARRAY['api']::text[], 17)")
	assertExplainBudgets(t, "generic shared-name ecsTfstateLookupSQL (cap=16)", genSharedCappedExplain,
		"fact_records_terraform_state_ecs_service_name_idx",
		[]string{"Seq Scan", "SubPlan", "CTE Scan", "Seq Scan on fact_records_cloud_infra"},
		450)

	sharedAllTimes := make([]time.Duration, 0, 25)
	sharedCapTimes := make([]time.Duration, 0, 25)
	for i := 0; i < 25; i++ {
		sStart := time.Now()
		sRes, sErr := tfStore.ListECSTfstateClaims(ctx, []string{"api"})
		if sErr != nil || !sRes.Complete || len(sRes.Claims) != 64 {
			t.Fatalf("shared api iter %d: err=%v complete=%v len=%d", i, sErr, sRes.Complete, len(sRes.Claims))
		}
		sharedAllTimes = append(sharedAllTimes, time.Since(sStart))

		cStart := time.Now()
		cRes, cErr := cappedStore.ListECSTfstateClaims(ctx, []string{"api"})
		if cErr != nil || cRes.Complete || len(cRes.Claims) != 0 {
			t.Fatalf("shared api capped iter %d: err=%v complete=%v len=%d", i, cErr, cRes.Complete, len(cRes.Claims))
		}
		sharedCapTimes = append(sharedCapTimes, time.Since(cStart))
	}
	sharedAllP50 := percentileDuration(sharedAllTimes, 50)
	sharedAllP95 := percentileDuration(sharedAllTimes, 95)
	sharedCapP50 := percentileDuration(sharedCapTimes, 50)
	sharedCapP95 := percentileDuration(sharedCapTimes, 95)
	t.Logf("WARM SHARED-NAME FAN-OUT LATENCY (25 runs, 64 scopes x 5 gens = 320 'api' rows): full64 p50=%s p95=%s; capped16 p50=%s p95=%s",
		sharedAllP50, sharedAllP95, sharedCapP50, sharedCapP95)
	if sharedAllP95 >= maxWarmP95 {
		t.Errorf("shared-name full64 p95=%s exceeded %s budget", sharedAllP95, maxWarmP95)
	}
	if sharedCapP95 >= maxWarmP95 {
		t.Errorf("shared-name capped16 p95=%s exceeded %s budget", sharedCapP95, maxWarmP95)
	}

	runScaledGlobalExposureAndCloudflareProofs(ctx, t, db, conn)
}

func seedScaledGlobalExposureAndCloudflareCorpus(ctx context.Context, t *testing.T, db *sql.DB) ([]string, []string) {
	t.Helper()
	now := time.Now().UTC()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx global/cloudflare corpus: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Seed target account 123456789012 aws-global slices (cloudfront, wafv2, iam, pending)
	// plus 16 sibling decoy accounts' aws-global scopes so account isolation is non-vacuous.
	mustExecLiveSQL(ctx, t, tx, "seed aws-global scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT 'aws:123456789012:aws-global:' || slice, 'aws_account_region', 'aws', '123456789012:aws-global', 'aws', 'aws:123456789012:aws-global', $1::timestamptz, $1::timestamptz, 'active', 'gen-aws-global-act-' || slice, '{}'::jsonb
FROM unnest(ARRAY['cloudfront', 'wafv2', 'iam', 'pending']) AS slice
UNION ALL
SELECT 'aws:' || ('12345679' || lpad(a::text, 4, '0')) || ':aws-global:cloudfront', 'aws_account_region', 'aws', ('12345679' || lpad(a::text, 4, '0')) || ':aws-global', 'aws', 'aws:' || ('12345679' || lpad(a::text, 4, '0')) || ':aws-global', $1::timestamptz, $1::timestamptz, 'active', 'gen-aws-global-decoy-' || a, '{}'::jsonb
FROM generate_series(1, 16) AS a`, now)
	mustExecLiveSQL(ctx, t, tx, "seed aws-global active gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
SELECT active_generation_id, scope_id, 'sync', $1, $1, $1, 'active', '{}'::jsonb
FROM ingestion_scopes
WHERE source_system = 'aws' AND split_part(scope_id, ':', 3) = 'aws-global' AND active_generation_id IS NOT NULL`, now)
	mustExecLiveSQL(ctx, t, tx, "seed aws-global superseded gens", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
SELECT replace(active_generation_id, 'gen-aws-global-act-', 'gen-aws-global-sup-'), scope_id, 'sync', $1, $1, $1, 'superseded', '{}'::jsonb
FROM ingestion_scopes
WHERE source_system = 'aws' AND starts_with(scope_id, 'aws:123456789012:aws-global:')`, now)
	mustExecLiveSQL(ctx, t, tx, "seed aws-global committed phases", `
INSERT INTO graph_projection_phase_state (scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase, committed_at, updated_at)
SELECT scope_id, 'aws_resource_materialization:' || scope_id, active_generation_id, active_generation_id, 'cloud_resource_uid', 'canonical_nodes_committed', $1, $1
FROM ingestion_scopes
WHERE source_system = 'aws'
  AND split_part(scope_id, ':', 3) = 'aws-global'
  AND active_generation_id IS NOT NULL
  AND scope_id <> 'aws:123456789012:aws-global:pending'
ON CONFLICT DO NOTHING`, now)

	// 100% of DefaultGlobalExposureTargetLimit (2,000 exact target facts):
	// 800 active aws_cloudfront_distribution + 400 active cloudfront_distribution_uses_waf_web_acl
	// + 400 active aws_wafv2_web_acl + 400 active wafv2_web_acl_protects_resource = 2,000.
	mustExecLiveSQL(ctx, t, tx, "seed target aws-global CloudFront and WAFv2 facts (2,000)", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'fact-global-cf-' || i, 'aws:123456789012:aws-global:cloudfront', 'gen-aws-global-act-cloudfront', 'aws_resource', fact_domain_family('aws_resource'), 'cf:' || i, 'aws', 'cf:' || i, $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('account_id', '123456789012', 'region', 'aws-global', 'resource_type', 'aws_cloudfront_distribution', 'resource_id', 'arn:aws:cloudfront::123456789012:distribution/E' || i, 'arn', 'arn:aws:cloudfront::123456789012:distribution/E' || i)
FROM generate_series(1, 800) AS i
UNION ALL
SELECT 'fact-global-cfrel-' || i, 'aws:123456789012:aws-global:cloudfront', 'gen-aws-global-act-cloudfront', 'aws_relationship', fact_domain_family('aws_relationship'), 'cfrel:' || i, 'aws', 'cfrel:' || i, $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('account_id', '123456789012', 'region', 'aws-global', 'relationship_type', 'cloudfront_distribution_uses_waf_web_acl', 'source_resource_id', 'E' || i, 'target_resource_id', 'waf-' || i)
FROM generate_series(1, 400) AS i
UNION ALL
SELECT 'fact-global-waf-' || i, 'aws:123456789012:aws-global:wafv2', 'gen-aws-global-act-wafv2', 'aws_resource', fact_domain_family('aws_resource'), 'gwaf:' || i, 'aws', 'gwaf:' || i, $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('account_id', '123456789012', 'region', 'aws-global', 'resource_type', 'aws_wafv2_web_acl', 'resource_id', 'arn:aws:wafv2:us-east-1:123456789012:global/webacl/g-' || i, 'arn', 'arn:aws:wafv2:us-east-1:123456789012:global/webacl/g-' || i)
FROM generate_series(1, 400) AS i
UNION ALL
SELECT 'fact-global-wafrel-' || i, 'aws:123456789012:aws-global:wafv2', 'gen-aws-global-act-wafv2', 'aws_relationship', fact_domain_family('aws_relationship'), 'gwafrel:' || i, 'aws', 'gwafrel:' || i, $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('account_id', '123456789012', 'region', 'aws-global', 'relationship_type', 'wafv2_web_acl_protects_resource', 'source_resource_id', 'gwaf-' || i, 'target_resource_id', 'E' || i)
FROM generate_series(1, 400) AS i`, now)

	// Decoys that MUST NOT return: 2,000 non-target aws-global resources/relationships,
	// 10 tombstoned CloudFront rows, 20 superseded CloudFront rows, 10 uncommitted-scope rows,
	// and 80 other-account CloudFront rows (4,120 total aws-global facts).
	mustExecLiveSQL(ctx, t, tx, "seed aws-global decoy facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'fact-global-iam-decoy-' || i, 'aws:123456789012:aws-global:iam', 'gen-aws-global-act-iam', 'aws_resource', fact_domain_family('aws_resource'), 'iam-decoy:' || i, 'aws', 'iam-decoy:' || i, $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('account_id', '123456789012', 'region', 'aws-global', 'resource_type', 'aws_iam_role', 'resource_id', 'role-' || i, 'arn', 'arn:aws:iam::123456789012:role/r-' || i)
FROM generate_series(1, 1000) AS i
UNION ALL
SELECT 'fact-global-r53-decoy-' || i, 'aws:123456789012:aws-global:cloudfront', 'gen-aws-global-act-cloudfront', 'aws_resource', fact_domain_family('aws_resource'), 'r53-decoy:' || i, 'aws', 'r53-decoy:' || i, $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('account_id', '123456789012', 'region', 'aws-global', 'resource_type', 'aws_route53_record', 'resource_id', 'rec-' || i)
FROM generate_series(1, 500) AS i
UNION ALL
SELECT 'fact-global-rel-decoy-' || i, 'aws:123456789012:aws-global:cloudfront', 'gen-aws-global-act-cloudfront', 'aws_relationship', fact_domain_family('aws_relationship'), 'rel-decoy:' || i, 'aws', 'rel-decoy:' || i, $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('account_id', '123456789012', 'region', 'aws-global', 'relationship_type', 'USES_ROLE', 'source_resource_id', 's-' || i, 'target_resource_id', 't-' || i)
FROM generate_series(1, 500) AS i
UNION ALL
SELECT 'fact-global-tomb-' || i, 'aws:123456789012:aws-global:cloudfront', 'gen-aws-global-act-cloudfront', 'aws_resource', fact_domain_family('aws_resource'), 'cftomb:' || i, 'aws', 'cftomb:' || i, $1::timestamptz, $1::timestamptz, TRUE,
    jsonb_build_object('account_id', '123456789012', 'region', 'aws-global', 'resource_type', 'aws_cloudfront_distribution', 'resource_id', 'ETOMB' || i)
FROM generate_series(1, 10) AS i
UNION ALL
SELECT 'fact-global-sup-' || i, 'aws:123456789012:aws-global:cloudfront', 'gen-aws-global-sup-cloudfront', 'aws_resource', fact_domain_family('aws_resource'), 'cfsup:' || i, 'aws', 'cfsup:' || i, $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('account_id', '123456789012', 'region', 'aws-global', 'resource_type', 'aws_cloudfront_distribution', 'resource_id', 'ESUP' || i)
FROM generate_series(1, 20) AS i
UNION ALL
SELECT 'fact-global-pending-' || i, 'aws:123456789012:aws-global:pending', 'gen-aws-global-act-pending', 'aws_resource', fact_domain_family('aws_resource'), 'cfpend:' || i, 'aws', 'cfpend:' || i, $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('account_id', '123456789012', 'region', 'aws-global', 'resource_type', 'aws_cloudfront_distribution', 'resource_id', 'EPEND' || i)
FROM generate_series(1, 10) AS i
UNION ALL
SELECT 'fact-global-otheracct-' || a || '-' || i, 'aws:' || ('12345679' || lpad(a::text, 4, '0')) || ':aws-global:cloudfront', 'gen-aws-global-decoy-' || a, 'aws_resource', fact_domain_family('aws_resource'), 'cfother:' || a || ':' || i, 'aws', 'cfother:' || a || ':' || i, $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('account_id', '12345679' || lpad(a::text, 4, '0'), 'region', 'aws-global', 'resource_type', 'aws_cloudfront_distribution', 'resource_id', 'EOTHER' || a || '-' || i)
FROM generate_series(1, 16) AS a, generate_series(1, 5) AS i`, now)

	// 100% of DefaultCloudflareScopeLimit (100) x DefaultCloudflareWAFRulesetLimit (2,000):
	// 100 active Cloudflare scopes x 20 active cloudflare_waf_ruleset = 2,000 exact rows,
	// plus 4,000 cloudflare_dns_record rows, 200 tombstones, 400 superseded rows,
	// and 4 inactive/superseded decoy scopes (6,640 total Cloudflare facts across 104 scopes).
	mustExecLiveSQL(ctx, t, tx, "seed cloudflare scopes (100 active + 4 decoy)", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT 'cloudflare:cf-acct-' || lpad(s::text, 3, '0'), 'cloudflare_account', 'cloudflare', 'cf-acct-' || s, 'cloudflare', 'cloudflare:cf-acct-' || s, $1::timestamptz, $1::timestamptz, 'active', 'gen-cf-act-' || s, '{}'::jsonb
FROM generate_series(1, 100) AS s
UNION ALL
SELECT 'cloudflare:cf-null-' || s, 'cloudflare_account', 'cloudflare', 'cf-null-' || s, 'cloudflare', 'cloudflare:cf-null-' || s, $1::timestamptz, $1::timestamptz, 'active', NULL, '{}'::jsonb
FROM generate_series(1, 2) AS s
UNION ALL
SELECT 'cloudflare:cf-inact-' || s, 'cloudflare_account', 'cloudflare', 'cf-inact-' || s, 'cloudflare', 'cloudflare:cf-inact-' || s, $1::timestamptz, $1::timestamptz, 'active', 'gen-cf-inact-' || s, '{}'::jsonb
FROM generate_series(1, 2) AS s`, now)
	mustExecLiveSQL(ctx, t, tx, "seed cloudflare generations", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
SELECT 'gen-cf-act-' || s, 'cloudflare:cf-acct-' || lpad(s::text, 3, '0'), 'sync', $1::timestamptz, $1::timestamptz, $1::timestamptz, 'active', '{}'::jsonb
FROM generate_series(1, 100) AS s
UNION ALL
SELECT 'gen-cf-sup-' || s, 'cloudflare:cf-acct-' || lpad(s::text, 3, '0'), 'sync', $1::timestamptz, $1::timestamptz, $1::timestamptz, 'superseded', '{}'::jsonb
FROM generate_series(1, 100) AS s
UNION ALL
SELECT 'gen-cf-inact-' || s, 'cloudflare:cf-inact-' || s, 'sync', $1::timestamptz, $1::timestamptz, $1::timestamptz, 'superseded', '{}'::jsonb
FROM generate_series(1, 2) AS s`, now)
	mustExecLiveSQL(ctx, t, tx, "seed cloudflare active and decoy facts (2,000 WAF + 4,640 decoy)", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'fact-cf-waf-' || s || '-' || r, 'cloudflare:cf-acct-' || lpad(s::text, 3, '0'), 'gen-cf-act-' || s, 'cloudflare_waf_ruleset', fact_domain_family('cloudflare_waf_ruleset'), 'cfwaf:' || s || ':' || r, 'cloudflare', 'cfwaf:' || s || ':' || r, $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('account_id', 'cf-acct-' || s, 'ruleset_id', 'rs-' || s || '-' || r, 'name', 'Managed WAF ' || r, 'kind', 'zone', 'phase', 'http_request_firewall_managed', 'zone_name', 'z-' || s || '-' || r || '.example.com', 'enabled', TRUE, 'managed_ruleset_refs', jsonb_build_array('cf_managed'))
FROM generate_series(1, 100) AS s, generate_series(1, 20) AS r
UNION ALL
SELECT 'fact-cf-dns-' || s || '-' || r, 'cloudflare:cf-acct-' || lpad(s::text, 3, '0'), 'gen-cf-act-' || s, 'cloudflare_dns_record', fact_domain_family('cloudflare_dns_record'), 'cfdns:' || s || ':' || r, 'cloudflare', 'cfdns:' || s || ':' || r, $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('account_id', 'cf-acct-' || s, 'zone_id', 'z-' || s, 'record_id', 'rec-' || r, 'name', 'app-' || r || '.example.com', 'type', 'A')
FROM generate_series(1, 100) AS s, generate_series(1, 40) AS r
UNION ALL
SELECT 'fact-cf-tomb-' || s || '-' || r, 'cloudflare:cf-acct-' || lpad(s::text, 3, '0'), 'gen-cf-act-' || s, 'cloudflare_waf_ruleset', fact_domain_family('cloudflare_waf_ruleset'), 'cftomb:' || s || ':' || r, 'cloudflare', 'cftomb:' || s || ':' || r, $1::timestamptz, $1::timestamptz, TRUE,
    jsonb_build_object('account_id', 'cf-acct-' || s, 'ruleset_id', 'rs-tomb-' || r, 'zone_name', 'tomb.example.com')
FROM generate_series(1, 100) AS s, generate_series(1, 2) AS r
UNION ALL
SELECT 'fact-cf-sup-' || s || '-' || r, 'cloudflare:cf-acct-' || lpad(s::text, 3, '0'), 'gen-cf-sup-' || s, 'cloudflare_waf_ruleset', fact_domain_family('cloudflare_waf_ruleset'), 'cfsup:' || s || ':' || r, 'cloudflare', 'cfsup:' || s || ':' || r, $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('account_id', 'cf-acct-' || s, 'ruleset_id', 'rs-sup-' || r, 'zone_name', 'sup.example.com')
FROM generate_series(1, 100) AS s, generate_series(1, 4) AS r
UNION ALL
SELECT 'fact-cf-inact-' || s || '-' || r, 'cloudflare:cf-inact-' || s, 'gen-cf-inact-' || s, 'cloudflare_waf_ruleset', fact_domain_family('cloudflare_waf_ruleset'), 'cfinact:' || s || ':' || r, 'cloudflare', 'cfinact:' || s || ':' || r, $1::timestamptz, $1::timestamptz, FALSE,
    jsonb_build_object('account_id', 'cf-inact-' || s, 'ruleset_id', 'rs-inact-' || r, 'zone_name', 'inact.example.com')
FROM generate_series(1, 2) AS s, generate_series(1, 20) AS r`, now)

	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit global/cloudflare corpus: %v", err)
	}
	mustExecLiveSQL(ctx, t, db, "ANALYZE global/cloudflare corpus", `ANALYZE`)

	globalScopes := []string{
		"aws:123456789012:aws-global:cloudfront",
		"aws:123456789012:aws-global:wafv2",
		"aws:123456789012:aws-global:iam",
	}
	globalGens := []string{
		"gen-aws-global-act-cloudfront",
		"gen-aws-global-act-wafv2",
		"gen-aws-global-act-iam",
	}
	return globalScopes, globalGens
}

func runExplainJSON(
	ctx context.Context,
	t *testing.T,
	q explainQueryer,
	label, query string,
	requiredIndex string,
	forbiddenRelationsForSeqScan []string,
	maxSharedBuffers int,
	args ...any,
) {
	t.Helper()
	var raw []byte
	rows, err := q.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...)
	if err != nil {
		t.Fatalf("%s explain json: %v", label, err)
	}
	defer rows.Close()
	if !rows.Next() {
		t.Fatalf("%s explain json returned 0 rows", label)
	}
	if err := rows.Scan(&raw); err != nil {
		t.Fatalf("%s scan explain json: %v", label, err)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("%s explain json rows.Err: %v", label, err)
	}
	t.Logf("=== %s EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) ===\n%s", label, string(raw))

	var docs []struct {
		Plan            map[string]any `json:"Plan"`
		PlanningTimeMS  float64        `json:"Planning Time"`
		ExecutionTimeMS float64        `json:"Execution Time"`
	}
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("%s unmarshal explain json: %v (%d docs)", label, err, len(docs))
	}

	usedIndexes := make(map[string]struct{})
	seqScanRelations := make(map[string]int)
	seqScanMaxRows := make(map[string]float64)
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		nodeType, _ := node["Node Type"].(string)
		rel, _ := node["Relation Name"].(string)
		idx, _ := node["Index Name"].(string)
		if idx != "" {
			usedIndexes[idx] = struct{}{}
		}
		if nodeType == "Seq Scan" && rel != "" {
			rows, _ := node["Actual Rows"].(float64)
			seqScanRelations[rel]++
			if rows > seqScanMaxRows[rel] {
				seqScanMaxRows[rel] = rows
			}
		}
		if children, ok := node["Plans"].([]any); ok {
			for _, child := range children {
				if m, ok := child.(map[string]any); ok {
					walk(m)
				}
			}
		}
	}
	walk(docs[0].Plan)

	if requiredIndex != "" && !explainJSONUsesRequiredIndex(usedIndexes, requiredIndex) {
		t.Errorf("%s did not use required index %q; used=%v", label, requiredIndex, usedIndexes)
	}
	// An explicit leaf entry bans the owning leaf outright (any scan of
	// it is a plan regression); the "fact_records" entry covers every
	// other 522 leaf with the sibling rule (only a scan returning a row
	// or more counts: relation names render per leaf, never as the
	// parent); unpartitioned entries ban every scan outright.
	for _, rel := range forbiddenRelationsForSeqScan {
		count := seqScanRelations[rel]
		if rel == "fact_records" {
			count = 0
			for scanned := range seqScanRelations {
				if (scanned == "fact_records" || strings.HasPrefix(scanned, "fact_records_")) && seqScanMaxRows[scanned] > 0 {
					count++
				}
			}
		}
		if count > 0 {
			t.Errorf("%s unexpectedly performed %d Seq Scan(s) on %s", label, count, rel)
		}
	}
	tempRead, _ := docs[0].Plan["Temp Read Blocks"].(float64)
	tempWritten, _ := docs[0].Plan["Temp Written Blocks"].(float64)
	if tempRead > 0 || tempWritten > 0 {
		t.Errorf("%s spilled to temp storage: read=%.0f written=%.0f", label, tempRead, tempWritten)
	}
	hit, _ := docs[0].Plan["Shared Hit Blocks"].(float64)
	read, _ := docs[0].Plan["Shared Read Blocks"].(float64)
	totalBuffers := int(hit + read)
	if totalBuffers == 0 || totalBuffers > maxSharedBuffers {
		t.Errorf("%s shared buffers=%d, want in [1, %d]", label, totalBuffers, maxSharedBuffers)
	}
	const maxExplainExecutionMS = 50.0
	if docs[0].ExecutionTimeMS >= maxExplainExecutionMS {
		t.Errorf("%s SQL execution_ms=%.3f exceeded %.1fms budget", label, docs[0].ExecutionTimeMS, maxExplainExecutionMS)
	}
	t.Logf("%s summary: indexes=%v seq_scans=%v shared_buffers=%d planning_ms=%.3f execution_ms=%.3f",
		label, usedIndexes, seqScanRelations, totalBuffers, docs[0].PlanningTimeMS, docs[0].ExecutionTimeMS)
}

func runScaledGlobalExposureAndCloudflareProofs(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	conn *sql.Conn,
) {
	t.Helper()
	defer func() { _, _ = conn.ExecContext(context.Background(), `RESET plan_cache_mode`) }()
	globalScopes, globalGens := seedScaledGlobalExposureAndCloudflareCorpus(ctx, t, db)

	const (
		wantGlobalRows  = awscloud.DefaultGlobalExposureTargetLimit // 2,000
		wantCFScopes    = awscloud.DefaultCloudflareScopeLimit      // 100
		wantCFRulesets  = awscloud.DefaultCloudflareWAFRulesetLimit // 2,000
		cfRulesetsScope = 20
	)
	if wantCFScopes*cfRulesetsScope != wantCFRulesets {
		t.Fatalf("corpus math mismatch: %d * %d != %d", wantCFScopes, cfRulesetsScope, wantCFRulesets)
	}

	cfScopeIDs := make([]string, wantCFScopes)
	cfGenIDs := make([]string, wantCFScopes)
	for i := 0; i < wantCFScopes; i++ {
		cfScopeIDs[i] = fmt.Sprintf("cloudflare:cf-acct-%03d", i+1)
		cfGenIDs[i] = fmt.Sprintf("gen-cf-act-%d", i+1)
	}

	// Custom EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) plans at 100% of configured ceilings.
	runExplainJSON(ctx, t, db, "custom globalExposureTargetFactsQuery (2,000 rows)",
		awscloud.GlobalExposureTargetFactsQuerySQL,
		"fact_records_scope_generation_idx",
		[]string{"fact_records", "fact_records_cloud_infra"},
		1500,
		array.StringArray(globalScopes),
		array.StringArray(globalGens),
		"aws_resource",
		"aws_relationship",
		wantGlobalRows+1,
	)
	runExplainJSON(ctx, t, db, "custom activeCloudflareScopesQuery (100 scopes)",
		awscloud.ActiveCloudflareScopesQuerySQL,
		"ingestion_scopes_source_idx",
		[]string{"ingestion_scopes", "scope_generations"},
		250,
		wantCFScopes+1,
	)
	runExplainJSON(ctx, t, db, "custom cloudflareWAFRulesetsQuery (100 scopes x 20 = 2,000 rows)",
		awscloud.CloudflareWAFRulesetsQuerySQL,
		"fact_records_scope_generation_idx",
		[]string{"fact_records", "fact_records_cloud_infra"},
		3500,
		array.StringArray(cfScopeIDs),
		array.StringArray(cfGenIDs),
		"cloudflare_waf_ruleset",
		wantCFRulesets+1,
	)

	// Force generic plans for all three SQL statements to verify generic-plan index stability at 100% scale.
	mustExecLiveSQL(ctx, t, conn, "prepare global_exp generic",
		`PREPARE p_global_exp (text[], text[], text, text, integer) AS `+awscloud.GlobalExposureTargetFactsQuerySQL)
	globalScopeLiteral := "ARRAY['" + strings.Join(globalScopes, "','") + "']::text[]"
	globalGenLiteral := "ARRAY['" + strings.Join(globalGens, "','") + "']::text[]"
	runExplainJSON(ctx, t, conn, "generic globalExposureTargetFactsQuery (2,000 rows)",
		fmt.Sprintf("EXECUTE p_global_exp(%s, %s, 'aws_resource', 'aws_relationship', %d)", globalScopeLiteral, globalGenLiteral, wantGlobalRows+1),
		"fact_records_scope_generation_idx",
		[]string{"fact_records", "fact_records_cloud_infra"},
		1500,
	)

	mustExecLiveSQL(ctx, t, conn, "prepare cf_scopes generic",
		`PREPARE p_cf_scopes (integer) AS `+awscloud.ActiveCloudflareScopesQuerySQL)
	runExplainJSON(ctx, t, conn, "generic activeCloudflareScopesQuery (100 scopes)",
		fmt.Sprintf("EXECUTE p_cf_scopes(%d)", wantCFScopes+1),
		"ingestion_scopes_source_idx",
		[]string{"ingestion_scopes", "scope_generations"},
		250,
	)

	mustExecLiveSQL(ctx, t, conn, "prepare cf_waf generic",
		`PREPARE p_cf_waf (text[], text[], text, integer) AS `+awscloud.CloudflareWAFRulesetsQuerySQL)
	cfScopeLiteral := "ARRAY['" + strings.Join(cfScopeIDs, "','") + "']::text[]"
	cfGenLiteral := "ARRAY['" + strings.Join(cfGenIDs, "','") + "']::text[]"
	runExplainJSON(ctx, t, conn, "generic cloudflareWAFRulesetsQuery (2,000 rows)",
		fmt.Sprintf("EXECUTE p_cf_waf(%s, %s, 'cloudflare_waf_ruleset', %d)", cfScopeLiteral, cfGenLiteral, wantCFRulesets+1),
		"fact_records_scope_generation_idx",
		[]string{"fact_records", "fact_records_cloud_infra"},
		3500,
	)

	// Verify 100%-bound exact row counts (2,000 and 2,000) and zero leakage through production RelationshipTargetStore.
	uncachedStore := &awscloud.RelationshipTargetStore{DB: postgres.SQLDB{DB: db}, CloudflareWAFCacheTTL: -1}
	globalRes, err := uncachedStore.LoadGlobalExposureTargets(ctx, "123456789012", "aws:123456789012:us-east-1:elbv2")
	if err != nil {
		t.Fatalf("LoadGlobalExposureTargets: %v", err)
	}
	if globalRes.Truncated || len(globalRes.Envelopes) != wantGlobalRows {
		t.Fatalf("LoadGlobalExposureTargets got len=%d truncated=%v, want len=%d truncated=false", len(globalRes.Envelopes), globalRes.Truncated, wantGlobalRows)
	}
	for _, env := range globalRes.Envelopes {
		if env.IsTombstone || !strings.HasPrefix(env.ScopeID, "aws:123456789012:aws-global:") || strings.HasSuffix(env.ScopeID, ":pending") {
			t.Fatalf("unexpected global exposure envelope leaked: %+v", env)
		}
	}

	cfRes, err := uncachedStore.LoadCloudflareWAFRulesets(ctx)
	if err != nil {
		t.Fatalf("LoadCloudflareWAFRulesets: %v", err)
	}
	if cfRes.Truncated || len(cfRes.Envelopes) != wantCFRulesets {
		t.Fatalf("LoadCloudflareWAFRulesets got len=%d truncated=%v, want len=%d truncated=false", len(cfRes.Envelopes), cfRes.Truncated, wantCFRulesets)
	}
	for _, env := range cfRes.Envelopes {
		if env.IsTombstone || env.FactKind != "cloudflare_waf_ruleset" || !strings.HasPrefix(env.ScopeID, "cloudflare:cf-acct-") {
			t.Fatalf("unexpected cloudflare WAF envelope leaked: %+v", env)
		}
	}

	// Verify live truncation detection across all three bounds right below the 100% ceiling.
	cappedGlobal := &awscloud.RelationshipTargetStore{DB: postgres.SQLDB{DB: db}, GlobalExposureTargetLimit: 1999}
	cappedGlobalRes, err := cappedGlobal.LoadGlobalExposureTargets(ctx, "123456789012", "")
	if err != nil || !cappedGlobalRes.Truncated || len(cappedGlobalRes.Envelopes) != 1999 {
		t.Fatalf("capped LoadGlobalExposureTargets(limit=1999) err=%v truncated=%v len=%d, want truncated=true len=1999",
			err, cappedGlobalRes.Truncated, len(cappedGlobalRes.Envelopes))
	}

	cappedCFRuleset := &awscloud.RelationshipTargetStore{DB: postgres.SQLDB{DB: db}, CloudflareWAFRulesetLimit: 1999}
	cappedCFRulesetRes, err := cappedCFRuleset.LoadCloudflareWAFRulesets(ctx)
	if err != nil || !cappedCFRulesetRes.Truncated || len(cappedCFRulesetRes.Envelopes) != 1999 {
		t.Fatalf("capped LoadCloudflareWAFRulesets(ruleset=1999) err=%v truncated=%v len=%d, want truncated=true len=1999",
			err, cappedCFRulesetRes.Truncated, len(cappedCFRulesetRes.Envelopes))
	}

	cappedCFScope := &awscloud.RelationshipTargetStore{DB: postgres.SQLDB{DB: db}, CloudflareScopeLimit: 99}
	cappedCFScopeRes, err := cappedCFScope.LoadCloudflareWAFRulesets(ctx)
	if err != nil || !cappedCFScopeRes.Truncated || len(cappedCFScopeRes.Envelopes) != 99*cfRulesetsScope {
		t.Fatalf("capped LoadCloudflareWAFRulesets(scope=99) err=%v truncated=%v len=%d, want truncated=true len=%d",
			err, cappedCFScopeRes.Truncated, len(cappedCFScopeRes.Envelopes), 99*cfRulesetsScope)
	}

	// Measure uncached end-to-end latency across 25 runs at 100% of worst-case bounds (CloudflareWAFCacheTTL = -1).
	globalTimes := make([]time.Duration, 0, 25)
	cfUncachedTimes := make([]time.Duration, 0, 25)
	for i := 0; i < 25; i++ {
		gStart := time.Now()
		gRes, gErr := uncachedStore.LoadGlobalExposureTargets(ctx, "123456789012", "aws:123456789012:us-east-1:elbv2")
		if gErr != nil || gRes.Truncated || len(gRes.Envelopes) != wantGlobalRows {
			t.Fatalf("LoadGlobalExposureTargets iter %d: err=%v truncated=%v len=%d", i, gErr, gRes.Truncated, len(gRes.Envelopes))
		}
		globalTimes = append(globalTimes, time.Since(gStart))

		cStart := time.Now()
		cRes, cErr := uncachedStore.LoadCloudflareWAFRulesets(ctx)
		if cErr != nil || cRes.Truncated || len(cRes.Envelopes) != wantCFRulesets {
			t.Fatalf("LoadCloudflareWAFRulesets uncached iter %d: err=%v truncated=%v len=%d", i, cErr, cRes.Truncated, len(cRes.Envelopes))
		}
		cfUncachedTimes = append(cfUncachedTimes, time.Since(cStart))
	}
	// Measure cached-hit latency across 25 runs on default RelationshipTargetStore (30s TTL).
	cachedStore := &awscloud.RelationshipTargetStore{DB: postgres.SQLDB{DB: db}}
	warmRes, err := cachedStore.LoadCloudflareWAFRulesets(ctx)
	if err != nil || warmRes.Truncated || len(warmRes.Envelopes) != wantCFRulesets {
		t.Fatalf("LoadCloudflareWAFRulesets cache prime: err=%v truncated=%v len=%d", err, warmRes.Truncated, len(warmRes.Envelopes))
	}
	cfCachedTimes := make([]time.Duration, 0, 25)
	for i := 0; i < 25; i++ {
		cStart := time.Now()
		cRes, cErr := cachedStore.LoadCloudflareWAFRulesets(ctx)
		if cErr != nil || cRes.Truncated || len(cRes.Envelopes) != wantCFRulesets {
			t.Fatalf("LoadCloudflareWAFRulesets cached iter %d: err=%v truncated=%v len=%d", i, cErr, cRes.Truncated, len(cRes.Envelopes))
		}
		cfCachedTimes = append(cfCachedTimes, time.Since(cStart))
	}
	// Log every sample on pass and fail, then judge all three series in one
	// place (scaledLatencyViolations; limits per build tag in store_budget_*).
	series := latencySeries{Global: globalTimes, WAFUncached: cfUncachedTimes, WAFCached: cfCachedTimes}
	budgets := scaledLatencyBudgets()
	for _, line := range latencySampleLines(series) {
		t.Log(line)
	}
	t.Logf("100%%-BOUND GLOBAL/CLOUDFLARE LATENCY (25 runs, 2,000/4,120 aws-global facts + 100x20=2,000/6,640 cloudflare facts across 104 scopes): %s",
		latencySummary(series, budgets))
	for _, v := range scaledLatencyViolations(series, budgets) {
		t.Error(v)
	}
}

func TestAWSCloudStoreLiveConcurrentContentionAndReads(t *testing.T) {
	ctx, db := openAWSCloudProofDB(t)
	scopeIDs, _ := seedScaledAWSAndTfstateCorpus(ctx, t, db)
	_ = scopeIDs

	targetStore := awscloud.RelationshipTargetStore{DB: postgres.SQLDB{DB: db}}
	tfStore := awscloud.NewECSTfstateStore(postgres.SQLDB{DB: db}, 0)
	keys := []string{"arn:aws:kms:us-east-1:123456789012:key/k-1-1", "subnet-5", "key-5-10"}

	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for iter := 0; iter < 10; iter++ {
				snap, err := targetStore.LoadSiblingTargets(ctx, cloudjoin.SiblingTargetRequest{
					AccountID: "123456789012", Region: "us-east-1", ExcludeScopeID: fmt.Sprintf("aws:123456789012:us-east-1:caller-%d", worker), TargetKeys: keys,
				})
				if err != nil {
					errs <- fmt.Errorf("worker %d LoadSiblingTargets: %w", worker, err)
					return
				}
				if len(snap.Scopes) != scaledAWSTargetScopeCount {
					errs <- fmt.Errorf("worker %d scopes=%d want %d", worker, len(snap.Scopes), scaledAWSTargetScopeCount)
					return
				}
				claims, err := tfStore.ListECSTfstateClaims(ctx, []string{"orders-1", "orders-12"})
				if err != nil || !claims.Complete || len(claims.Claims) != 2 {
					errs <- fmt.Errorf("worker %d ListECSTfstateClaims: err=%v complete=%v len=%d", worker, err, claims.Complete, len(claims.Claims))
					return
				}
			}
		}(w)
	}

	// Concurrent writer rotating a tfstate generation cleanly inside a READ COMMITTED tx while 8 readers run.
	wg.Add(1)
	go func() {
		defer wg.Done()
		now := time.Now().UTC()
		for i := 0; i < 4; i++ {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				errs <- err
				return
			}
			newGen := fmt.Sprintf("gen-tf-rot-%d", i)
			if _, err := tx.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded' WHERE scope_id = 'state_snapshot:s3:scaled-1' AND status = 'active'`); err != nil {
				_ = tx.Rollback()
				errs <- err
				return
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload) VALUES ($1, 'state_snapshot:s3:scaled-1', 'snapshot', $2, $2, $2, 'active', '{}'::jsonb)`, newGen, now); err != nil {
				_ = tx.Rollback()
				errs <- err
				return
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload) VALUES ($1, 'state_snapshot:s3:scaled-1', $2, 'terraform_state_resource', fact_domain_family('terraform_state_resource'), 'tf-rot:1', 'terraform_state', 'tf-rot:1', $3, $3, FALSE, '{"address":"aws_ecs_service.svc_1","mode":"managed","type":"aws_ecs_service","name":"svc_1","attributes":{"id":"arn:aws:ecs:us-east-1:123456789012:service/prod/orders-1","name":"orders-1","cluster":"arn:aws:ecs:us-east-1:123456789012:cluster/prod"}}'::jsonb)`, fmt.Sprintf("fact-tf-rot-%d", i), newGen, now); err != nil {
				_ = tx.Rollback()
				errs <- err
				return
			}
			if _, err := tx.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = 'state_snapshot:s3:scaled-1'`, newGen); err != nil {
				_ = tx.Rollback()
				errs <- err
				return
			}
			if err := tx.Commit(); err != nil {
				errs <- err
				return
			}
		}
	}()

	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}
