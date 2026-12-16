// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"encoding/json"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestCloudResourceExtendedEnrichmentSummaryOriginAndEXPLAINLive(t *testing.T) {
	db, ctx := openCloudResourceDisposableQueryLiveDB(t)

	// Seed active ingestion scopes and generations: AWS cloud scopes, git repo scope, state snapshot scope.
	const (
		ec2Scope    = "aws:cloud:123456789012:us-east-1:ec2"
		s3Scope     = "aws:cloud:123456789012:us-east-1:s3"
		lambdaScope = "aws:cloud:123456789012:us-east-1:lambda"
		stateScope  = "state_snapshot:s3:d3d2f8be1a774b739c2b2c8dd5ebfb16a70d2c0b7a4b9272b85095d82bb3d8d1"
		gitScope    = querycontract.GitRepositoryScopePrefix + "repository:infra-prod"
	)
	for _, s := range []struct {
		id, kind, sys, key, coll, gen string
	}{
		{ec2Scope, "aws_cloud", "aws", "aws:123456789012", "aws", "gen-ec2"},
		{s3Scope, "aws_cloud", "aws", "aws:123456789012", "aws", "gen-s3"},
		{lambdaScope, "aws_cloud", "aws", "aws:123456789012", "aws", "gen-lambda"},
		{stateScope, "state_snapshot", "terraform_state", stateScope, "terraform_state", "gen-state"},
		{gitScope, "repository", "git", "repository:infra-prod", "git", "gen-git"},
	} {
		if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, $2, $3, $4, $5, $1, now(), now(), 'active', NULL)`, s.id, s.kind, s.sys, s.key, s.coll); err != nil {
			t.Fatalf("insert scope %s: %v", s.id, err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
VALUES ($1, $2, 'active', now(), now(), 'snapshot')`, s.gen, s.id); err != nil {
			t.Fatalf("insert generation %s: %v", s.gen, err)
		}
		if _, err := db.ExecContext(ctx, `
UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, s.gen, s.id); err != nil {
			t.Fatalf("activate scope %s: %v", s.id, err)
		}
	}

	const (
		uidEC2Overridden = "uid-live-01-ec2"
		uidS3StateOwned  = "uid-live-02-s3-owned"
		uidS3PureObs     = "uid-live-03-s3-pure"
		uidS3SecretOwned = "uid-live-04-s3-secret"
		uidLambdaShort   = "uid-live-05-lambda"

		arnEC2        = "arn:aws:ec2:us-east-1:123456789012:instance/i-live01"
		arnS3Owned    = "arn:aws:s3:::prod-assets-live"
		arnS3Pure     = "arn:aws:s3:::pure-observed-live"
		arnS3Secret   = "arn:aws:s3:::other-secret-live"
		arnLambda     = "arn:aws:lambda:us-east-1:123456789012:function:fn-short"
		backendBucket = "infra-prod-tfstate-bucket"
		backendKey    = "prod/terraform.tfstate"
	)

	insertOwner := func(uid, resType, origin, arn, srcFact string) {
		t.Helper()
		rowJSON, _ := json.Marshal(map[string]any{
			"uid":               uid,
			"resource_type":     resType,
			"collector_kind":    "aws",
			"region":            "us-east-1",
			"account_id":        "123456789012",
			"arn":               arn,
			"management_origin": origin,
			"source_fact_id":    srcFact,
		})
		if _, err := db.ExecContext(ctx, `
INSERT INTO graph_node_owner (uid, source_order_key, winning_row, updated_at)
VALUES ($1, 'order:' || $1, $2::jsonb, now())`, uid, string(rowJSON)); err != nil {
			t.Fatalf("insert owner %s: %v", uid, err)
		}
	}
	insertFact := func(id, scopeID, genID, kind, coll string, payload map[string]any) {
		t.Helper()
		b, _ := json.Marshal(payload)
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES ($1, $2, $3, $4, $1, '1.0.0', $5, 1, 'observed', $5, $1, now(), now(), false, $6::jsonb, fact_domain_family($4))`,
			id, scopeID, genID, kind, coll, string(b)); err != nil {
			t.Fatalf("insert fact %s: %v", id, err)
		}
	}

	// Owners + source aws_resource facts
	insertOwner(uidEC2Overridden, "aws_ec2_instance", "observed", arnEC2, "src-ec2")
	insertOwner(uidS3StateOwned, "aws_s3_bucket", "observed", arnS3Owned, "src-s3-owned")
	insertOwner(uidS3PureObs, "aws_s3_bucket", "observed", arnS3Pure, "src-s3-pure")
	insertOwner(uidS3SecretOwned, "aws_s3_bucket", "declared", arnS3Secret, "src-s3-secret")
	insertOwner(uidLambdaShort, "lambda.function", "observed", arnLambda, "src-lambda")

	insertFact("src-ec2", ec2Scope, "gen-ec2", "aws_resource", "aws", map[string]any{
		"resource_type": "aws_ec2_instance",
		"arn":           arnEC2,
		"attributes": map[string]any{
			"instance_type": "m6i.large",
			"vpc_id":        "vpc-live1",
			"user_data":     "secret-script",
		},
	})
	insertFact("src-s3-owned", s3Scope, "gen-s3", "aws_resource", "aws", map[string]any{"resource_type": "aws_s3_bucket", "arn": arnS3Owned})
	insertFact("src-s3-pure", s3Scope, "gen-s3", "aws_resource", "aws", map[string]any{"resource_type": "aws_s3_bucket", "arn": arnS3Pure})
	insertFact("src-s3-secret", s3Scope, "gen-s3", "aws_resource", "aws", map[string]any{"resource_type": "aws_s3_bucket", "arn": arnS3Secret})
	insertFact("src-lambda", lambdaScope, "gen-lambda", "aws_resource", "aws", map[string]any{
		"resource_type": "lambda.function",
		"arn":           arnLambda,
		"attributes": map[string]any{
			"runtime":     "python3.12",
			"environment": map[string]any{"SECRET": "must-drop"},
			"vpc_config":  map[string]any{"vpc_id": "vpc-lam"},
		},
	})

	// F3.1: override ec2-overridden from 'observed' -> 'applied' in reducer_cloud_resource_identity
	insertFact("id-ec2", ec2Scope, "gen-ec2", "reducer_cloud_resource_identity", "aws", map[string]any{
		"cloud_resource_uid": uidEC2Overridden,
		"provider":           "aws",
		"resource_type":      "aws_ec2_instance",
		"account_id":         "123456789012",
		"management_origin":  "applied",
	})
	// Drift finding for ec2-overridden linking state address and git-repository-scope:repository:infra-prod
	insertFact("drift-ec2", ec2Scope, "gen-ec2", "reducer_aws_cloud_runtime_drift_finding", "aws", map[string]any{
		"arn":                             arnEC2,
		"matched_terraform_state_address": "module.web.aws_instance.app",
		"evidence": []map[string]any{
			{"evidence_type": "terraform_config_resource", "scope_id": gitScope, "key": "arn", "value": arnEC2},
		},
	})
	// Drift finding for s3-secret linking repository:other-secret (must stay isolated for scoped non-repo token)
	insertFact("drift-s3-secret", s3Scope, "gen-s3", "reducer_aws_cloud_runtime_drift_finding", "aws", map[string]any{
		"arn":                             arnS3Secret,
		"matched_terraform_state_address": "aws_s3_bucket.secret",
		"evidence": []map[string]any{
			{"evidence_type": "terraform_config_resource", "scope_id": querycontract.GitRepositoryScopePrefix + "repository:other-secret", "key": "arn", "value": arnS3Secret},
		},
	})
	// Compute canonical ScopeLocatorHash identically to PostgresTerraformBackendQuery.
	backendBlock := map[string]any{
		"backend_kind":      "s3",
		"bucket":            backendBucket,
		"bucket_is_literal": true,
		"key":               backendKey,
		"key_is_literal":    true,
		"region":            "us-east-1",
		"region_is_literal": true,
	}
	evalRes := terraformstate.EvaluateBackendConfig("repository:infra-prod", terraformstate.BackendConfigContext{
		Backends: []map[string]any{backendBlock},
	})
	if len(evalRes.Candidates) != 1 {
		t.Fatalf("EvaluateBackendConfig candidates = %+v, want 1", evalRes.Candidates)
	}
	exactLoc := terraformstate.ScopeLocatorHash(evalRes.Candidates[0].State.BackendKind, evalRes.Candidates[0].State.Locator)
	insertFact("snap-state", stateScope, "gen-state", "terraform_state_snapshot", "terraform_state", map[string]any{
		"backend_kind":       "s3",
		"locator_hash":       exactLoc,
		"scope_locator_hash": exactLoc,
	})
	insertFact("tsr-s3-owned", stateScope, "gen-state", "terraform_state_resource", "terraform_state", map[string]any{
		"address":  "aws_s3_bucket.assets",
		"type":     "aws_s3_bucket",
		"provider": `provider["registry.terraform.io/hashicorp/aws"]`,
		"attributes": map[string]any{
			"arn": arnS3Owned,
		},
	})
	insertFact("git-file-backend", gitScope, "gen-git", "file", "git", map[string]any{
		"repo_id": "repository:infra-prod",
		"parsed_file_data": map[string]any{
			"terraform_backends": []map[string]any{backendBlock},
		},
	})

	// #12438: stamp the seeded owner rows and record the marker so every
	// summary assertion below reads the stamped query path.
	runCloudResourceStampBackfillForLiveTest(t, ctx, db)
	store := NewPostgresCloudResourceListStore(db)

	// 1. F3.1 + #12419: ?management_origin=observed must EXCLUDE uid-live-01-ec2 (overridden to applied)
	// and uid-live-02-s3-owned (upgraded to applied via active terraform_state_resource ARN match).
	observedRows, err := store.ListCloudResourceIdentities(ctx, CloudResourceListPageFilter{
		ManagementOrigin: "observed",
		Limit:            50,
		AllScopes:        true,
	})
	if err != nil {
		t.Fatalf("ListCloudResourceIdentities(observed): %v", err)
	}
	for _, r := range observedRows {
		if r.UID == uidEC2Overridden || r.UID == uidS3StateOwned {
			t.Fatalf("applied resource %q leaked into ?management_origin=observed results", r.UID)
		}
	}
	if len(observedRows) != 2 {
		t.Fatalf("observedRows = %+v, want 2 rows (s3-pure, lambda-short)", observedRows)
	}

	// 2. F3.1 + #12419: ?management_origin=applied must INCLUDE both uid-live-01-ec2 and uid-live-02-s3-owned.
	appliedRows, err := store.ListCloudResourceIdentities(ctx, CloudResourceListPageFilter{
		ManagementOrigin: "applied",
		Limit:            50,
		AllScopes:        true,
	})
	if err != nil {
		t.Fatalf("ListCloudResourceIdentities(applied): %v", err)
	}
	if len(appliedRows) != 2 || appliedRows[0].UID != uidEC2Overridden || appliedRows[1].UID != uidS3StateOwned {
		t.Fatalf("appliedRows = %+v, want [%s, %s]", appliedRows, uidEC2Overridden, uidS3StateOwned)
	}

	// 3. F3.1 + F4.2 + #12419: SummarizeCloudResources(group_by=management_origin) reflects identity + tfstate accurately.
	summaryOrigin, err := store.SummarizeCloudResources(ctx, CloudResourceSummaryFilter{
		GroupBy:   "management_origin",
		Limit:     10,
		AllScopes: true,
	})
	if err != nil {
		t.Fatalf("SummarizeCloudResources(management_origin): %v", err)
	}
	summaryMap := map[string]int64{}
	for _, g := range summaryOrigin.Groups {
		summaryMap[g.Key] = g.Count
	}
	if summaryMap["applied"] != 2 || summaryMap["observed"] != 2 || summaryMap["declared"] != 1 || summaryOrigin.Total != 5 {
		t.Fatalf("management_origin summary = %+v (total=%d), want applied=2 observed=2 declared=1 total=5", summaryMap, summaryOrigin.Total)
	}

	// 4. F3.2 + F5 + Migration 180 state ARN enrichment:
	enriched, err := store.EnrichCloudResources(ctx, []CloudResourceListIdentity{
		{UID: uidEC2Overridden, ResourceType: "aws_ec2_instance"},
		{UID: uidS3StateOwned, ResourceType: "aws_s3_bucket"},
		{UID: uidLambdaShort, ResourceType: "lambda.function"},
	}, true, nil, nil)
	if err != nil {
		t.Fatalf("EnrichCloudResources(all): %v", err)
	}
	ec2Enrich := enriched[uidEC2Overridden]
	if ec2Enrich.ManagementOrigin != "applied" || ec2Enrich.OwningRepoID != "repository:infra-prod" || ec2Enrich.TerraformStateAddress != "module.web.aws_instance.app" {
		t.Fatalf("ec2 enrichment = %+v, want applied/repository:infra-prod/module.web.aws_instance.app", ec2Enrich)
	}
	if ec2Enrich.Attributes["instance_type"] != "m6i.large" || ec2Enrich.Attributes["vpc_id"] != "vpc-live1" {
		t.Fatalf("ec2 attributes = %+v, want instance_type/vpc_id", ec2Enrich.Attributes)
	}
	if _, leaked := ec2Enrich.Attributes["user_data"]; leaked {
		t.Fatalf("user_data leaked into attributes: %+v", ec2Enrich.Attributes)
	}
	s3Enrich := enriched[uidS3StateOwned]
	if s3Enrich.ManagementOrigin != "applied" || s3Enrich.TerraformStateAddress != "aws_s3_bucket.assets" || s3Enrich.OwningRepoID != "repository:infra-prod" {
		t.Fatalf("s3 enrichment = %+v, want management_origin=applied, owning_repo_id=repository:infra-prod, terraform_state_address=aws_s3_bucket.assets", s3Enrich)
	}
	repoFiltered, err := store.ListCloudResourceIdentities(ctx, CloudResourceListPageFilter{
		OwningRepoID: "repository:infra-prod",
		Limit:        50,
		AllScopes:    true,
	})
	if err != nil {
		t.Fatalf("ListCloudResourceIdentities(owning_repo_id=repository:infra-prod): %v", err)
	}
	if len(repoFiltered) != 2 || repoFiltered[0].UID != uidEC2Overridden || repoFiltered[1].UID != uidS3StateOwned {
		t.Fatalf("repoFiltered = %+v, want [%s, %s]", repoFiltered, uidEC2Overridden, uidS3StateOwned)
	}
	lamEnrich := enriched[uidLambdaShort]
	if lamEnrich.Attributes["runtime"] != "python3.12" || lamEnrich.Attributes["vpc_id"] != "vpc-lam" {
		t.Fatalf("lambda.function attributes = %+v, want runtime+vpc_id", lamEnrich.Attributes)
	}
	if _, leaked := lamEnrich.Attributes["environment"]; leaked {
		t.Fatalf("lambda environment leaked: %+v", lamEnrich.Attributes)
	}

	// 5. F7: Scoped cloud-scope-only token omits OwningRepoID and rejects ?owning_repo_id=<other>
	scopedEnriched, err := store.EnrichCloudResources(ctx, []CloudResourceListIdentity{
		{UID: uidEC2Overridden, ResourceType: "aws_ec2_instance"},
	}, false, nil, []string{ec2Scope, stateScope})
	if err != nil {
		t.Fatalf("EnrichCloudResources(scoped cloud-only): %v", err)
	}
	if got := scopedEnriched[uidEC2Overridden].OwningRepoID; got != "" {
		t.Fatalf("scoped cloud-only token saw OwningRepoID %q, want empty", got)
	}
	probed, err := store.ListCloudResourceIdentities(ctx, CloudResourceListPageFilter{
		OwningRepoID:         "repository:other-secret",
		Limit:                50,
		AllScopes:            false,
		AllowedRepositoryIDs: []string{"repository:infra-prod"},
		AllowedScopeIDs:      []string{ec2Scope, s3Scope},
	})
	if err != nil {
		t.Fatalf("ListCloudResourceIdentities(ungranted owning_repo_id): %v", err)
	}
	if len(probed) != 0 {
		t.Fatalf("ungranted owning_repo_id probe returned %+v, want empty", probed)
	}

	// 6. F4 EXPLAIN (ANALYZE, BUFFERS) checks (seed 2,000 filler rows so planner uses indexes)
	if _, err := db.ExecContext(ctx, `
WITH filler AS (
  SELECT g AS i,
         'uid-filler-' || lpad(g::text, 5, '0') AS uid,
         'arn:aws:ec2:us-west-2:999999999999:instance/i-' || lpad(g::text, 5, '0') AS arn
  FROM generate_series(1, 2000) AS g
)
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload, domain_family
)
SELECT 'filler-src-' || i, $1, 'gen-ec2', 'aws_resource', 'filler-src-' || i, '1.0.0', 'aws', 1, 'observed', 'test', 'filler-' || i, now(), now(), false,
       jsonb_build_object('resource_type', 'aws_ec2_instance', 'arn', arn), fact_domain_family('aws_resource')
FROM filler
UNION ALL
SELECT 'filler-id-' || i, $1, 'gen-ec2', 'reducer_cloud_resource_identity', 'filler-id-' || i, '1.0.0', 'aws', 1, 'inferred', 'reducer', 'filler-' || i, now(), now(), false,
       jsonb_build_object('cloud_resource_uid', uid, 'management_origin', 'observed'), fact_domain_family('reducer_cloud_resource_identity')
FROM filler
UNION ALL
SELECT 'filler-tsr-' || i, $2, 'gen-state', 'terraform_state_resource', 'filler-tsr-' || i, '1.0.0', 'terraform_state', 1, 'observed', 'tfstate', 'filler-' || i, now(), now(), false,
       jsonb_build_object('address', 'aws_instance.filler[' || i || ']', 'attributes', jsonb_build_object('arn', arn)), fact_domain_family('terraform_state_resource')
FROM filler
UNION ALL
SELECT 'filler-dr-' || i, $1, 'gen-ec2', 'reducer_aws_cloud_runtime_drift_finding', 'filler-dr-' || i, '1.0.0', 'aws', 1, 'inferred', 'reducer', 'filler-' || i, now(), now(), false,
       jsonb_build_object('arn', arn, 'matched_terraform_state_address', 'aws_instance.filler[' || i || ']'), fact_domain_family('reducer_aws_cloud_runtime_drift_finding')
FROM filler`, ec2Scope, stateScope); err != nil {
		t.Fatalf("seed EXPLAIN filler fact_records: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO graph_node_owner (uid, source_order_key, winning_row, updated_at)
SELECT 'uid-filler-' || lpad(g::text, 5, '0'), 'order:filler:' || g,
       jsonb_build_object('uid', 'uid-filler-' || lpad(g::text, 5, '0'), 'resource_type', 'aws_ec2_instance', 'collector_kind', 'aws', 'region', 'us-west-2', 'account_id', '999999999999', 'management_origin', 'observed', 'source_fact_id', 'filler-src-' || g),
       now()
FROM generate_series(1, 2000) AS g`); err != nil {
		t.Fatalf("seed EXPLAIN filler owners: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE fact_records; ANALYZE graph_node_owner; ANALYZE ingestion_scopes; ANALYZE scope_generations;`); err != nil {
		t.Fatalf("analyze live tables: %v", err)
	}
	enrichSQL, enrichArgs := buildCloudResourceEnrichmentFactsQuery(
		[]string{uidEC2Overridden, uidS3StateOwned},
		[]string{"src-ec2", "src-s3-owned"},
		[]string{arnEC2, arnS3Owned},
		true, nil, nil,
	)
	assertLiveExplainBudget(
		t, ctx, db, "EnrichCloudResources", enrichSQL, enrichArgs,
		[]string{"fact_records_cloud_retract_admission_uid_idx", "fact_records_terraform_state_resource_arn_idx"},
		[]string{"fact_records"},
		500, 1000,
	)

	summarySQL, summaryArgs := buildCloudResourceSummaryQueryWithMatches(CloudResourceSummaryFilter{
		GroupBy:   "management_origin",
		Provider:  "aws",
		Limit:     10,
		AllScopes: true,
	}, cloudResourceFactMatches{})
	assertLiveExplainBudget(
		t, ctx, db, "SummarizeCloudResources", summarySQL, summaryArgs,
		nil, []string{"fact_records"},
		50000, 2000,
	)

	listMatches, err := store.loadCloudResourceRepoMatches(ctx, "repository:infra-prod", "aws", "", "", true, nil, nil)
	if err != nil {
		t.Fatalf("loadCloudResourceRepoMatches: %v", err)
	}
	listSQL, listArgs := buildCloudResourceIdentityListQueryWithMatches(CloudResourceListPageFilter{
		Provider:     "aws",
		OwningRepoID: "repository:infra-prod",
		Limit:        50,
		AllScopes:    true,
	}, listMatches)
	assertLiveExplainBudget(
		t, ctx, db, "ListCloudResourceIdentities(owning_repo_id)", listSQL, listArgs,
		nil, []string{"fact_records"},
		2000, 1000,
	)

	// 7. Rare-q (>= 3 chars) trigram GIN EXPLAIN + cross-field boundary + LIKE wildcard escaping + <3 char exactness.
	insertNamedOwner := func(uid, name, arn, srcFact string) {
		t.Helper()
		rowJSON, _ := json.Marshal(map[string]any{
			"uid": uid, "name": name, "resource_type": "aws_s3_bucket",
			"collector_kind": "aws", "region": "us-east-1", "account_id": "123456789012",
			"arn": arn, "management_origin": "observed", "source_fact_id": srcFact,
			// #12438: rows seeded after the stamp backfill carry the stamps a
			// current row builder would have written for the s3/gen-s3 fact.
			"scope_id": s3Scope, "generation_id": "gen-s3",
			"source_is_tombstone": false, "source_payload_appsync_key": false,
		})
		if _, err := db.ExecContext(ctx, `INSERT INTO graph_node_owner (uid, source_order_key, winning_row, updated_at) VALUES ($1, 'order:' || $1, $2::jsonb, now())`, uid, string(rowJSON)); err != nil {
			t.Fatalf("insert named owner %s: %v", uid, err)
		}
		insertFact(srcFact, s3Scope, "gen-s3", "aws_resource", "aws", map[string]any{"resource_type": "aws_s3_bucket", "arn": arn})
	}
	insertNamedOwner("beta-boundary-uid", "alpha", "arn:aws:s3:::boundary-live", "src-boundary")
	insertNamedOwner("uid-live-07-escaped", `100%_lit\val`, "arn:aws:s3:::escaped-live", "src-escaped")
	const uidARNOnly = "uid-live-08-plain"
	insertNamedOwner(uidARNOnly, "plain-bucket", "arn:aws:s3:::bucket-arnonly98765", "src-arnonly")
	if _, err := db.ExecContext(ctx, `VACUUM ANALYZE graph_node_owner`); err != nil {
		t.Fatalf("vacuum analyze graph_node_owner: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("re-analyze fact_records: %v", err)
	}

	// ARN-only rare query must match solely via winning_row->>'arn' in both list and summary.
	arnOnlyRows, err := store.ListCloudResourceIdentities(ctx, CloudResourceListPageFilter{Query: "arnonly98765", Limit: 50, AllScopes: true})
	if err != nil || len(arnOnlyRows) != 1 || arnOnlyRows[0].UID != uidARNOnly {
		t.Fatalf("ARN-only query 'arnonly98765' list = %+v, err=%v, want [%s]", arnOnlyRows, err, uidARNOnly)
	}
	arnOnlySummary, err := store.SummarizeCloudResources(ctx, CloudResourceSummaryFilter{GroupBy: "resource_type", Query: "arnonly98765", Limit: 10, AllScopes: true})
	if err != nil || arnOnlySummary.Total != 1 || len(arnOnlySummary.Groups) != 1 || arnOnlySummary.Groups[0].Key != "aws_s3_bucket" || arnOnlySummary.Groups[0].Count != 1 {
		t.Fatalf("ARN-only query 'arnonly98765' summary = %+v, err=%v, want total=1 [{aws_s3_bucket 1}]", arnOnlySummary, err)
	}

	// Cross-field "alpha beta" matches concatenation "alpha beta-boundary-uid" under LIKE,
	// so retained strpos must eliminate the false positive.
	boundaryRows, err := store.ListCloudResourceIdentities(ctx, CloudResourceListPageFilter{Query: "alpha beta", Limit: 50, AllScopes: true})
	if err != nil {
		t.Fatalf("ListCloudResourceIdentities(alpha beta): %v", err)
	}
	if len(boundaryRows) != 0 {
		t.Fatalf("cross-field boundary query returned %+v, want empty", boundaryRows)
	}
	// Store-level wildcard escaping and short-query safety: HTTP and MCP enforce
	// minLength: 3 for q so requests stay trigram-GIN indexed, while the store
	// method itself stays safe and exact for arbitrary strings.
	pctRows, err := store.ListCloudResourceIdentities(ctx, CloudResourceListPageFilter{Query: "%", Limit: 50, AllScopes: true})
	if err != nil || len(pctRows) != 1 || pctRows[0].UID != "uid-live-07-escaped" {
		t.Fatalf("literal %% query = %+v, err=%v, want [uid-live-07-escaped]", pctRows, err)
	}
	literalRows, err := store.ListCloudResourceIdentities(ctx, CloudResourceListPageFilter{Query: `100%_lit\val`, Limit: 50, AllScopes: true})
	if err != nil || len(literalRows) != 1 || literalRows[0].UID != "uid-live-07-escaped" {
		t.Fatalf("literal escaped query = %+v, err=%v, want [uid-live-07-escaped]", literalRows, err)
	}
	shortRows, err := store.ListCloudResourceIdentities(ctx, CloudResourceListPageFilter{Query: "fn", Limit: 50, AllScopes: true})
	if err != nil || len(shortRows) != 1 || shortRows[0].UID != uidLambdaShort {
		t.Fatalf("<3 char query 'fn' = %+v, err=%v, want [%s]", shortRows, err, uidLambdaShort)
	}

	rareListSQL, rareListArgs := buildCloudResourceIdentityListQueryWithMatches(CloudResourceListPageFilter{
		Query:     "fn-short",
		Limit:     50,
		AllScopes: true,
	}, cloudResourceFactMatches{})
	t.Run("rare-q list EXPLAIN", func(t *testing.T) {
		assertLiveExplainBudget(
			t, ctx, db, "ListCloudResourceIdentities(rare-q)", rareListSQL, rareListArgs,
			[]string{"graph_node_owner_cloud_resource_search_trgm_idx"},
			[]string{"graph_node_owner", "fact_records"},
			500, 500,
		)
	})
	rareSummarySQL, rareSummaryArgs := buildCloudResourceSummaryQueryWithMatches(CloudResourceSummaryFilter{
		GroupBy:   "resource_type",
		Query:     "fn-short",
		Limit:     10,
		AllScopes: true,
	}, cloudResourceFactMatches{})
	t.Run("rare-q summary EXPLAIN", func(t *testing.T) {
		assertLiveExplainBudget(
			t, ctx, db, "SummarizeCloudResources(rare-q)", rareSummarySQL, rareSummaryArgs,
			[]string{"graph_node_owner_cloud_resource_search_trgm_idx"},
			[]string{"graph_node_owner", "fact_records"},
			500, 500,
		)
	})
	owningRepoBatchSQL, owningRepoBatchArgs := buildCloudResourceOwningRepoSummaryBatchQuery(
		CloudResourceSummaryFilter{
			GroupBy:      "resource_type",
			Provider:     "aws",
			OwningRepoID: "repository:infra-prod",
			AllScopes:    true,
		},
		listMatches, "", "", cloudOriginOverrideBatchSize,
	)
	t.Run("owning_repo_id summary batch EXPLAIN", func(t *testing.T) {
		assertLiveExplainBudget(
			t, ctx, db, "SummarizeCloudResourcesOwningRepoBatch(owning_repo_id)", owningRepoBatchSQL, owningRepoBatchArgs,
			[]string{"graph_node_owner_cloud_resource_provider_page_idx"},
			[]string{"graph_node_owner", "fact_records"},
			500, 500,
		)
	})
	owningRepoRareQBatchSQL, owningRepoRareQBatchArgs := buildCloudResourceOwningRepoSummaryBatchQuery(
		CloudResourceSummaryFilter{
			GroupBy:      "resource_type",
			OwningRepoID: "repository:infra-prod",
			Query:        "fn-short",
			AllScopes:    true,
		},
		listMatches, "", "", cloudOriginOverrideBatchSize,
	)
	t.Run("owning_repo_id+rare-q summary batch EXPLAIN", func(t *testing.T) {
		assertLiveExplainBudget(
			t, ctx, db, "SummarizeCloudResourcesOwningRepoBatch(owning_repo_id+rare-q)", owningRepoRareQBatchSQL, owningRepoRareQBatchArgs,
			[]string{"graph_node_owner_cloud_resource_search_trgm_idx"},
			[]string{"graph_node_owner", "fact_records"},
			500, 500,
		)
	})

	// 8. Canonical owning_repo_id list/summary parity under conflicting identity vs drift/state/USES owners.
	const (
		uidOwnerConflict  = "uid-live-09-owner-conflict"
		uidUsesOnly       = "uid-live-10-uses-only"
		uidUsesOverridden = "uid-live-11-uses-overridden"

		arnOwnerConflict  = "arn:aws:s3:::owner-conflict-live"
		arnUsesOnly       = "arn:aws:ec2:us-east-1:123456789012:instance/i-uses-only-live"
		arnUsesOverridden = "arn:aws:ec2:us-east-1:123456789012:instance/i-uses-overridden-live"
	)
	// These rows land after the stamp backfill, so they carry the stamps a
	// current row builder writes for their winning facts (#12438).
	insertStampedOwner := func(uid, resType, arn, srcFact, scopeID, gen string) {
		t.Helper()
		rowJSON, _ := json.Marshal(map[string]any{
			"uid": uid, "resource_type": resType, "collector_kind": "aws",
			"region": "us-east-1", "account_id": "123456789012", "arn": arn,
			"management_origin": "observed", "source_fact_id": srcFact,
			"scope_id": scopeID, "generation_id": gen,
			"source_is_tombstone": false, "source_payload_appsync_key": false,
		})
		if _, err := db.ExecContext(ctx, `INSERT INTO graph_node_owner (uid, source_order_key, winning_row, updated_at) VALUES ($1, 'order:' || $1, $2::jsonb, now())`, uid, string(rowJSON)); err != nil {
			t.Fatalf("insert stamped owner %s: %v", uid, err)
		}
	}
	insertStampedOwner(uidOwnerConflict, "aws_s3_bucket", arnOwnerConflict, "src-owner-conflict", s3Scope, "gen-s3")
	insertStampedOwner(uidUsesOnly, "aws_ec2_instance", arnUsesOnly, "src-uses-only", ec2Scope, "gen-ec2")
	insertStampedOwner(uidUsesOverridden, "aws_ec2_instance", arnUsesOverridden, "src-uses-overridden", ec2Scope, "gen-ec2")
	insertFact("src-owner-conflict", s3Scope, "gen-s3", "aws_resource", "aws", map[string]any{"resource_type": "aws_s3_bucket", "arn": arnOwnerConflict})
	insertFact("src-uses-only", ec2Scope, "gen-ec2", "aws_resource", "aws", map[string]any{"resource_type": "aws_ec2_instance", "arn": arnUsesOnly})
	insertFact("src-uses-overridden", ec2Scope, "gen-ec2", "aws_resource", "aws", map[string]any{"resource_type": "aws_ec2_instance", "arn": arnUsesOverridden})

	// Canonical identity owner is repository:owner-a (with management_origin override to applied),
	// while drift and state facts attribute the same ARN to repository:drift-b.
	insertFact("id-owner-conflict", s3Scope, "gen-s3", "reducer_cloud_resource_identity", "aws", map[string]any{
		"cloud_resource_uid": uidOwnerConflict,
		"provider":           "aws",
		"resource_type":      "aws_s3_bucket",
		"account_id":         "123456789012",
		"management_origin":  "applied",
		"owning_repo_id":     "repository:owner-a",
	})
	insertFact("drift-owner-conflict", s3Scope, "gen-s3", "reducer_aws_cloud_runtime_drift_finding", "aws", map[string]any{
		"arn":                             arnOwnerConflict,
		"config_repo_id":                  "repository:drift-b",
		"matched_terraform_state_address": "aws_s3_bucket.conflict",
		"evidence": []map[string]any{
			{"evidence_type": "terraform_config_resource", "scope_id": querycontract.GitRepositoryScopePrefix + "repository:drift-b", "key": "arn", "value": arnOwnerConflict},
		},
	})
	insertFact("tsr-owner-conflict", stateScope, "gen-state", "terraform_state_resource", "terraform_state", map[string]any{
		"address":        "aws_s3_bucket.conflict",
		"type":           "aws_s3_bucket",
		"config_repo_id": "repository:drift-b",
		"attributes":     map[string]any{"arn": arnOwnerConflict},
	})
	// uidUsesOverridden has empty ledger owning_repo_id, identity owner repository:owner-a,
	// and is supplied in ExtraOwningRepoUIDs for repository:drift-b.
	insertFact("id-uses-overridden", ec2Scope, "gen-ec2", "reducer_cloud_resource_identity", "aws", map[string]any{
		"cloud_resource_uid": uidUsesOverridden,
		"provider":           "aws",
		"resource_type":      "aws_ec2_instance",
		"account_id":         "123456789012",
		"owning_repo_id":     "repository:owner-a",
	})

	filteredListCount := func(repoID, origin string, extraUIDs []string) int {
		t.Helper()
		ids, err := store.ListCloudResourceIdentities(ctx, CloudResourceListPageFilter{
			OwningRepoID:        repoID,
			ManagementOrigin:    origin,
			ExtraOwningRepoUIDs: extraUIDs,
			Limit:               50,
			AllScopes:           true,
		})
		if err != nil {
			t.Fatalf("ListCloudResourceIdentities(%s, %s): %v", repoID, origin, err)
		}
		if len(ids) == 0 {
			return 0
		}
		enr, err := store.EnrichCloudResources(ctx, ids, true, nil, nil)
		if err != nil {
			t.Fatalf("EnrichCloudResources(%s, %s): %v", repoID, origin, err)
		}
		extraSet := map[string]struct{}{}
		for _, u := range extraUIDs {
			extraSet[u] = struct{}{}
		}
		n := 0
		for _, id := range ids {
			owner := enr[id.UID].OwningRepoID
			if owner == "" {
				if _, ok := extraSet[id.UID]; ok {
					owner = repoID
				}
			}
			if owner == repoID {
				n++
			}
		}
		return n
	}

	// Without ExtraOwningRepoUIDs: drift/state on repository:drift-b loses to identity owner repository:owner-a -> BOTH 0.
	if gotList := filteredListCount("repository:drift-b", "", nil); gotList != 0 {
		t.Fatalf("filtered list(repository:drift-b, no extra) = %d, want 0", gotList)
	}
	driftBSummaryNoExtra, err := store.SummarizeCloudResources(ctx, CloudResourceSummaryFilter{
		GroupBy:      "resource_type",
		OwningRepoID: "repository:drift-b",
		Limit:        10,
		AllScopes:    true,
	})
	if err != nil || driftBSummaryNoExtra.Total != 0 || len(driftBSummaryNoExtra.Groups) != 0 {
		t.Fatalf("summary(repository:drift-b, no extra) = %+v, err=%v, want total=0", driftBSummaryNoExtra, err)
	}

	// With ExtraOwningRepoUIDs=[uidUsesOnly, uidUsesOverridden]: ONLY uidUsesOnly survives -> BOTH 1.
	extraB := []string{uidUsesOnly, uidUsesOverridden}
	if gotList := filteredListCount("repository:drift-b", "", extraB); gotList != 1 {
		t.Fatalf("filtered list(repository:drift-b, extra) = %d, want 1", gotList)
	}
	driftBSummaryExtra, err := store.SummarizeCloudResources(ctx, CloudResourceSummaryFilter{
		GroupBy:             "resource_type",
		OwningRepoID:        "repository:drift-b",
		ExtraOwningRepoUIDs: extraB,
		Limit:               10,
		AllScopes:           true,
	})
	if err != nil || driftBSummaryExtra.Total != 1 || len(driftBSummaryExtra.Groups) != 1 ||
		driftBSummaryExtra.Groups[0].Key != "aws_ec2_instance" || driftBSummaryExtra.Groups[0].Count != 1 {
		t.Fatalf("summary(repository:drift-b, extra) = %+v, err=%v, want total=1 [{aws_ec2_instance 1}]", driftBSummaryExtra, err)
	}

	// Canonical owner repository:owner-a sees BOTH uidOwnerConflict (applied) and uidUsesOverridden (observed) -> BOTH 2.
	if gotList := filteredListCount("repository:owner-a", "", nil); gotList != 2 {
		t.Fatalf("filtered list(repository:owner-a) = %d, want 2", gotList)
	}
	ownerASummary, err := store.SummarizeCloudResources(ctx, CloudResourceSummaryFilter{
		GroupBy:      "resource_type",
		OwningRepoID: "repository:owner-a",
		Limit:        10,
		AllScopes:    true,
	})
	if err != nil || ownerASummary.Total != 2 {
		t.Fatalf("summary(repository:owner-a) = %+v, err=%v, want total=2", ownerASummary, err)
	}
	ownerAOriginSummary, err := store.SummarizeCloudResources(ctx, CloudResourceSummaryFilter{
		GroupBy:      "management_origin",
		OwningRepoID: "repository:owner-a",
		Limit:        10,
		AllScopes:    true,
	})
	if err != nil || ownerAOriginSummary.Total != 2 {
		t.Fatalf("summary(repository:owner-a, group_by=management_origin) = %+v, err=%v, want total=2", ownerAOriginSummary, err)
	}
	ownerAOriginMap := map[string]int64{}
	for _, g := range ownerAOriginSummary.Groups {
		ownerAOriginMap[g.Key] = g.Count
	}
	if ownerAOriginMap["applied"] != 1 || ownerAOriginMap["observed"] != 1 {
		t.Fatalf("summary(repository:owner-a, management_origin) = %+v, want applied=1 observed=1", ownerAOriginMap)
	}
	if gotList := filteredListCount("repository:owner-a", "applied", nil); gotList != 1 {
		t.Fatalf("filtered list(repository:owner-a, applied) = %d, want 1", gotList)
	}
	ownerAApplied, err := store.SummarizeCloudResources(ctx, CloudResourceSummaryFilter{
		GroupBy:          "resource_type",
		OwningRepoID:     "repository:owner-a",
		ManagementOrigin: "applied",
		Limit:            10,
		AllScopes:        true,
	})
	if err != nil || ownerAApplied.Total != 1 || len(ownerAApplied.Groups) != 1 || ownerAApplied.Groups[0].Key != "aws_s3_bucket" {
		t.Fatalf("summary(repository:owner-a, applied) = %+v, err=%v, want total=1 [{aws_s3_bucket 1}]", ownerAApplied, err)
	}
}
