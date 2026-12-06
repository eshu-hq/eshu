// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestCloudInventoryAccountIDMatchesExactScopeIDLive is the #5238 live-shaped
// regression: it seeds canonical reducer_cloud_resource_identity rows the same
// shape a real bounded AWS S3 collector run produces (see the issue's live
// proof table -- one claimed account+region+service partition, admitted
// canonical CloudResource identities, no synthetic scope_id equal to the raw
// account number), then proves:
//
//  1. account_id and its corresponding exact canonical scope_id return the
//     identical row set when the account has exactly one active scope (the
//     issue's reproduction shape: "One scheduled S3 claim was allowed").
//  2. account_id also correctly unions rows across MULTIPLE scopes sharing one
//     account (the general AWS shape: one scope per account+region+service
//     partition), which an exact scope_id selector -- by design -- does not.
//  3. A different account's rows never leak into the first account's page.
//  4. limit is honored identically by both selectors (holding limit constant
//     so a truncated 50-row default page is never mistaken for "empty").
//
// No build tag: this test must compile and run (skipping cleanly without a
// DSN) in the default `go test ./...` lane CI actually runs, matching the
// sibling live-proof precedent in this package (e.g.
// runtime_filter_live_test.go). An earlier revision of
// this file carried `//go:build integration`, which no workflow, Makefile
// target, or script in this repo ever passes -- the test never ran anywhere.
func TestCloudInventoryAccountIDMatchesExactScopeIDLive(t *testing.T) {
	db, ctx, cancel := openCloudInventoryLiveDB(t)
	defer cancel()
	seedCloudInventoryAccountAliasLiveCorpus(t, ctx, db)
	cr := NewContentReader(db)

	const boundedLimit = 10

	// --- (1) single-scope account: account_id and exact scope_id agree exactly ---
	singleScopeAccount, err := cr.CloudInventoryIdentities(ctx, cloudInventoryFilter{
		AllScopes:         true,
		Provider:          "aws",
		AccountAliasKey:   "account_id",
		AccountAliasValue: "222222222222",
		Limit:             boundedLimit,
	})
	if err != nil {
		t.Fatalf("account_id (single-scope account) read: %v", err)
	}
	exactScope, err := cr.CloudInventoryIdentities(ctx, cloudInventoryFilter{
		AllScopes: true,
		Provider:  "aws",
		ScopeID:   "aws:cloud:222222222222:us-east-1:s3",
		Limit:     boundedLimit,
	})
	if err != nil {
		t.Fatalf("exact scope_id read: %v", err)
	}
	singleScopeUIDs := cloudInventoryUIDs(t, singleScopeAccount.Resources)
	exactScopeUIDs := cloudInventoryUIDs(t, exactScope.Resources)
	if len(singleScopeUIDs) == 0 {
		t.Fatalf("account_id (single-scope account) returned 0 rows, want the 5 seeded canonical AWS resources")
	}
	if !cloudInventoryEqualStringSets(singleScopeUIDs, exactScopeUIDs) {
		t.Fatalf("account_id rows %v != exact scope_id rows %v; account_id must return the SAME row set as its corresponding canonical scope_id",
			singleScopeUIDs, exactScopeUIDs)
	}
	if got, want := len(singleScopeUIDs), 5; got != want {
		t.Fatalf("single-scope account row count = %d, want %d canonical AWS identities", got, want)
	}

	// --- (2) multi-scope account: account_id unions rows across every scope ---
	multiScopeAccount, err := cr.CloudInventoryIdentities(ctx, cloudInventoryFilter{
		AllScopes:         true,
		Provider:          "aws",
		AccountAliasKey:   "account_id",
		AccountAliasValue: "111111111111",
		Limit:             boundedLimit,
	})
	if err != nil {
		t.Fatalf("account_id (multi-scope account) read: %v", err)
	}
	multiScopeUIDs := cloudInventoryUIDs(t, multiScopeAccount.Resources)
	wantMultiScope := []string{
		"aws:s3:bucket-1a", "aws:s3:bucket-1b", // scope A (us-east-1)
		"aws:s3:bucket-1c", // scope B (us-west-2)
	}
	if !cloudInventoryEqualStringSets(multiScopeUIDs, wantMultiScope) {
		t.Fatalf("multi-scope account_id rows = %v, want the union across both scopes %v", multiScopeUIDs, wantMultiScope)
	}

	// One scope alone must NOT see the other scope's resource.
	oneOfTwoScopes, err := cr.CloudInventoryIdentities(ctx, cloudInventoryFilter{
		AllScopes: true,
		Provider:  "aws",
		ScopeID:   "aws:cloud:111111111111:us-east-1:s3",
		Limit:     boundedLimit,
	})
	if err != nil {
		t.Fatalf("exact scope_id (one of two scopes) read: %v", err)
	}
	if got, want := len(cloudInventoryUIDs(t, oneOfTwoScopes.Resources)), 2; got != want {
		t.Fatalf("single-partition exact scope_id row count = %d, want %d (must not see the sibling scope's resource)", got, want)
	}

	// --- (3) cross-account isolation: a different account's rows never leak ---
	for _, uid := range multiScopeUIDs {
		if uid == "aws:s3:bucket-c1" || strings.Contains(uid, "222222222222") {
			t.Fatalf("account_id=111111111111 leaked a row belonging to account 222222222222: %v", multiScopeUIDs)
		}
	}
	for _, uid := range singleScopeUIDs {
		if strings.HasPrefix(uid, "aws:s3:bucket-1") {
			t.Fatalf("account_id=222222222222 leaked a row belonging to account 111111111111: %v", singleScopeUIDs)
		}
	}

	// --- (4) limit is honored identically by both selectors, holding it
	// constant, so truncation is never mistaken for account-alias correctness
	// or emptiness (the documented default-limit=50 trap). ---
	const smallLimit = 2
	truncatedByAccount, err := cr.CloudInventoryIdentities(ctx, cloudInventoryFilter{
		AllScopes:         true,
		Provider:          "aws",
		AccountAliasKey:   "account_id",
		AccountAliasValue: "222222222222",
		Limit:             smallLimit,
	})
	if err != nil {
		t.Fatalf("account_id truncated-page read: %v", err)
	}
	truncatedByScope, err := cr.CloudInventoryIdentities(ctx, cloudInventoryFilter{
		AllScopes: true,
		Provider:  "aws",
		ScopeID:   "aws:cloud:222222222222:us-east-1:s3",
		Limit:     smallLimit,
	})
	if err != nil {
		t.Fatalf("exact scope_id truncated-page read: %v", err)
	}
	if got, want := len(truncatedByAccount.Resources), smallLimit; got != want {
		t.Fatalf("account_id page size = %d, want limit %d honored", got, want)
	}
	if got, want := len(truncatedByScope.Resources), smallLimit; got != want {
		t.Fatalf("exact scope_id page size = %d, want limit %d honored", got, want)
	}
	if truncatedByAccount.NextCursor == "" {
		t.Fatalf("account_id truncated page must report next_cursor when more rows remain")
	}
	if truncatedByScope.NextCursor == "" {
		t.Fatalf("exact scope_id truncated page must report next_cursor when more rows remain")
	}
	if !cloudInventoryEqualStringSets(
		cloudInventoryUIDs(t, truncatedByAccount.Resources),
		cloudInventoryUIDs(t, truncatedByScope.Resources),
	) {
		t.Fatalf("first page of account_id %v must equal first page of exact scope_id %v under the same deterministic ordering and limit",
			cloudInventoryUIDs(t, truncatedByAccount.Resources), cloudInventoryUIDs(t, truncatedByScope.Resources))
	}
}

