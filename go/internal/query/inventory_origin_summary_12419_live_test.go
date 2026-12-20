// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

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
  observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES ($1, $2, $3, $4, $1, '1.0.0', $5, 1, 'observed', $5, $1, now(), now(), false, $6::jsonb, fact_domain_family($4))`,
			id, scopeID, genID, kind, coll, string(b)); err != nil {
			t.Fatalf("insert fact %s: %v", id, err)
		}
	}

	// Real keyspace mismatch: payloadcore.CloudResourceUID (raw 64-char SHA-256 hex)
	// in graph_node_owner vs cloudinventory.ResolveProviderIdentity ("cloud_resource:<sha256>")
	// in reducer_cloud_resource_identity.
	// Real Azure case mismatch: graph_node_owner.winning_row->>'resource_id' stores
	// lowercased NormalizedResourceID while reducer_cloud_resource_identity.raw_identity
	// and terraform_state_resource.attributes.id store mixed-case ARM paths.
	const (
		arnAWSIdentity       = "arn:aws:s3:::bucket-identity-applied-12419"
		arnAWSStateOnly      = "arn:aws:ec2:us-east-1:123456789012:instance/i-tfstate12419"
		arnAWSDeclared       = "arn:aws:rds:us-east-1:123456789012:db:declared-12419"
		gcpFullName          = "//compute.googleapis.com/projects/proj-12419/zones/us-central1-a/instances/vm-1"
		gcpStateFullName     = "//compute.googleapis.com/projects/proj-12419/zones/us-central1-a/instances/vm-tfstate-only"
		gcpStateSelfLink     = "https://www.googleapis.com/compute/v1/projects/proj-12419/zones/us-central1-a/instances/vm-tfstate-only"
		azureARMID           = "/subscriptions/sub-12419/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm-1"
		azureARMIDLower      = "/subscriptions/sub-12419/resourcegroups/rg/providers/microsoft.compute/virtualmachines/vm-1"
		azureStateARMID      = "/subscriptions/sub-12419/resourceGroups/RG-Prod/providers/Microsoft.Compute/virtualMachines/vm-tfstate-only"
		azureStateARMIDLower = "/subscriptions/sub-12419/resourcegroups/rg-prod/providers/microsoft.compute/virtualmachines/vm-tfstate-only"
		azureDeclARMID       = "/subscriptions/sub-12419/resourceGroups/RG-Prod/providers/Microsoft.Storage/storageAccounts/stdeclared12419"
		azureDeclARMIDLower  = "/subscriptions/sub-12419/resourcegroups/rg-prod/providers/microsoft.storage/storageaccounts/stdeclared12419"
		cfRawID              = "cloudflare:acct-12419:global:cloudflare_zone:zone-1"
	)

	uidAWSIdentity := payloadcore.CloudResourceUID("123456789012", "us-east-1", "aws_s3_bucket", arnAWSIdentity)
	uidAWSStateOnly := payloadcore.CloudResourceUID("123456789012", "us-east-1", "aws_ec2_instance", arnAWSStateOnly)
	uidAWSDeclared := payloadcore.CloudResourceUID("123456789012", "us-east-1", "aws_rds_db_instance", arnAWSDeclared)
	uidGCPApplied := payloadcore.CloudResourceUID("proj-12419", "us-central1-a", "compute.googleapis.com/Instance", gcpFullName)
	uidGCPStateOnly := payloadcore.CloudResourceUID("proj-12419", "us-central1-a", "compute.googleapis.com/Instance", gcpStateFullName)
	uidAzureObs := payloadcore.CloudResourceUID("sub-12419", "eastus", "microsoft.compute/virtualmachines", azureARMIDLower)
	uidAzureStateOnly := payloadcore.CloudResourceUID("sub-12419", "eastus", "microsoft.compute/virtualmachines", azureStateARMIDLower)
	uidAzureDeclared := payloadcore.CloudResourceUID("sub-12419", "eastus", "microsoft.storage/storageaccounts", azureDeclARMIDLower)
	uidCFDeclared := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderCloudflare, cfRawID).CloudResourceUID

	admAWSIdentity := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderAWS, arnAWSIdentity).CloudResourceUID
	admAWSStateOnly := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderAWS, arnAWSStateOnly).CloudResourceUID
	admAWSDeclared := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderAWS, arnAWSDeclared).CloudResourceUID
	admGCPApplied := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderGCP, gcpFullName).CloudResourceUID
	admGCPStateOnly := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderGCP, gcpStateFullName).CloudResourceUID
	admAzureObs := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderAzure, azureARMID).CloudResourceUID
	admAzureStateOnly := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderAzure, azureStateARMID).CloudResourceUID
	admAzureDeclared := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderAzure, azureDeclARMID).CloudResourceUID

	// Owner rows (note empty management_origin on AWS/GCP/Azure and lowercased
	// resource_id on Azure — matching production!)
	insertOwner(uidAWSIdentity, "aws_s3_bucket", "aws", arnAWSIdentity, arnAWSIdentity, "", "src-aws-1")
	insertOwner(uidAWSStateOnly, "aws_ec2_instance", "aws_cloud", arnAWSStateOnly, arnAWSStateOnly, "", "src-aws-2")
	insertOwner(uidAWSDeclared, "aws_rds_db_instance", "aws", arnAWSDeclared, arnAWSDeclared, "", "src-aws-3")
	insertOwner(uidGCPApplied, "compute.googleapis.com/Instance", "gcp", "", gcpFullName, "", "src-gcp-1")
	insertOwner(uidGCPStateOnly, "compute.googleapis.com/Instance", "gcp_cloud", "", gcpStateFullName, "", "src-gcp-2")
	insertOwner(uidAzureObs, "microsoft.compute/virtualmachines", "azure", "", azureARMIDLower, "", "src-az-1")
	insertOwner(uidAzureStateOnly, "microsoft.compute/virtualmachines", "azure_cloud", "", azureStateARMIDLower, "", "src-az-2")
	insertOwner(uidAzureDeclared, "microsoft.storage/storageaccounts", "azure_cloud", "", azureDeclARMIDLower, "", "src-az-3")
	insertOwner(uidCFDeclared, "cloudflare_zone", "cloudflare", "", cfRawID, "", "src-cf-1")

	// Active source facts
	insertFact("src-aws-1", awsScope, "gen-aws", "aws_resource", "aws", map[string]any{"resource_type": "aws_s3_bucket", "arn": arnAWSIdentity})
	insertFact("src-aws-2", awsScope, "gen-aws", "aws_resource", "aws", map[string]any{"resource_type": "aws_ec2_instance", "arn": arnAWSStateOnly})
	insertFact("src-aws-3", awsScope, "gen-aws", "aws_resource", "aws", map[string]any{"resource_type": "aws_rds_db_instance", "arn": arnAWSDeclared})
	insertFact("src-gcp-1", gcpScope, "gen-gcp", "gcp_cloud_resource", "gcp", map[string]any{"asset_type": "compute.googleapis.com/Instance", "full_resource_name": gcpFullName})
	insertFact("src-gcp-2", gcpScope, "gen-gcp", "gcp_cloud_resource", "gcp", map[string]any{"asset_type": "compute.googleapis.com/Instance", "full_resource_name": gcpStateFullName})
	insertFact("src-az-1", azureScope, "gen-azure", "azure_cloud_resource", "azure", map[string]any{"resource_type": "microsoft.compute/virtualmachines", "arm_resource_id": azureARMID})
	insertFact("src-az-2", azureScope, "gen-azure", "azure_cloud_resource", "azure", map[string]any{"resource_type": "microsoft.compute/virtualmachines", "arm_resource_id": azureStateARMID})
	insertFact("src-az-3", azureScope, "gen-azure", "azure_cloud_resource", "azure", map[string]any{"resource_type": "microsoft.storage/storageaccounts", "arm_resource_id": azureDeclARMID})
	insertFact("src-cf-1", cfScope, "gen-cf", "cloudflare_zone", "cloudflare", map[string]any{"zone_id": "zone-1"})

	// Active reducer_cloud_resource_identity facts (with cloud_resource: prefix and mixed-case Azure raw_identity!)
	insertFact("id-aws-1", awsScope, "gen-aws", "reducer_cloud_resource_identity", "aws", map[string]any{
		"cloud_resource_uid": admAWSIdentity,
		"raw_identity":       arnAWSIdentity,
		"provider":           "aws",
		"management_origin":  "applied",
		"owning_repo_id":     "repository:infra-aws-12419",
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
	insertFact("id-gcp-2", gcpScope, "gen-gcp", "reducer_cloud_resource_identity", "gcp", map[string]any{
		"cloud_resource_uid": admGCPStateOnly,
		"raw_identity":       gcpStateFullName,
		"provider":           "gcp",
		"management_origin":  "observed", // stale observed; GCP self_link tfstate below must upgrade to applied!
	})
	insertFact("id-az-1", azureScope, "gen-azure", "reducer_cloud_resource_identity", "azure", map[string]any{
		"cloud_resource_uid": admAzureObs,
		"raw_identity":       azureARMID,
		"provider":           "azure",
		"management_origin":  "observed",
	})
	insertFact("id-az-2", azureScope, "gen-azure", "reducer_cloud_resource_identity", "azure", map[string]any{
		"cloud_resource_uid": admAzureStateOnly,
		"raw_identity":       azureStateARMID,
		"provider":           "azure",
		"management_origin":  "observed", // stale observed; mixed-case Azure tfstate below must upgrade to applied!
	})
	insertFact("id-az-3", azureScope, "gen-azure", "reducer_cloud_resource_identity", "azure", map[string]any{
		"cloud_resource_uid": admAzureDeclared,
		"raw_identity":       azureDeclARMID,
		"provider":           "azure",
		"management_origin":  "declared",
		"owning_repo_id":     "repository:infra-azure-12419",
	})
	insertFact("id-cf-1", cfScope, "gen-cf", "reducer_cloud_resource_identity", "cloudflare", map[string]any{
		"cloud_resource_uid": uidCFDeclared,
		"raw_identity":       cfRawID,
		"provider":           "cloudflare",
		"management_origin":  "declared",
	})

	// Active terraform_state_resource facts across AWS ARN, GCP self_link, and mixed-case Azure ARM ID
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
	insertFact("tsr-gcp-2", stateScope, "gen-state", "terraform_state_resource", "terraform_state", map[string]any{
		"address":        "google_compute_instance.tfstate_only",
		"mode":           "managed",
		"config_repo_id": "repository:infra-gcp-12419",
		"attributes":     map[string]any{"self_link": gcpStateSelfLink, "id": "projects/proj-12419/zones/us-central1-a/instances/vm-tfstate-only"},
	})
	insertFact("tsr-az-2", stateScope, "gen-state", "terraform_state_resource", "terraform_state", map[string]any{
		"address":        "azurerm_linux_virtual_machine.tfstate_only",
		"mode":           "managed",
		"config_repo_id": "repository:infra-azure-12419",
		"attributes":     map[string]any{"id": azureStateARMID},
	})
	insertFact("tsr-az-3", stateScope, "gen-state", "terraform_state_resource", "terraform_state", map[string]any{
		"address":    "azurerm_storage_account.declared",
		"mode":       "managed",
		"attributes": map[string]any{"id": azureDeclARMID},
	})

	// #12438: stamp the seeded owner rows so every summary assertion below
	// matches the unconditional stamped owner-liveness path.
	stampCloudResourceOwnersForLiveTest(t, ctx, db)
	store := NewPostgresCloudResourceListStore(db)

	// 1. count_cloud_resources(group_by=provider) and filter.Provider parity across *_cloud collector_kinds.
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
	if provSummary.Total != 9 || provMap["aws"] != 3 || provMap["gcp"] != 2 || provMap["azure"] != 3 || provMap["cloudflare"] != 1 {
		t.Fatalf("provider summary = %+v (total=%d), want aws=3 gcp=2 azure=3 cloudflare=1 total=9", provMap, provSummary.Total)
	}
	for _, provider := range []string{"aws", "gcp", "azure", "cloudflare"} {
		filteredSummary, err := store.SummarizeCloudResources(ctx, CloudResourceSummaryFilter{
			GroupBy:   "resource_type",
			Provider:  provider,
			Limit:     50,
			AllScopes: true,
		})
		if err != nil {
			t.Fatalf("SummarizeCloudResources(provider=%s): %v", provider, err)
		}
		filteredList, err := store.ListCloudResourceIdentityPage(ctx, CloudResourceListPageFilter{
			Provider:  provider,
			Limit:     50,
			AllScopes: true,
		})
		if err != nil {
			t.Fatalf("ListCloudResourceIdentityPage(provider=%s): %v", provider, err)
		}
		if filteredSummary.Total != provMap[provider] || int64(len(filteredList.Identities)) != provMap[provider] {
			t.Fatalf("provider=%s parity mismatch: group_by[p]=%d summary(provider=p).total=%d len(list(provider=p))=%d",
				provider, provMap[provider], filteredSummary.Total, len(filteredList.Identities))
		}
	}

	// 2. count_cloud_resources(group_by=management_origin) bridges keyspace, folds Azure case, & upgrades multi-cloud tfstate.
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
	if originSummary.Total != 9 || originMap["applied"] != 5 || originMap["declared"] != 3 || originMap["observed"] != 1 {
		t.Fatalf("management_origin summary = %+v (total=%d), want applied=5 declared=3 observed=1 total=9", originMap, originSummary.Total)
	}

	// 3. list_cloud_resources(management_origin=applied|declared) matches summary across AWS, GCP self_link, and mixed-case Azure.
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
	if len(gotApplied) != 5 || !gotApplied[uidAWSIdentity] || !gotApplied[uidAWSStateOnly] || !gotApplied[uidGCPApplied] || !gotApplied[uidGCPStateOnly] || !gotApplied[uidAzureStateOnly] {
		t.Fatalf("appliedPage = %+v, want 5 applied UIDs (AWS id+state, GCP id+state, Azure state)", appliedPage.Identities)
	}

	declaredPage, err := store.ListCloudResourceIdentityPage(ctx, CloudResourceListPageFilter{
		ManagementOrigin: "declared",
		Limit:            50,
		AllScopes:        true,
	})
	if err != nil {
		t.Fatalf("ListCloudResourceIdentityPage(declared): %v", err)
	}
	gotDeclared := map[string]bool{}
	for _, id := range declaredPage.Identities {
		gotDeclared[id.UID] = true
	}
	if len(gotDeclared) != 3 || !gotDeclared[uidAWSDeclared] || !gotDeclared[uidAzureDeclared] || !gotDeclared[uidCFDeclared] {
		t.Fatalf("declaredPage = %+v, want 3 declared UIDs (AWS, Azure lowercase-owner/mixed-identity, Cloudflare)", declaredPage.Identities)
	}

	// 4. EnrichCloudResources hydrates applied/declared accurately across keyspace mismatch, GCP self_link, & mixed-case Azure.
	enriched, err := store.EnrichCloudResources(ctx, []CloudResourceListIdentity{
		{UID: uidAWSIdentity, ResourceType: "aws_s3_bucket"},
		{UID: uidAWSStateOnly, ResourceType: "aws_ec2_instance"},
		{UID: uidAWSDeclared, ResourceType: "aws_rds_db_instance"},
		{UID: uidGCPApplied, ResourceType: "compute.googleapis.com/Instance"},
		{UID: uidGCPStateOnly, ResourceType: "compute.googleapis.com/Instance"},
		{UID: uidAzureStateOnly, ResourceType: "microsoft.compute/virtualmachines"},
		{UID: uidAzureDeclared, ResourceType: "microsoft.storage/storageaccounts"},
	}, true, nil, nil)
	if err != nil {
		t.Fatalf("EnrichCloudResources: %v", err)
	}
	for _, tc := range []struct {
		name, uid, wantOrigin string
	}{
		{"aws identity", uidAWSIdentity, "applied"},
		{"aws tfstate-only", uidAWSStateOnly, "applied"},
		{"aws declared", uidAWSDeclared, "declared"},
		{"gcp identity", uidGCPApplied, "applied"},
		{"gcp self_link tfstate-only", uidGCPStateOnly, "applied"},
		{"azure mixed-case tfstate-only", uidAzureStateOnly, "applied"},
		{"azure lowercase-owner mixed-case-identity declared", uidAzureDeclared, "declared"},
	} {
		if got := enriched[tc.uid].ManagementOrigin; got != tc.wantOrigin {
			t.Fatalf("enriched[%s].ManagementOrigin = %q, want %q", tc.name, got, tc.wantOrigin)
		}
	}

	// 4b. Adv-6: owning_repo_id filter bridges via normalized raw_identity across keyspace mismatch & Azure case-folding.
	awsRepoPage, err := store.ListCloudResourceIdentityPage(ctx, CloudResourceListPageFilter{
		OwningRepoID: "repository:infra-aws-12419",
		Limit:        50,
		AllScopes:    true,
	})
	if err != nil || len(awsRepoPage.Identities) != 1 || awsRepoPage.Identities[0].UID != uidAWSIdentity {
		t.Fatalf("ListCloudResourceIdentityPage(owning_repo_id=repository:infra-aws-12419) = %+v, err=%v, want [%s]", awsRepoPage.Identities, err, uidAWSIdentity)
	}
	awsRepoSummary, err := store.SummarizeCloudResources(ctx, CloudResourceSummaryFilter{
		GroupBy:      "provider",
		OwningRepoID: "repository:infra-aws-12419",
		Limit:        10,
		AllScopes:    true,
	})
	if err != nil || awsRepoSummary.Total != 1 {
		t.Fatalf("SummarizeCloudResources(owning_repo_id=repository:infra-aws-12419) = %+v, err=%v, want total=1", awsRepoSummary, err)
	}
	azureRepoPage, err := store.ListCloudResourceIdentityPage(ctx, CloudResourceListPageFilter{
		OwningRepoID: "repository:infra-azure-12419",
		Limit:        50,
		AllScopes:    true,
	})
	if err != nil || len(azureRepoPage.Identities) != 2 {
		t.Fatalf("ListCloudResourceIdentityPage(owning_repo_id=repository:infra-azure-12419) = %+v, err=%v, want 2 Azure UIDs", azureRepoPage.Identities, err)
	}
	azureRepoSummary, err := store.SummarizeCloudResources(ctx, CloudResourceSummaryFilter{
		GroupBy:      "management_origin",
		OwningRepoID: "repository:infra-azure-12419",
		Limit:        10,
		AllScopes:    true,
	})
	if err != nil || azureRepoSummary.Total != 2 {
		t.Fatalf("SummarizeCloudResources(owning_repo_id=repository:infra-azure-12419) = %+v, err=%v, want total=2", azureRepoSummary, err)
	}

	// 5. Seed 2,000 observed filler resources + 2,000 terraform_state_resource rows across 10 active state scopes.
	for sIdx := 1; sIdx <= 10; sIdx++ {
		suffix := string(rune('0'+sIdx/10)) + string(rune('0'+sIdx%10))
		scID := "state_snapshot:s3:12419filler00000000000000000000000000000000000000000000000000" + suffix
		gID := "gen-state-filler-" + suffix
		if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'state_snapshot', 'terraform_state', $1, 'terraform_state', $1, now(), now(), 'active', NULL)`, scID); err != nil {
			t.Fatalf("insert filler state scope %d: %v", sIdx, err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
VALUES ($1, $2, 'active', now(), now(), 'snapshot')`, gID, scID); err != nil {
			t.Fatalf("insert filler state gen %d: %v", sIdx, err)
		}
		if _, err := db.ExecContext(ctx, `
UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, gID, scID); err != nil {
			t.Fatalf("activate filler state scope %d: %v", sIdx, err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload, domain_family
)
SELECT 'filler12419-tsr-' || $3::text || '-' || g, $1, $2, 'terraform_state_resource',
       'filler12419-tsr-' || $3::text || '-' || g, '1.0.0', 'terraform_state', 1, 'observed', 'terraform_state',
       'filler12419-tsr-' || $3::text || '-' || g, now(), now(), false,
       CASE
         WHEN g % 3 = 0 THEN jsonb_build_object('address', 'google_compute_instance.f[' || g || ']', 'mode', 'managed', 'attributes', jsonb_build_object('self_link', 'https://www.googleapis.com/compute/v1/projects/proj-filler/zones/us-central1-a/instances/f-' || $3::text || '-' || g))
         WHEN g % 3 = 1 THEN jsonb_build_object('address', 'azurerm_linux_virtual_machine.f[' || g || ']', 'mode', 'managed', 'attributes', jsonb_build_object('id', '/subscriptions/sub-filler/resourceGroups/RG-Filler/providers/Microsoft.Compute/virtualMachines/vm-' || $3::text || '-' || g))
         ELSE jsonb_build_object('address', 'aws_instance.f[' || g || ']', 'mode', 'managed', 'attributes', jsonb_build_object('arn', 'arn:aws:ec2:us-west-2:888888888888:instance/i-tsr-' || $3::text || '-' || lpad(g::text, 4, '0')))
       END, fact_domain_family('terraform_state_resource')
FROM generate_series(1, 200) AS g`, scID, gID, suffix); err != nil {
			t.Fatalf("seed filler tfstate rows scope %d: %v", sIdx, err)
		}
	}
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
  observed_at, ingested_at, is_tombstone, payload, domain_family
)
SELECT 'filler12419-src-' || i, $1, 'gen-aws', 'aws_resource', 'filler12419-src-' || i, '1.0.0', 'aws', 1, 'observed', 'aws', 'filler12419-src-' || i, now(), now(), false,
       jsonb_build_object('resource_type', 'aws_ec2_instance', 'arn', arn), fact_domain_family('aws_resource')
FROM filler
UNION ALL
SELECT 'filler12419-id-' || i, $1, 'gen-aws', 'reducer_cloud_resource_identity', 'filler12419-id-' || i, '1.0.0', 'aws', 1, 'inferred', 'aws', 'filler12419-id-' || i, now(), now(), false,
       jsonb_build_object('cloud_resource_uid', 'cloud_resource:' || uid, 'raw_identity', arn, 'management_origin', 'observed'), fact_domain_family('reducer_cloud_resource_identity')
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

	type explainCase struct {
		name          string
		query         string
		args          []any
		wantIndexes   []string
		forbidSeqScan []string
		maxBuffers    int64
		maxExecMS     float64
	}
	makeSummaryCase := func(name string, f CloudResourceSummaryFilter, wantIdx, forbidSeq []string, maxBuf int64, maxMS float64) explainCase {
		q, a := buildCloudResourceSummaryQueryWithMatches(f, cloudResourceFactMatches{})
		return explainCase{name: name, query: q, args: a, wantIndexes: wantIdx, forbidSeqScan: forbidSeq, maxBuffers: maxBuf, maxExecMS: maxMS}
	}
	makeListCase := func(name string, f CloudResourceListPageFilter, wantIdx, forbidSeq []string, maxBuf int64, maxMS float64) explainCase {
		q, a := buildCloudResourceOriginListQueryWithMatches(f, cloudResourceFactMatches{})
		return explainCase{name: name, query: q, args: a, wantIndexes: wantIdx, forbidSeqScan: forbidSeq, maxBuffers: maxBuf, maxExecMS: maxMS}
	}

	cases := []explainCase{
		makeSummaryCase("summary(resource_type)", CloudResourceSummaryFilter{GroupBy: "resource_type", Limit: 100, AllScopes: true},
			[]string{"fact_records_scope_generation_idx"}, []string{"fact_records"}, 2000, 150),
		makeSummaryCase("summary(provider)", CloudResourceSummaryFilter{GroupBy: "provider", Limit: 100, AllScopes: true},
			[]string{"fact_records_scope_generation_idx"}, []string{"fact_records"}, 2000, 150),
		makeSummaryCase("summary(account_id)", CloudResourceSummaryFilter{GroupBy: "account_id", Limit: 100, AllScopes: true},
			[]string{"fact_records_scope_generation_idx"}, []string{"fact_records"}, 2000, 150),
		makeSummaryCase("summary(region)", CloudResourceSummaryFilter{GroupBy: "region", Limit: 100, AllScopes: true},
			[]string{"fact_records_scope_generation_idx"}, []string{"fact_records"}, 2000, 150),
		makeSummaryCase("summary(management_origin)", CloudResourceSummaryFilter{GroupBy: "management_origin", Limit: 100, AllScopes: true},
			[]string{"fact_records_scope_generation_idx"}, []string{"fact_records"}, 3000, 200),
		makeSummaryCase("summary(management_origin=applied)", CloudResourceSummaryFilter{GroupBy: "resource_type", ManagementOrigin: "applied", Limit: 100, AllScopes: true},
			[]string{"fact_records_cloud_resource_identity_origin_raw_idx", "graph_node_owner_cloud_resource_raw_identity_idx", "graph_node_owner_cloud_resource_managed_origin_idx"},
			[]string{"fact_records", "graph_node_owner"}, 6000, 150),
		makeListCase("list(management_origin=applied)", CloudResourceListPageFilter{ManagementOrigin: "applied", Limit: 51, AllScopes: true},
			[]string{
				"fact_records_cloud_resource_identity_origin_raw_idx",
				"fact_records_cloud_resource_identity_raw_idx",
				"graph_node_owner_cloud_resource_raw_identity_idx",
				"graph_node_owner_cloud_resource_managed_origin_idx",
			},
			[]string{"fact_records", "graph_node_owner"}, 6000, 150),
		makeListCase("list(management_origin=observed)", CloudResourceListPageFilter{ManagementOrigin: "observed", Limit: 51, AllScopes: true},
			[]string{"fact_records_cloud_resource_identity_raw_idx", "fact_records_terraform_state_resource_arn_idx"},
			[]string{"fact_records", "graph_node_owner"}, 2000, 50),
		makeSummaryCase("scoped summary(provider)", CloudResourceSummaryFilter{GroupBy: "provider", Limit: 10, AllScopes: false, AllowedScopeIDs: []string{gcpScope}},
			[]string{"fact_records_scope_generation_idx"}, []string{"fact_records"}, 500, 100),
	}

	for _, tc := range cases {
		var raw string
		if err := db.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+tc.query, tc.args...).Scan(&raw); err != nil {
			t.Fatalf("EXPLAIN %s: %v", tc.name, err)
		}
		assertPlanHasNoSubPlan(t, tc.name, raw)
		summary, err := evaluateLiveExplainBudgetJSON(tc.name, raw, tc.wantIndexes, tc.forbidSeqScan, tc.maxBuffers, tc.maxExecMS)
		t.Logf("EXPLAIN %s: exec=%.3fms total_buffers=%d indexes=%v", tc.name, summary.ExecutionTime, summary.TotalBuffers, summary.UsedIndexes)
		if err != nil {
			t.Fatalf("EXPLAIN budget %s: %v\nplan=%s", tc.name, err, raw)
		}
	}

	t.Run("neo4j_shared_corpus_postgres_parity", func(t *testing.T) {
		pgDB, pgCtx := openCloudResourceDisposableQueryLiveDB(t)
		prefix := "eshu-summary-parity-pg"
		corpus := buildCloudSummaryParityCorpus(prefix)
		seedCloudSummaryParityPostgres(t, pgCtx, pgDB, prefix, corpus)
		pgStore := NewPostgresCloudResourceListStore(pgDB)

		medianDuration := func(durs []time.Duration) time.Duration {
			slices.Sort(durs)
			return durs[len(durs)/2]
		}
		for _, tc := range cloudSummaryParityCases() {
			t.Run(tc.name, func(t *testing.T) {
				want := expectedCloudSummaryFromCorpus(corpus, tc.filter)
				const iters = 5
				durs := make([]time.Duration, 0, iters)
				var got CloudResourceSummary
				for range iters {
					start := time.Now()
					summary, err := pgStore.SummarizeCloudResources(pgCtx, tc.filter)
					durs = append(durs, time.Since(start))
					if err != nil {
						t.Fatalf("Postgres SummarizeCloudResources(%s): %v", tc.name, err)
					}
					got = summary
				}
				gotJSON, _ := json.Marshal(got)
				wantJSON, _ := json.Marshal(want)
				if string(gotJSON) != string(wantJSON) {
					t.Fatalf("Postgres shared-corpus summary mismatch (%s):\ngot:  %s\nwant: %s", tc.name, gotJSON, wantJSON)
				}
				med := medianDuration(durs)
				t.Logf("CLOUD_SUMMARY_POSTGRES_PARITY_BENCH case=%s total=%d groups=%d truncated=%v postgres_median=%s",
					tc.name, got.Total, len(got.Groups), got.Truncated, med)
				if med > 250*time.Millisecond {
					t.Fatalf("Postgres shared-corpus summary median %s exceeded 250ms budget for %s", med, tc.name)
				}
			})
		}
	})
}

func seedCloudSummaryParityPostgres(t *testing.T, ctx context.Context, db *sql.DB, prefix string, rows []cloudSummaryParityRow) {
	t.Helper()
	scopeID := "scope:" + prefix
	genID := "gen:" + prefix
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'aws_cloud', 'aws', $1, 'aws', $1, now(), now(), 'active', NULL)`, scopeID); err != nil {
		t.Fatalf("insert parity scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
VALUES ($1, $2, 'active', now(), now(), 'snapshot')`, genID, scopeID); err != nil {
		t.Fatalf("insert parity generation: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, genID, scopeID); err != nil {
		t.Fatalf("activate parity scope: %v", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin parity seed tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	factStmt, err := tx.PrepareContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES ($1, $2, $3, 'aws_resource', $1, '1.0.0', $4, 1, 'observed', $4, $1, now(), now(), false, $5::jsonb, fact_domain_family('aws_resource'))`)
	if err != nil {
		t.Fatalf("prepare fact insert: %v", err)
	}
	defer func() { _ = factStmt.Close() }()
	ownerStmt, err := tx.PrepareContext(ctx, `
INSERT INTO graph_node_owner (uid, source_order_key, winning_row, updated_at)
VALUES ($1, 'order:' || $1, $2::jsonb, now())`)
	if err != nil {
		t.Fatalf("prepare owner insert: %v", err)
	}
	defer func() { _ = ownerStmt.Close() }()
	for i, r := range rows {
		factID := fmt.Sprintf("fact:%s:%04d", prefix, i)
		payload := map[string]any{"resource_type": r.ResourceType}
		if r.DataType != "" {
			payload["data_type"] = r.DataType
		}
		pb, _ := json.Marshal(payload)
		if _, err := factStmt.ExecContext(ctx, factID, scopeID, genID, r.CollectorKind, string(pb)); err != nil {
			t.Fatalf("insert parity fact %s: %v", factID, err)
		}
		row := map[string]any{
			"uid":                        r.UID,
			"resource_type":              r.ResourceType,
			"collector_kind":             r.CollectorKind,
			"region":                     r.Region,
			"account_id":                 r.AccountID,
			"service_kind":               r.ServiceKind,
			"state":                      r.State,
			"source_fact_id":             factID,
			"scope_id":                   scopeID,
			"generation_id":              genID,
			"source_is_tombstone":        false,
			"source_payload_appsync_key": false,
		}
		if r.DataType != "" {
			row["data_type"] = r.DataType
		}
		rb, _ := json.Marshal(row)
		if _, err := ownerStmt.ExecContext(ctx, r.UID, string(rb)); err != nil {
			t.Fatalf("insert parity owner %s: %v", r.UID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit parity seed tx: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE fact_records; ANALYZE graph_node_owner; ANALYZE ingestion_scopes; ANALYZE scope_generations;`); err != nil {
		t.Fatalf("analyze parity tables: %v", err)
	}
}
