// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/cloudinventory"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

func assertPlanHasNoSubPlan(t *testing.T, label, rawJSON string) {
	t.Helper()
	var docs []struct {
		Plan explainPlanNode `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(rawJSON), &docs); err != nil || len(docs) == 0 {
		t.Fatalf("decode EXPLAIN JSON for %s: %v\n%s", label, err, rawJSON)
	}
	var walk func(n explainPlanNode)
	walk = func(n explainPlanNode) {
		if n.ParentRelationship == "SubPlan" || strings.Contains(n.NodeType, "SubPlan") {
			t.Fatalf("%s plan contains correlated SubPlan node (%s / %s):\n%s", label, n.ParentRelationship, n.NodeType, rawJSON)
		}
		for _, child := range n.Plans {
			walk(child)
		}
	}
	walk(docs[0].Plan)
}

func TestCloudResource12419KeyspaceBridgeProviderSummaryAndEXPLAINLive(t *testing.T) {
	db, ctx := openCloudResourceDisposableQueryLiveDB(t)

	const (
		awsScope   = "aws:cloud:123456789012:us-east-1:all"
		gcpScope   = "gcp:cloud:proj-12419"
		azureScope = "azure:cloud:sub-12419"
		cfScope    = "cloudflare:acct-12419"
		stateScope = "state_snapshot:s3:1241900000000000000000000000000000000000000000000000000000000001"
	)
	for _, s := range []struct {
		id, kind, sys, key, coll, gen string
	}{
		{awsScope, "aws_cloud", "aws", "aws:123456789012", "aws", "gen-aws"},
		{gcpScope, "gcp_cloud", "gcp", "gcp:proj-12419", "gcp", "gen-gcp"},
		{azureScope, "azure_cloud", "azure", "azure:sub-12419", "azure", "gen-azure"},
		{cfScope, "cloudflare", "cloudflare", "cloudflare:acct-12419", "cloudflare", "gen-cf"},
		{stateScope, "state_snapshot", "terraform_state", stateScope, "terraform_state", "gen-state"},
	} {
		if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, $2, $3, $4, $5, $1, now(), now(), 'active', NULL)`, s.id, s.kind, s.sys, s.key, s.coll); err != nil {
			t.Fatalf("insert scope %s: %v", s.id, err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
VALUES ($1, $2, 'active', now(), now(), 'snapshot')`, s.gen, s.id); err != nil {
			t.Fatalf("insert gen %s: %v", s.gen, err)
		}
		if _, err := db.ExecContext(ctx, `
UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, s.gen, s.id); err != nil {
			t.Fatalf("activate scope %s: %v", s.id, err)
		}
	}

	insertOwner := func(uid, resType, collectorKind, arn, resourceID, origin, srcFact string) {
		t.Helper()
		row := map[string]any{
			"uid":            uid,
			"resource_type":  resType,
			"collector_kind": collectorKind,
			"region":         "us-east-1",
			"account_id":     "123456789012",
			"arn":            arn,
			"resource_id":    resourceID,
			"source_fact_id": srcFact,
		}
		if origin != "" {
			row["management_origin"] = origin
		}
		b, _ := json.Marshal(row)
		if _, err := db.ExecContext(ctx, `
INSERT INTO graph_node_owner (uid, source_order_key, winning_row, updated_at)
VALUES ($1, 'order:' || $1, $2::jsonb, now())`, uid, string(b)); err != nil {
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

	// Real keyspace mismatch: payloadcore.CloudResourceUID (raw 64-char SHA-256 hex)
	// in graph_node_owner vs cloudinventory.ResolveProviderIdentity ("cloud_resource:<sha256>")
	// in reducer_cloud_resource_identity.
	const (
		arnAWSIdentity  = "arn:aws:s3:::bucket-identity-applied-12419"
		arnAWSStateOnly = "arn:aws:ec2:us-east-1:123456789012:instance/i-tfstate12419"
		arnAWSDeclared  = "arn:aws:rds:us-east-1:123456789012:db:declared-12419"
		gcpFullName     = "//compute.googleapis.com/projects/proj-12419/zones/us-central1-a/instances/vm-1"
		azureARMID      = "/subscriptions/sub-12419/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm-1"
		cfRawID         = "cloudflare:acct-12419:global:cloudflare_zone:zone-1"
	)

	uidAWSIdentity := payloadcore.CloudResourceUID("123456789012", "us-east-1", "aws_s3_bucket", arnAWSIdentity)
	uidAWSStateOnly := payloadcore.CloudResourceUID("123456789012", "us-east-1", "aws_ec2_instance", arnAWSStateOnly)
	uidAWSDeclared := payloadcore.CloudResourceUID("123456789012", "us-east-1", "aws_rds_db_instance", arnAWSDeclared)
	uidGCPApplied := payloadcore.CloudResourceUID("proj-12419", "us-central1-a", "compute.googleapis.com/Instance", gcpFullName)
	uidAzureObs := payloadcore.CloudResourceUID("sub-12419", "eastus", "microsoft.compute/virtualmachines", azureARMID)
	uidCFDeclared := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderCloudflare, cfRawID).CloudResourceUID

	admAWSIdentity := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderAWS, arnAWSIdentity).CloudResourceUID
	admAWSStateOnly := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderAWS, arnAWSStateOnly).CloudResourceUID
	admAWSDeclared := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderAWS, arnAWSDeclared).CloudResourceUID
	admGCPApplied := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderGCP, gcpFullName).CloudResourceUID
	admAzureObs := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderAzure, azureARMID).CloudResourceUID

	// Owner rows (note empty management_origin on AWS/GCP/Azure — matching production!)
	insertOwner(uidAWSIdentity, "aws_s3_bucket", "aws", arnAWSIdentity, arnAWSIdentity, "", "src-aws-1")
	insertOwner(uidAWSStateOnly, "aws_ec2_instance", "aws_cloud", arnAWSStateOnly, arnAWSStateOnly, "", "src-aws-2")
	insertOwner(uidAWSDeclared, "aws_rds_db_instance", "aws", arnAWSDeclared, arnAWSDeclared, "", "src-aws-3")
	insertOwner(uidGCPApplied, "compute.googleapis.com/Instance", "gcp", "", gcpFullName, "", "src-gcp-1")
	insertOwner(uidAzureObs, "microsoft.compute/virtualmachines", "azure", "", azureARMID, "", "src-az-1")
	insertOwner(uidCFDeclared, "cloudflare_zone", "cloudflare", "", cfRawID, "", "src-cf-1")

	// Active source facts
	insertFact("src-aws-1", awsScope, "gen-aws", "aws_resource", "aws", map[string]any{"resource_type": "aws_s3_bucket", "arn": arnAWSIdentity})
	insertFact("src-aws-2", awsScope, "gen-aws", "aws_resource", "aws", map[string]any{"resource_type": "aws_ec2_instance", "arn": arnAWSStateOnly})
	insertFact("src-aws-3", awsScope, "gen-aws", "aws_resource", "aws", map[string]any{"resource_type": "aws_rds_db_instance", "arn": arnAWSDeclared})
	insertFact("src-gcp-1", gcpScope, "gen-gcp", "gcp_cloud_resource", "gcp", map[string]any{"asset_type": "compute.googleapis.com/Instance", "full_resource_name": gcpFullName})
	insertFact("src-az-1", azureScope, "gen-azure", "azure_cloud_resource", "azure", map[string]any{"resource_type": "microsoft.compute/virtualmachines", "arm_resource_id": azureARMID})
	insertFact("src-cf-1", cfScope, "gen-cf", "cloudflare_zone", "cloudflare", map[string]any{"zone_id": "zone-1"})

	// Active reducer_cloud_resource_identity facts (with cloud_resource: prefix!)
	insertFact("id-aws-1", awsScope, "gen-aws", "reducer_cloud_resource_identity", "aws", map[string]any{
		"cloud_resource_uid": admAWSIdentity,
		"raw_identity":       arnAWSIdentity,
		"provider":           "aws",
		"management_origin":  "applied",
	})
	insertFact("id-aws-2", awsScope, "gen-aws", "reducer_cloud_resource_identity", "aws", map[string]any{
		"cloud_resource_uid": admAWSStateOnly,
		"raw_identity":       arnAWSStateOnly,
		"provider":           "aws",
		"management_origin":  "observed", // stale observed; active tfstate below must upgrade to applied!
	})
	insertFact("id-aws-3", awsScope, "gen-aws", "reducer_cloud_resource_identity", "aws", map[string]any{
		"cloud_resource_uid": admAWSDeclared,
		"raw_identity":       arnAWSDeclared,
		"provider":           "aws",
		"management_origin":  "declared",
	})
	insertFact("id-gcp-1", gcpScope, "gen-gcp", "reducer_cloud_resource_identity", "gcp", map[string]any{
		"cloud_resource_uid": admGCPApplied,
		"raw_identity":       gcpFullName,
		"provider":           "gcp",
		"management_origin":  "applied",
	})
	insertFact("id-az-1", azureScope, "gen-azure", "reducer_cloud_resource_identity", "azure", map[string]any{
		"cloud_resource_uid": admAzureObs,
		"raw_identity":       azureARMID,
		"provider":           "azure",
		"management_origin":  "observed",
	})
	insertFact("id-cf-1", cfScope, "gen-cf", "reducer_cloud_resource_identity", "cloudflare", map[string]any{
		"cloud_resource_uid": uidCFDeclared,
		"raw_identity":       cfRawID,
		"provider":           "cloudflare",
		"management_origin":  "declared",
	})

	// Active terraform_state_resource facts
	insertFact("tsr-aws-2", stateScope, "gen-state", "terraform_state_resource", "terraform_state", map[string]any{
		"address":    "aws_instance.app",
		"mode":       "managed",
		"attributes": map[string]any{"arn": arnAWSStateOnly},
	})
	insertFact("tsr-aws-3", stateScope, "gen-state", "terraform_state_resource", "terraform_state", map[string]any{
		"address":    "aws_db_instance.main",
		"mode":       "managed",
		"attributes": map[string]any{"arn": arnAWSDeclared},
	})

	store := NewPostgresCloudResourceListStore(db)

	// 1. count_cloud_resources(group_by=provider) across aws (including aws_cloud -> aws), gcp, azure, cloudflare.
	provSummary, err := store.SummarizeCloudResources(ctx, CloudResourceSummaryFilter{
		GroupBy:   "provider",
		Limit:     10,
		AllScopes: true,
	})
	if err != nil {
		t.Fatalf("SummarizeCloudResources(group_by=provider): %v", err)
	}
	provMap := map[string]int64{}
	for _, g := range provSummary.Groups {
		provMap[g.Key] = g.Count
	}
	if provSummary.Total != 6 || provMap["aws"] != 3 || provMap["gcp"] != 1 || provMap["azure"] != 1 || provMap["cloudflare"] != 1 {
		t.Fatalf("provider summary = %+v (total=%d), want aws=3 gcp=1 azure=1 cloudflare=1 total=6", provMap, provSummary.Total)
	}

	// 2. count_cloud_resources(group_by=management_origin) bridges keyspace & upgrades tfstate-matched resource.
	originSummary, err := store.SummarizeCloudResources(ctx, CloudResourceSummaryFilter{
		GroupBy:   "management_origin",
		Limit:     10,
		AllScopes: true,
	})
	if err != nil {
		t.Fatalf("SummarizeCloudResources(group_by=management_origin): %v", err)
	}
	originMap := map[string]int64{}
	for _, g := range originSummary.Groups {
		originMap[g.Key] = g.Count
	}
	if originSummary.Total != 6 || originMap["applied"] != 3 || originMap["declared"] != 2 || originMap["observed"] != 1 {
		t.Fatalf("management_origin summary = %+v (total=%d), want applied=3 declared=2 observed=1 total=6", originMap, originSummary.Total)
	}

	// 3. list_cloud_resources(management_origin=applied) returns all 3 applied resources across keyspace mismatch & tfstate.
	appliedPage, err := store.ListCloudResourceIdentityPage(ctx, CloudResourceListPageFilter{
		ManagementOrigin: "applied",
		Limit:            50,
		AllScopes:        true,
	})
	if err != nil {
		t.Fatalf("ListCloudResourceIdentityPage(applied): %v", err)
	}
	if appliedPage.ScanTruncated {
		t.Fatal("appliedPage.ScanTruncated = true, want false")
	}
	gotApplied := map[string]bool{}
	for _, id := range appliedPage.Identities {
		gotApplied[id.UID] = true
	}
	if len(gotApplied) != 3 || !gotApplied[uidAWSIdentity] || !gotApplied[uidAWSStateOnly] || !gotApplied[uidGCPApplied] {
		t.Fatalf("appliedPage = %+v, want {%s, %s, %s}", appliedPage.Identities, uidAWSIdentity, uidAWSStateOnly, uidGCPApplied)
	}

	// 4. EnrichCloudResources hydrates applied/declared accurately across keyspace mismatch & tfstate fallback.
	enriched, err := store.EnrichCloudResources(ctx, []CloudResourceListIdentity{
		{UID: uidAWSIdentity, ResourceType: "aws_s3_bucket"},
		{UID: uidAWSStateOnly, ResourceType: "aws_ec2_instance"},
		{UID: uidAWSDeclared, ResourceType: "aws_rds_db_instance"},
		{UID: uidGCPApplied, ResourceType: "compute.googleapis.com/Instance"},
	}, true, nil, nil)
	if err != nil {
		t.Fatalf("EnrichCloudResources: %v", err)
	}
	if got := enriched[uidAWSIdentity].ManagementOrigin; got != "applied" {
		t.Fatalf("enriched[uidAWSIdentity].ManagementOrigin = %q, want applied", got)
	}
	if got := enriched[uidAWSStateOnly].ManagementOrigin; got != "applied" {
		t.Fatalf("enriched[uidAWSStateOnly].ManagementOrigin = %q, want applied (tfstate upgrade)", got)
	}
	if got := enriched[uidAWSDeclared].ManagementOrigin; got != "declared" {
		t.Fatalf("enriched[uidAWSDeclared].ManagementOrigin = %q, want declared", got)
	}
	if got := enriched[uidGCPApplied].ManagementOrigin; got != "applied" {
		t.Fatalf("enriched[uidGCPApplied].ManagementOrigin = %q, want applied", got)
	}

	// 5. Seed 2,000 observed filler resources and verify EXPLAIN (ANALYZE, BUFFERS) plans.
	if _, err := db.ExecContext(ctx, `
WITH filler AS (
  SELECT g AS i,
         'uid-filler-12419-' || lpad(g::text, 5, '0') AS uid,
         'arn:aws:ec2:us-west-2:999999999999:instance/i-12419-' || lpad(g::text, 5, '0') AS arn
  FROM generate_series(1, 2000) AS g
)
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload
)
SELECT 'filler12419-src-' || i, $1, 'gen-aws', 'aws_resource', 'filler12419-src-' || i, '1.0.0', 'aws', 1, 'observed', 'aws', 'filler12419-src-' || i, now(), now(), false,
       jsonb_build_object('resource_type', 'aws_ec2_instance', 'arn', arn)
FROM filler
UNION ALL
SELECT 'filler12419-id-' || i, $1, 'gen-aws', 'reducer_cloud_resource_identity', 'filler12419-id-' || i, '1.0.0', 'aws', 1, 'inferred', 'aws', 'filler12419-id-' || i, now(), now(), false,
       jsonb_build_object('cloud_resource_uid', 'cloud_resource:' || uid, 'raw_identity', arn, 'management_origin', 'observed')
FROM filler`, awsScope); err != nil {
		t.Fatalf("seed filler facts: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO graph_node_owner (uid, source_order_key, winning_row, updated_at)
SELECT 'uid-filler-12419-' || lpad(g::text, 5, '0'), 'order:filler12419:' || g,
       jsonb_build_object('uid', 'uid-filler-12419-' || lpad(g::text, 5, '0'), 'resource_type', 'aws_ec2_instance', 'collector_kind', 'aws', 'region', 'us-west-2', 'account_id', '999999999999', 'arn', 'arn:aws:ec2:us-west-2:999999999999:instance/i-12419-' || lpad(g::text, 5, '0'), 'source_fact_id', 'filler12419-src-' || g),
       now()
FROM generate_series(1, 2000) AS g`); err != nil {
		t.Fatalf("seed filler owners: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE fact_records; ANALYZE graph_node_owner; ANALYZE ingestion_scopes; ANALYZE scope_generations;`); err != nil {
		t.Fatalf("analyze: %v", err)
	}

	for _, tc := range []struct {
		name  string
		query string
		args  []any
	}{
		func() struct {
			name  string
			query string
			args  []any
		} {
			q, a := buildCloudResourceSummaryQueryWithMatches(CloudResourceSummaryFilter{GroupBy: "resource_type", Limit: 100, AllScopes: true}, cloudResourceFactMatches{})
			return struct {
				name  string
				query string
				args  []any
			}{"summary(resource_type)", q, a}
		}(),
		func() struct {
			name  string
			query string
			args  []any
		} {
			q, a := buildCloudResourceSummaryQueryWithMatches(CloudResourceSummaryFilter{GroupBy: "provider", Limit: 100, AllScopes: true}, cloudResourceFactMatches{})
			return struct {
				name  string
				query string
				args  []any
			}{"summary(provider)", q, a}
		}(),
		func() struct {
			name  string
			query string
			args  []any
		} {
			q, a := buildCloudResourceSummaryQueryWithMatches(CloudResourceSummaryFilter{GroupBy: "management_origin", Limit: 100, AllScopes: true}, cloudResourceFactMatches{})
			return struct {
				name  string
				query string
				args  []any
			}{"summary(management_origin)", q, a}
		}(),
	} {
		var raw string
		if err := db.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+tc.query, tc.args...).Scan(&raw); err != nil {
			t.Fatalf("EXPLAIN %s: %v", tc.name, err)
		}
		assertPlanHasNoSubPlan(t, tc.name, raw)
		summary, err := evaluateLiveExplainBudgetJSON(tc.name, raw, nil, []string{"fact_records"}, 50000, 300)
		if err != nil {
			t.Fatalf("EXPLAIN budget %s: %v", tc.name, err)
		}
		t.Logf("EXPLAIN %s: exec=%.3fms total_buffers=%d indexes=%v", tc.name, summary.ExecutionTime, summary.TotalBuffers, summary.UsedIndexes)
	}

	appliedSQL, appliedArgs := buildCloudResourceOriginListQueryWithMatches(CloudResourceListPageFilter{
		ManagementOrigin: "applied",
		Limit:            51,
		AllScopes:        true,
	}, cloudResourceFactMatches{})
	var appliedRaw string
	if err := db.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+appliedSQL, appliedArgs...).Scan(&appliedRaw); err != nil {
		t.Fatalf("EXPLAIN list(management_origin=applied): %v", err)
	}
	assertPlanHasNoSubPlan(t, "list(management_origin=applied)", appliedRaw)
	appliedBudget, err := evaluateLiveExplainBudgetJSON(
		"list(management_origin=applied)", appliedRaw,
		[]string{
			"fact_records_cloud_resource_identity_origin_raw_idx",
			"fact_records_cloud_resource_identity_raw_idx",
			"graph_node_owner_cloud_resource_raw_identity_idx",
			"graph_node_owner_cloud_resource_managed_origin_idx",
		},
		[]string{"fact_records", "graph_node_owner"},
		2000, 500,
	)
	if err != nil {
		t.Fatalf("EXPLAIN budget list(management_origin=applied): %v", err)
	}
	t.Logf("EXPLAIN list(management_origin=applied): exec=%.3fms total_buffers=%d indexes=%v", appliedBudget.ExecutionTime, appliedBudget.TotalBuffers, appliedBudget.UsedIndexes)

	// Scoped summary (single small scope out of 2,000+ owners): set-based Hash Join
	// with zero SubPlans and low buffer footprint.
	scopedSummarySQL, scopedSummaryArgs := buildCloudResourceSummaryQueryWithMatches(CloudResourceSummaryFilter{
		GroupBy:         "provider",
		Limit:           10,
		AllScopes:       false,
		AllowedScopeIDs: []string{gcpScope},
	}, cloudResourceFactMatches{})
	var scopedRaw string
	if err := db.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+scopedSummarySQL, scopedSummaryArgs...).Scan(&scopedRaw); err != nil {
		t.Fatalf("EXPLAIN scoped summary(provider): %v", err)
	}
	assertPlanHasNoSubPlan(t, "scoped summary(provider)", scopedRaw)
	scopedBudget, err := evaluateLiveExplainBudgetJSON(
		"scoped summary(provider)", scopedRaw,
		nil,
		[]string{"fact_records"},
		500, 300,
	)
	if err != nil {
		t.Fatalf("EXPLAIN budget scoped summary(provider): %v", err)
	}
	t.Logf("EXPLAIN scoped summary(provider): exec=%.3fms total_buffers=%d indexes=%v", scopedBudget.ExecutionTime, scopedBudget.TotalBuffers, scopedBudget.UsedIndexes)
}