// TestCloudInventoryGCPAndAzureAccountAliasMatchExactScopeIDLive is the
// per-provider counterpart the initial fix skipped: GCP's project_id and
// Azure's subscription_id selectors must resolve non-vacuously too. Each
// provider gets its own single-scope account (mirroring the AWS single-claim
// shape above) so the alias and the exact scope_id selector must return the
// identical row set for each, live against Postgres.
func TestCloudInventoryGCPAndAzureAccountAliasMatchExactScopeIDLive(t *testing.T) {
	db, ctx, cancel := openCloudInventoryLiveDB(t)
	defer cancel()
	seedCloudInventoryAccountAliasLiveCorpus(t, ctx, db)
	cr := NewContentReader(db)

	tests := []struct {
		name      string
		provider  string
		aliasKey  string
		accountID string
		scopeID   string
		wantUIDs  []string
	}{
		{
			name: "gcp project_id", provider: "gcp", aliasKey: "project_id",
			accountID: "eshu-prod", scopeID: "gcp:cloud:eshu-prod:us-central1",
			wantUIDs: []string{"gcp:compute:vm-1", "gcp:compute:vm-2"},
		},
		{
			name: "azure subscription_id", provider: "azure", aliasKey: "subscription_id",
			accountID: "11111111-2222-3333-4444-555555555555", scopeID: "azure:cloud:11111111-2222-3333-4444-555555555555:eastus",
			wantUIDs: []string{"azure:vm:vm-1"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			byAlias, err := cr.CloudInventoryIdentities(ctx, cloudInventoryFilter{
				AllScopes:         true,
				Provider:          tc.provider,
				AccountAliasKey:   tc.aliasKey,
				AccountAliasValue: tc.accountID,
				Limit:             10,
			})
			if err != nil {
				t.Fatalf("%s alias read: %v", tc.name, err)
			}
			byScope, err := cr.CloudInventoryIdentities(ctx, cloudInventoryFilter{
				AllScopes: true,
				Provider:  tc.provider,
				ScopeID:   tc.scopeID,
				Limit:     10,
			})
			if err != nil {
				t.Fatalf("%s exact scope_id read: %v", tc.name, err)
			}
			aliasUIDs := cloudInventoryUIDs(t, byAlias.Resources)
			scopeUIDs := cloudInventoryUIDs(t, byScope.Resources)
			if !cloudInventoryEqualStringSets(aliasUIDs, tc.wantUIDs) {
				t.Fatalf("%s: alias rows = %v, want %v", tc.name, aliasUIDs, tc.wantUIDs)
			}
			if !cloudInventoryEqualStringSets(aliasUIDs, scopeUIDs) {
				t.Fatalf("%s: alias rows %v != exact scope_id rows %v", tc.name, aliasUIDs, scopeUIDs)
			}
		})
	}
}

// openCloudInventoryLiveDB opens the live Postgres connection this file's
// tests share, skipping cleanly when ESHU_POSTGRES_TEST_DSN is unset.
func openCloudInventoryLiveDB(t *testing.T) (*sql.DB, context.Context, context.CancelFunc) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the live cloud inventory account-alias proof")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open Postgres: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	return db, ctx, cancel
}

func cloudInventoryUIDs(t *testing.T, resources []map[string]any) []string {
	t.Helper()
	uids := make([]string, 0, len(resources))
	for _, envelope := range resources {
		payload, ok := envelope["payload"].(map[string]any)
		if !ok {
			t.Fatalf("envelope missing payload object: %#v", envelope)
		}
		uid, ok := payload["cloud_resource_uid"].(string)
		if !ok || uid == "" {
			t.Fatalf("payload missing cloud_resource_uid: %#v", payload)
		}
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	return uids
}

func cloudInventoryEqualStringSets(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	sortedA := append([]string(nil), a...)
	sortedB := append([]string(nil), b...)
	sort.Strings(sortedA)
	sort.Strings(sortedB)
	for i := range sortedA {
		if sortedA[i] != sortedB[i] {
			return false
		}
	}
	return true
}

// seedCloudInventoryAccountAliasLiveCorpus seeds ingestion scopes and
// canonical reducer_cloud_resource_identity facts shaped like real collector
// output for all three providers:
//   - AWS: two scopes for account 111111111111 (one per account+region+service
//     partition, matching go/internal/collector/awscloud/awsruntime/source.go's
//     scopeAndGeneration) plus one single-scope account 222222222222
//     mirroring the issue's single-claim reproduction.
//   - GCP: one single-scope project "eshu-prod".
//   - Azure: one single-scope subscription.
//
// Every fact row's payload carries "account_id" -- the field
// cloudInventoryAdmissionBasePayload (go/internal/reducer/
// cloud_inventory_admission_writer.go) now writes uniformly across providers,
// sourced from the resolving provider fact's own account_id/project_id/
// subscription_id identity field (go/internal/storage/postgres/
// cloud_inventory_evidence.go's cloudInventorySourceFactMapping.accountIDKey).
func seedCloudInventoryAccountAliasLiveCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	schemaStatements := []string{
		`CREATE TEMP TABLE ingestion_scopes (
          scope_id TEXT PRIMARY KEY,
          scope_kind TEXT NOT NULL,
          source_system TEXT NOT NULL,
          source_key TEXT NOT NULL,
          parent_scope_id TEXT NULL,
          collector_kind TEXT NOT NULL,
          partition_key TEXT NOT NULL,
          observed_at TIMESTAMPTZ NOT NULL,
          ingested_at TIMESTAMPTZ NOT NULL,
          status TEXT NOT NULL,
          active_generation_id TEXT NULL,
          payload JSONB NOT NULL DEFAULT '{}'::jsonb
        )`,
		`CREATE TEMP TABLE scope_generations (
          generation_id TEXT PRIMARY KEY,
          scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id),
          status TEXT NOT NULL,
          observed_at TIMESTAMPTZ NOT NULL,
          ingested_at TIMESTAMPTZ NOT NULL,
          trigger_kind TEXT NOT NULL
        )`,
		`CREATE TEMP TABLE fact_records (
          fact_id TEXT PRIMARY KEY,
          scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id),
          generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id),
          fact_kind TEXT NOT NULL,
          stable_fact_key TEXT NOT NULL,
          schema_version TEXT NOT NULL DEFAULT '0.0.0',
          collector_kind TEXT NOT NULL DEFAULT 'unknown',
          fencing_token BIGINT NOT NULL DEFAULT 0,
          source_confidence TEXT NOT NULL DEFAULT 'unknown',
          source_system TEXT NOT NULL,
          source_fact_key TEXT NOT NULL,
          source_uri TEXT NULL,
          source_record_id TEXT NULL,
          observed_at TIMESTAMPTZ NOT NULL,
          ingested_at TIMESTAMPTZ NOT NULL,
          is_tombstone BOOLEAN NOT NULL DEFAULT FALSE,
          payload JSONB NOT NULL DEFAULT '{}'::jsonb
        )`,
	}
	for i, statement := range schemaStatements {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("seed schema statement %d: %v\n%s", i, err, statement)
		}
	}

	type scopeSeed struct {
		scopeID, generationID, provider string
	}
	scopes := []scopeSeed{
		{"aws:cloud:111111111111:us-east-1:s3", "gen-1a", "aws"},
		{"aws:cloud:111111111111:us-west-2:s3", "gen-1b", "aws"},
		{"aws:cloud:222222222222:us-east-1:s3", "gen-2a", "aws"},
		{"gcp:cloud:eshu-prod:us-central1", "gen-3a", "gcp"},
		{"azure:cloud:11111111-2222-3333-4444-555555555555:eastus", "gen-4a", "azure"},
	}
	for _, s := range scopes {
		if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
) VALUES ($1, 'region', $2, $1, NULL, $2, $1, now(), now(), 'active', $3, '{}'::jsonb)
`, s.scopeID, s.provider, s.generationID); err != nil {
			t.Fatalf("seed ingestion_scopes %s: %v", s.scopeID, err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
VALUES ($1, $2, 'active', now(), now(), 'snapshot')
`, s.generationID, s.scopeID); err != nil {
			t.Fatalf("seed scope_generations %s: %v", s.generationID, err)
		}
	}

	type factSeed struct {
		factID, scopeID, generationID, uid, provider, resourceType, accountID string
	}
	facts := []factSeed{
		{"f-1a-1", "aws:cloud:111111111111:us-east-1:s3", "gen-1a", "aws:s3:bucket-1a", "aws", "aws_s3_bucket", "111111111111"},
		{"f-1a-2", "aws:cloud:111111111111:us-east-1:s3", "gen-1a", "aws:s3:bucket-1b", "aws", "aws_s3_bucket", "111111111111"},
		{"f-1b-1", "aws:cloud:111111111111:us-west-2:s3", "gen-1b", "aws:s3:bucket-1c", "aws", "aws_s3_bucket", "111111111111"},
		{"f-2a-1", "aws:cloud:222222222222:us-east-1:s3", "gen-2a", "aws:s3:bucket-c1", "aws", "aws_s3_bucket", "222222222222"},
		{"f-2a-2", "aws:cloud:222222222222:us-east-1:s3", "gen-2a", "aws:s3:bucket-c2", "aws", "aws_s3_bucket", "222222222222"},
		{"f-2a-3", "aws:cloud:222222222222:us-east-1:s3", "gen-2a", "aws:s3:bucket-c3", "aws", "aws_s3_bucket", "222222222222"},
		{"f-2a-4", "aws:cloud:222222222222:us-east-1:s3", "gen-2a", "aws:s3:bucket-c4", "aws", "aws_s3_bucket", "222222222222"},
		{"f-2a-5", "aws:cloud:222222222222:us-east-1:s3", "gen-2a", "aws:s3:bucket-c5", "aws", "aws_s3_bucket", "222222222222"},
		{"f-3a-1", "gcp:cloud:eshu-prod:us-central1", "gen-3a", "gcp:compute:vm-1", "gcp", "compute.googleapis.com/Instance", "eshu-prod"},
		{"f-3a-2", "gcp:cloud:eshu-prod:us-central1", "gen-3a", "gcp:compute:vm-2", "gcp", "compute.googleapis.com/Instance", "eshu-prod"},
		{
			"f-4a-1", "azure:cloud:11111111-2222-3333-4444-555555555555:eastus", "gen-4a", "azure:vm:vm-1",
			"azure", "Microsoft.Compute/virtualMachines", "11111111-2222-3333-4444-555555555555",
		},
	}
	for _, f := range facts {
		payload, err := json.Marshal(map[string]any{
			"reducer_domain":        "cloud_inventory_admission",
			"scope_id":              f.scopeID,
			"generation_id":         f.generationID,
			"cloud_resource_uid":    f.uid,
			"provider":              f.provider,
			"resource_type":         f.resourceType,
			"account_id":            f.accountID,
			"management_origin":     "observed",
			"has_declared_evidence": false,
			"has_applied_evidence":  false,
			"has_observed_evidence": true,
		})
		if err != nil {
			t.Fatalf("marshal fact payload: %v", err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
    collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
    observed_at, ingested_at, is_tombstone, payload
) VALUES ($1, $2, $3, 'reducer_cloud_resource_identity', $1, 1, $5, 0, 'inferred',
    'reducer', $1, now(), now(), false, $4::jsonb)
`, f.factID, f.scopeID, f.generationID, string(payload), f.provider); err != nil {
			t.Fatalf("seed fact_records %s: %v", f.factID, err)
		}
	}
	fmt.Fprintf(os.Stderr, "seeded %d scopes / %d canonical identity facts across aws/gcp/azure\n", len(scopes), len(facts))
}

func TestCloudResourceExtendedEnrichmentSummaryOriginAndEXPLAINLive(t *testing.T) {
	baseDB, _, baseCancel := openCloudInventoryLiveDB(t)
	baseCancel()
	_ = baseDB.Close()

	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	db := postgresproof.OpenIsolatedSchema(t, dsn, "cloud_res_ext_proof", func(ctx context.Context, database *sql.DB) error {
		return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: database})
	})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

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
		stateS3Loc    = "d3d2f8be1a774b739c2b2c8dd5ebfb16a70d2c0b7a4b9272b85095d82bb3d8d1"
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
  observed_at, ingested_at, is_tombstone, payload
) VALUES ($1, $2, $3, $4, $1, '1.0.0', $5, 1, 'observed', $5, $1, now(), now(), false, $6::jsonb)`,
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
	// Drift finding for ec2-overridden linking state address and git:repository:infra-prod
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
	_ = stateS3Loc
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

	store := NewPostgresCloudResourceListStore(db)

	// 1. F3.1: ?management_origin=observed must EXCLUDE uid-live-01-ec2 (overridden to applied)
	observedRows, err := store.ListCloudResourceIdentities(ctx, CloudResourceListPageFilter{
		ManagementOrigin: "observed",
		Limit:            50,
		AllScopes:        true,
	})
	if err != nil {
		t.Fatalf("ListCloudResourceIdentities(observed): %v", err)
	}
	for _, r := range observedRows {
		if r.UID == uidEC2Overridden {
			t.Fatalf("overridden resource %q leaked into ?management_origin=observed results", uidEC2Overridden)
		}
	}
	if len(observedRows) != 3 {
		t.Fatalf("observedRows = %+v, want 3 rows (s3-owned, s3-pure, lambda-short)", observedRows)
	}

	// 2. F3.1: ?management_origin=applied must INCLUDE uid-live-01-ec2
	appliedRows, err := store.ListCloudResourceIdentities(ctx, CloudResourceListPageFilter{
		ManagementOrigin: "applied",
		Limit:            50,
		AllScopes:        true,
	})
	if err != nil {
		t.Fatalf("ListCloudResourceIdentities(applied): %v", err)
	}
	if len(appliedRows) != 1 || appliedRows[0].UID != uidEC2Overridden {
		t.Fatalf("appliedRows = %+v, want [%s]", appliedRows, uidEC2Overridden)
	}

	// 3. F3.1 + F4.2: SummarizeCloudResources(group_by=management_origin) reflects override accurately without unnest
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
	if summaryMap["applied"] != 1 || summaryMap["observed"] != 3 || summaryMap["declared"] != 1 || summaryOrigin.Total != 5 {
		t.Fatalf("management_origin summary = %+v (total=%d), want applied=1 observed=3 declared=1 total=5", summaryMap, summaryOrigin.Total)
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
	if s3Enrich.TerraformStateAddress != "aws_s3_bucket.assets" || s3Enrich.OwningRepoID != "repository:infra-prod" {
		t.Fatalf("s3 enrichment = %+v, want owning_repo_id=repository:infra-prod and terraform_state_address=aws_s3_bucket.assets", s3Enrich)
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
	if scopedEnriched[uidEC2Overridden].OwningRepoID != "" {
		t.Fatalf("cloud-scope-only token leaked owning_repo_id=%q", scopedEnriched[uidEC2Overridden].OwningRepoID)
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
  observed_at, ingested_at, is_tombstone, payload
)
SELECT 'filler-src-' || i, $1, 'gen-ec2', 'aws_resource', 'filler-src-' || i, '1.0.0', 'aws', 1, 'observed', 'test', 'filler-' || i, now(), now(), false,
       jsonb_build_object('resource_type', 'aws_ec2_instance', 'arn', arn)
FROM filler
UNION ALL
SELECT 'filler-id-' || i, $1, 'gen-ec2', 'reducer_cloud_resource_identity', 'filler-id-' || i, '1.0.0', 'aws', 1, 'inferred', 'reducer', 'filler-' || i, now(), now(), false,
       jsonb_build_object('cloud_resource_uid', uid, 'management_origin', 'observed')
FROM filler
UNION ALL
SELECT 'filler-tsr-' || i, $2, 'gen-state', 'terraform_state_resource', 'filler-tsr-' || i, '1.0.0', 'terraform_state', 1, 'observed', 'tfstate', 'filler-' || i, now(), now(), false,
       jsonb_build_object('address', 'aws_instance.filler[' || i || ']', 'attributes', jsonb_build_object('arn', arn))
FROM filler
UNION ALL
SELECT 'filler-dr-' || i, $1, 'gen-ec2', 'reducer_aws_cloud_runtime_drift_finding', 'filler-dr-' || i, '1.0.0', 'aws', 1, 'inferred', 'reducer', 'filler-' || i, now(), now(), false,
       jsonb_build_object('arn', arn, 'matched_terraform_state_address', 'aws_instance.filler[' || i || ']')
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
	var explainBuf strings.Builder
	explainRows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+enrichSQL, enrichArgs...)
	if err != nil {
		t.Fatalf("EXPLAIN EnrichCloudResources: %v", err)
	}
	for explainRows.Next() {
		var line string
		if err := explainRows.Scan(&line); err != nil {
			_ = explainRows.Close()
			t.Fatalf("scan EXPLAIN line: %v", err)
		}
		explainBuf.WriteString(line)
		explainBuf.WriteByte('\n')
	}
	_ = explainRows.Close()
	t.Logf("EnrichCloudResources EXPLAIN (ANALYZE, BUFFERS):\n%s", explainBuf.String())
	for _, wantIdx := range []string{
		"fact_records_cloud_retract_admission_uid_idx",
		"fact_records_terraform_state_resource_arn_idx",
	} {
		if !strings.Contains(explainBuf.String(), wantIdx) {
			t.Fatalf("EnrichCloudResources plan did not use index %s:\n%s", wantIdx, explainBuf.String())
		}
	}

	summarySQL, summaryArgs := buildCloudResourceSummaryQueryWithMatches(CloudResourceSummaryFilter{
		GroupBy:   "management_origin",
		Provider:  "aws",
		Limit:     10,
		AllScopes: true,
	}, cloudResourceFactMatches{})
	var summaryExplain strings.Builder
	sExplainRows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+summarySQL, summaryArgs...)
	if err != nil {
		t.Fatalf("EXPLAIN SummarizeCloudResources: %v", err)
	}
	for sExplainRows.Next() {
		var line string
		if err := sExplainRows.Scan(&line); err != nil {
			_ = sExplainRows.Close()
			t.Fatalf("scan summary EXPLAIN line: %v", err)
		}
		summaryExplain.WriteString(line)
		summaryExplain.WriteByte('\n')
	}
	_ = sExplainRows.Close()
	t.Logf("SummarizeCloudResources EXPLAIN (ANALYZE, BUFFERS):\n%s", summaryExplain.String())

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
	var listExplain strings.Builder
	lExplainRows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+listSQL, listArgs...)
	if err != nil {
		t.Fatalf("EXPLAIN ListCloudResourceIdentities(owning_repo_id): %v", err)
	}
	for lExplainRows.Next() {
		var line string
		if err := lExplainRows.Scan(&line); err != nil {
			_ = lExplainRows.Close()
			t.Fatalf("scan list EXPLAIN line: %v", err)
		}
		listExplain.WriteString(line)
		listExplain.WriteByte('\n')
	}
	_ = lExplainRows.Close()
	t.Logf("ListCloudResourceIdentities(owning_repo_id) EXPLAIN (ANALYZE, BUFFERS):\n%s", listExplain.String())
}
