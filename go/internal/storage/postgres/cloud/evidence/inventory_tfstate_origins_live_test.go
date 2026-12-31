// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	clouddrift "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/drift"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercloudinventory "github.com/eshu-hq/eshu/go/internal/reducer/cloud/inventory"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestCloudInventoryTFStateOriginsLive(t *testing.T) {
	ctx, database, _ := openRepoReopenLiveTestDB(t)
	handler := newProductionLikeCloudInventoryHandler(database)
	loader := handler.EvidenceLoader.(PostgresCloudInventoryEvidenceLoader)

	const (
		awsOnlyScope  = "aws:122190001111:us-east-1:s3"
		cloudScopeID  = "cloud:origins-live-1"
		cloudGenID    = "gen-cloud-origins-1"
		repoScopeID   = "repo:github.com/example/origins-infra"
		repoID        = "origins-infra"
		repoGenID     = "gen-repo-origins-1"
		managedBucket = "origins-bucket"
		managedKey    = "managed.tfstate"
		dataOnlyKey   = "data-only.tfstate"
		appliedOnlyK  = "applied-only.tfstate"
	)

	const (
		awsDeclaredARN       = "arn:aws:s3:::origins-aws-declared"
		awsAppliedOnlyARN    = "arn:aws:s3:::origins-aws-applied-only"
		awsDataOnlyARN       = "arn:aws:s3:::origins-aws-data-only"
		awsManagedPlusData   = "arn:aws:s3:::origins-aws-managed-plus-data"
		gcpDeclaredCAIName   = "//compute.googleapis.com/projects/proj-live/zones/us-central1-a/instances/vpc-prod"
		gcpDeclaredSelfLink  = "https://www.googleapis.com/compute/v1/projects/proj-live/zones/us-central1-a/instances/vpc-prod"
		gcpDeclaredStateID   = "projects/proj-live/zones/us-central1-a/instances/vpc-prod"
		gcpGKECAIName        = "//container.googleapis.com/projects/proj-live/locations/us-central1/clusters/prod"
		gcpGKESelfLink       = "https://container.googleapis.com/v1/projects/proj-live/locations/us-central1/clusters/prod"
		gcpGKEStateID        = "projects/proj-live/locations/us-central1/clusters/prod"
		gcpDataOnlyCAIName   = "//compute.googleapis.com/projects/proj-live/zones/us-central1-a/instances/data-only"
		gcpDataOnlySelfLink  = "https://www.googleapis.com/compute/v1/projects/proj-live/zones/us-central1-a/instances/data-only"
		gcpDataOnlyStateID   = "projects/proj-live/zones/us-central1-a/instances/data-only"
		azureDeclaredARM     = "/subscriptions/11111111-2222-3333-4444-555555555555/resourceGroups/rg-live/providers/Microsoft.Resources/resourceGroups/rg-live"
		azureManagedPlusData = "/subscriptions/11111111-2222-3333-4444-555555555555/resourceGroups/rg-live/providers/Microsoft.Storage/storageAccounts/sa1"
		azureDataMixedCase   = "/SUBSCRIPTIONS/11111111-2222-3333-4444-555555555555/resourceGroups/rg-live/providers/Microsoft.Storage/storageAccounts/sa1"
		observedOnlyARN      = "arn:aws:s3:::origins-aws-observed-only"
	)

	_, _ = seedStateSnapshotScopeWithResources(t, ctx, database, managedBucket, managedKey, "sg-managed-1", "lin-managed", []tfstateOriginStateSeed{
		{
			factID: "f-st-aws-decl", address: "aws_s3_bucket.logs[0]", mode: "managed", resType: "aws_s3_bucket",
			attributes: map[string]any{"arn": awsDeclaredARN},
		},
		{
			factID: "f-st-aws-mdata", address: "aws_s3_bucket.shared", mode: "managed", resType: "aws_s3_bucket",
			attributes: map[string]any{"arn": awsManagedPlusData},
		},
		{
			factID: "f-st-gcp-decl", address: `module.net.google_compute_instance.vpc["prod"]`, mode: "managed", resType: "google_compute_instance",
			attributes: map[string]any{"id": gcpDeclaredStateID, "self_link": gcpDeclaredSelfLink},
		},
		{
			factID: "f-st-az-decl", address: "azurerm_resource_group.rg[key:abc123]", mode: "managed", resType: "azurerm_resource_group",
			attributes: map[string]any{"id": azureDeclaredARM},
		},
	})
	_, _ = seedStateSnapshotScopeWithResources(t, ctx, database, managedBucket, dataOnlyKey, "sg-data-1", "lin-data", []tfstateOriginStateSeed{
		{
			factID: "f-st-aws-dataonly", address: "data.aws_s3_bucket.ref", mode: "data", resType: "aws_s3_bucket",
			attributes: map[string]any{"arn": awsDataOnlyARN},
		},
		{
			factID: "f-st-aws-dshare", address: "data.aws_s3_bucket.shared_ref", mode: "data", resType: "aws_s3_bucket",
			attributes: map[string]any{"arn": awsManagedPlusData},
		},
		{
			factID: "f-st-gcp-dataonly", address: "data.google_compute_instance.ref", mode: "data", resType: "google_compute_instance",
			attributes: map[string]any{"id": gcpDataOnlyStateID, "self_link": gcpDataOnlySelfLink},
		},
		{
			factID: "f-st-az-dshare", address: "data.azurerm_storage_account.sa1", mode: "data", resType: "azurerm_storage_account",
			attributes: map[string]any{"id": azureDataMixedCase},
		},
	})
	_, _ = seedStateSnapshotScopeWithResources(t, ctx, database, managedBucket, appliedOnlyK, "sg-applied-1", "lin-applied", []tfstateOriginStateSeed{
		{
			factID: "f-st-aws-applied", address: "aws_s3_bucket.unbacked", mode: "managed", resType: "aws_s3_bucket",
			attributes: map[string]any{"arn": awsAppliedOnlyARN},
		},
		{
			factID: "f-st-gcp-gke", address: "google_container_cluster.prod", mode: "managed", resType: "google_container_cluster",
			attributes: map[string]any{"id": gcpGKEStateID, "self_link": gcpGKESelfLink},
		},
		{
			factID: "f-st-az-mshare", address: "azurerm_storage_account.sa1", mode: "managed", resType: "azurerm_storage_account",
			attributes: map[string]any{"id": azureManagedPlusData},
		},
	})

	// Repo owns managedKey only -> resources in managedKey whose config matches promote to declared.
	seedLiveRepoScope(t, ctx, database, repoScopeID, repoID, repoGenID, "sha-origins-1", "/repo-origins", []driftOverlayFile{
		{
			factID: "f-repo-main", stableKey: "file:origins-infra:main.tf", relativePath: "main.tf",
			payload: fmt.Sprintf(`{"repo_id":%q,"relative_path":"main.tf","parsed_file_data":{"terraform_backends":[{"backend_kind":"s3","bucket":%q,"bucket_is_literal":true,"key":%q,"key_is_literal":true,"region":"us-east-1","region_is_literal":true}],"terraform_resources":[{"resource_type":"aws_s3_bucket","resource_name":"logs","path":"main.tf"},{"resource_type":"aws_s3_bucket","resource_name":"shared","path":"main.tf"},{"resource_type":"azurerm_resource_group","resource_name":"rg","path":"main.tf"}],"terraform_modules":[{"name":"net","source":"./modules/net","path":"main.tf"}],"terraform_variables":[],"terraform_locals":[]}}`, repoID, managedBucket, managedKey),
		},
		{
			factID: "f-repo-mod", stableKey: "file:origins-infra:modules/net/main.tf", relativePath: "modules/net/main.tf",
			payload: fmt.Sprintf(`{"repo_id":%q,"relative_path":"modules/net/main.tf","parsed_file_data":{"terraform_backends":[],"terraform_resources":[{"resource_type":"google_compute_instance","resource_name":"vpc","path":"modules/net/main.tf"}],"terraform_modules":[],"terraform_variables":[],"terraform_locals":[]}}`, repoID),
		},
	})

	// F1 proof: LoadActiveTerraformStateMatchesByARN reads JSONB "type" cleanly and excludes mode="data".
	matches, err := loader.LoadActiveTerraformStateMatchesByARN(ctx, awsOnlyScope, "g1", []string{
		awsDeclaredARN, awsDataOnlyARN, awsManagedPlusData,
	})
	if err != nil {
		t.Fatalf("LoadActiveTerraformStateMatchesByARN error = %v", err)
	}
	if len(matches) != 2 {
		t.Fatalf("LoadActiveTerraformStateMatchesByARN matched %d rows, want 2 (excluding mode=data): %+v", len(matches), matches)
	}
	for _, m := range matches {
		if m.ResourceType != "aws_s3_bucket" {
			t.Fatalf("F1 regression: ActiveStateARNMatch.ResourceType = %q for ARN %s, want aws_s3_bucket", m.ResourceType, m.ARN)
		}
		if m.Lineage != "lin-managed" {
			t.Fatalf("ActiveStateARNMatch.Lineage = %q for ARN %s, want lin-managed", m.Lineage, m.ARN)
		}
	}

	seedCloudInventoryScopeAndFacts(t, ctx, database, cloudScopeID, cloudGenID, []tfstateObservedFactSeed{
		{factID: "obs-aws-decl", factKind: cloud.AWSResourceFactKind, payload: fmt.Sprintf(`{"arn":%q,"resource_type":"aws_s3_bucket","account_id":"122190001111","resource_id":"aws-decl","region":"us-east-1"}`, awsDeclaredARN)},
		{factID: "obs-aws-app", factKind: cloud.AWSResourceFactKind, payload: fmt.Sprintf(`{"arn":%q,"resource_type":"aws_s3_bucket","account_id":"122190001111","resource_id":"aws-app","region":"us-east-1"}`, awsAppliedOnlyARN)},
		{factID: "obs-aws-data", factKind: cloud.AWSResourceFactKind, payload: fmt.Sprintf(`{"arn":%q,"resource_type":"aws_s3_bucket","account_id":"122190001111","resource_id":"aws-data","region":"us-east-1"}`, awsDataOnlyARN)},
		{factID: "obs-aws-mdata", factKind: cloud.AWSResourceFactKind, payload: fmt.Sprintf(`{"arn":%q,"resource_type":"aws_s3_bucket","account_id":"122190001111","resource_id":"aws-md","region":"us-east-1"}`, awsManagedPlusData)},
		{factID: "obs-aws-obs", factKind: cloud.AWSResourceFactKind, payload: fmt.Sprintf(`{"arn":%q,"resource_type":"aws_s3_bucket","account_id":"122190001111","resource_id":"aws-obs","region":"us-east-1"}`, observedOnlyARN)},
		{factID: "obs-gcp-decl", factKind: cloud.GCPCloudResourceFactKind, payload: fmt.Sprintf(`{"full_resource_name":%q,"asset_type":"compute.googleapis.com/Instance","project_id":"proj-live"}`, gcpDeclaredCAIName)},
		{factID: "obs-gcp-gke", factKind: cloud.GCPCloudResourceFactKind, payload: fmt.Sprintf(`{"full_resource_name":%q,"asset_type":"container.googleapis.com/Cluster","project_id":"proj-live"}`, gcpGKECAIName)},
		{factID: "obs-gcp-data", factKind: cloud.GCPCloudResourceFactKind, payload: fmt.Sprintf(`{"full_resource_name":%q,"asset_type":"compute.googleapis.com/Instance","project_id":"proj-live"}`, gcpDataOnlyCAIName)},
		{factID: "obs-az-decl", factKind: cloud.AzureCloudResourceFactKind, payload: fmt.Sprintf(`{"arm_resource_id":%q,"resource_type":"microsoft.resources/resourcegroups","subscription_id":"11111111-2222-3333-4444-555555555555","location":"eastus"}`, azureDeclaredARM)},
		{factID: "obs-az-mdata", factKind: cloud.AzureCloudResourceFactKind, payload: fmt.Sprintf(`{"arm_resource_id":%q,"resource_type":"microsoft.storage/storageaccounts","subscription_id":"11111111-2222-3333-4444-555555555555","location":"eastus"}`, azureManagedPlusData)},
	})

	if _, err := handler.Handle(ctx, reducercontract.Intent{
		IntentID:     "intent-origins-live",
		ScopeID:      cloudScopeID,
		GenerationID: cloudGenID,
		SourceSystem: "reducer",
		Domain:       reducer.DomainCloudInventoryAdmission,
	}); err != nil {
		t.Fatalf("CloudInventoryAdmissionHandler.Handle() error = %v", err)
	}

	admitted := readAdmittedOriginsByRawIdentity(t, ctx, database, cloudScopeID, cloudGenID)
	expected := map[string]string{
		awsDeclaredARN:       "declared",
		awsManagedPlusData:   "declared",
		gcpDeclaredCAIName:   "declared",
		azureDeclaredARM:     "declared",
		awsAppliedOnlyARN:    "applied",
		gcpGKECAIName:        "applied",
		azureManagedPlusData: "applied",
		awsDataOnlyARN:       "observed",
		gcpDataOnlyCAIName:   "observed",
		observedOnlyARN:      "observed",
	}
	for id, wantOrigin := range expected {
		payload, ok := admitted[id]
		if !ok {
			t.Fatalf("missing admitted row for %s", id)
		}
		if got := payload["management_origin"]; got != wantOrigin {
			t.Fatalf("identity %s management_origin = %v, want %q (payload=%v)", id, got, wantOrigin, payload)
		}
	}
}

func TestCloudInventoryTFStateMultiCloudIndexPlanAndScaleLive(t *testing.T) {
	for _, stale := range []bool{false, true} {
		name := "fresh_statistics"
		if stale {
			name = "stale_statistics"
		}
		t.Run(name, func(t *testing.T) {
			ctx, database, _ := openRepoReopenLiveTestDB(t)
			fixture := seedCloudInventoryScaleFixture(t, ctx, database, 320, stale)

			encodedAWS, err := json.Marshal(fixture.awsARNs)
			if err != nil {
				t.Fatalf("marshal awsARNs: %v", err)
			}
			encodedMulti, err := json.Marshal(fixture.multiCloudIDs)
			if err != nil {
				t.Fatalf("marshal multiCloudIDs: %v", err)
			}

			maxAWSBuffers := int64(40*len(fixture.awsARNs) + 2500)
			maxMultiBuffers := int64(40*len(fixture.multiCloudIDs) + 2500)
			maxAWSIndexRows := float64(awsDriftARNFixtureGenerations * len(fixture.awsARNs))
			maxMultiIndexRows := float64(awsDriftARNFixtureGenerations * len(fixture.multiCloudIDs))

			for _, generic := range []bool{false, true} {
				awsPlan := explainCloudInventoryStateQuery(t, ctx, database, "ci_aws_state_arn", ListActiveTerraformStateMatchesForAWSARNsQuery, string(encodedAWS), generic)
				awsStats := collectCloudInventoryPlanStats(awsPlan, awsDriftStateARNIndexName)
				t.Logf("[AWS %s generic=%t] rows=%.0f want=%d index_used=%t index_rows=%.0f max_fact_loops=%.0f seq_scan=%t shared_buffers=%d budget=%d",
					name, generic, awsPlan.ActualRows, fixture.wantAWSMatched, awsStats.indexUsed, awsStats.indexRows, awsStats.maxFactLoops, awsStats.seqScanFacts, awsStats.sharedBuffers, maxAWSBuffers)
				if int(awsPlan.ActualRows) != fixture.wantAWSMatched {
					t.Errorf("aws generic=%t: rows=%.0f, want %d", generic, awsPlan.ActualRows, fixture.wantAWSMatched)
				}
				if !awsStats.indexUsed || awsStats.seqScanFacts || awsStats.indexRows > maxAWSIndexRows || awsStats.maxFactLoops > float64(len(fixture.awsARNs)) || awsStats.sharedBuffers > maxAWSBuffers {
					t.Errorf("aws generic=%t plan violation: %+v (maxIndexRows=%.0f maxLoops=%d maxBuf=%d)", generic, awsStats, maxAWSIndexRows, len(fixture.awsARNs), maxAWSBuffers)
				}

				multiPlan := explainCloudInventoryStateQuery(t, ctx, database, "ci_multicloud_state", clouddrift.ListActiveStateResourcesForMultiCloudIdentitiesQuery, string(encodedMulti), generic)
				multiPlanText := explainCloudInventoryStateQueryText(t, ctx, database, "ci_multicloud_state_text", clouddrift.ListActiveStateResourcesForMultiCloudIdentitiesQuery, string(encodedMulti), generic)
				multiStats := collectCloudInventoryPlanStats(multiPlan, cloudInventoryMultiCloudStateIndexName)
				t.Logf("[MultiCloud %s generic=%t] rows=%.0f want=%d index_used=%t index_rows=%.0f max_fact_loops=%.0f seq_scan=%t shared_buffers=%d budget=%d\n%s",
					name, generic, multiPlan.ActualRows, fixture.wantMultiMatched, multiStats.indexUsed, multiStats.indexRows, multiStats.maxFactLoops, multiStats.seqScanFacts, multiStats.sharedBuffers, maxMultiBuffers, multiPlanText)
				if int(multiPlan.ActualRows) != fixture.wantMultiMatched {
					t.Errorf("multicloud generic=%t: rows=%.0f, want %d", generic, multiPlan.ActualRows, fixture.wantMultiMatched)
				}
				if !multiStats.indexUsed || multiStats.seqScanFacts || multiStats.indexRows > maxMultiIndexRows || multiStats.maxFactLoops > float64(len(fixture.multiCloudIDs)) || multiStats.sharedBuffers > maxMultiBuffers {
					t.Errorf("multicloud generic=%t plan violation: %+v (maxIndexRows=%.0f maxLoops=%d maxBuf=%d)", generic, multiStats, maxMultiIndexRows, len(fixture.multiCloudIDs), maxMultiBuffers)
				}
			}

			if !stale {
				loader := PostgresCloudInventoryEvidenceLoader{DB: liveSQLDB{DB: database}}
				const iterations = 20
				awsDurations := make([]time.Duration, 0, iterations)
				multiDurations := make([]time.Duration, 0, iterations)
				for i := 0; i < iterations; i++ {
					start := time.Now()
					gotAWS, err := loader.LoadActiveTerraformStateMatchesByARN(ctx, "aws:s", "g1", fixture.awsARNs)
					if err != nil || len(gotAWS) != fixture.wantAWSMatched {
						t.Fatalf("scaled AWS lookup iter=%d got=(%d, %v), want (%d, nil)", i, len(gotAWS), err, fixture.wantAWSMatched)
					}
					awsDurations = append(awsDurations, time.Since(start))

					start = time.Now()
					gotMulti, err := loader.loadActiveTerraformStateMatchesForMultiCloud(ctx, fixture.multiCloudIDs)
					if err != nil || len(gotMulti) != fixture.wantMultiMatched {
						t.Fatalf("scaled MultiCloud lookup iter=%d got=(%d, %v), want (%d, nil)", i, len(gotMulti), err, fixture.wantMultiMatched)
					}
					multiDurations = append(multiDurations, time.Since(start))
				}
				slices.Sort(awsDurations)
				slices.Sort(multiDurations)
				p50Idx := iterations / 2
				p95Idx := (iterations*95)/100 - 1
				t.Logf("[ScaledPerf 320-scopes 23040-state-rows iters=%d] aws_p50=%s aws_p95=%s multicloud_p50=%s multicloud_p95=%s",
					iterations, awsDurations[p50Idx], awsDurations[p95Idx], multiDurations[p50Idx], multiDurations[p95Idx])
			}
		})
	}
}

func TestCloudInventoryTFStateOriginsConcurrencyAndProducerConsumerLive(t *testing.T) {
	ctx, database, targetDSN := openRepoReopenLiveTestDB(t)

	const (
		cloudScope  = "cloud:conc-1"
		cloudGen    = "gen-conc-1"
		awsARN      = "arn:aws:s3:::conc-managed"
		gcpLink     = "//compute.googleapis.com/projects/conc/zones/z/instances/vm1"
		gcpSelfLink = "https://www.googleapis.com/compute/v1/projects/conc/zones/z/instances/vm1"
		gcpStateID  = "projects/conc/zones/z/instances/vm1"
		azureID     = "/subscriptions/11111111-2222-3333-4444-555555555555/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm1"
	)

	stateScope, _ := seedStateSnapshotScopeWithResources(t, ctx, database, "conc-bucket", "conc.tfstate", "sg-conc-0", "lin-conc", []tfstateOriginStateSeed{
		{factID: "c-st-aws", address: "aws_s3_bucket.conc", mode: "managed", resType: "aws_s3_bucket", attributes: map[string]any{"arn": awsARN}},
		{factID: "c-st-gcp", address: "google_compute_instance.vm1", mode: "managed", resType: "google_compute_instance", attributes: map[string]any{"id": gcpStateID, "self_link": gcpSelfLink}},
		{factID: "c-st-az", address: "azurerm_linux_virtual_machine.vm1", mode: "managed", resType: "azurerm_linux_virtual_machine", attributes: map[string]any{"id": azureID}},
	})
	seedCloudInventoryScopeAndFacts(t, ctx, database, cloudScope, cloudGen, []tfstateObservedFactSeed{
		{factID: "c-obs-aws", factKind: cloud.AWSResourceFactKind, payload: fmt.Sprintf(`{"arn":%q,"resource_type":"aws_s3_bucket","account_id":"122190001111","resource_id":"conc","region":"us-east-1"}`, awsARN)},
		{factID: "c-obs-gcp", factKind: cloud.GCPCloudResourceFactKind, payload: fmt.Sprintf(`{"full_resource_name":%q,"asset_type":"compute.googleapis.com/Instance","project_id":"conc"}`, gcpLink)},
		{factID: "c-obs-az", factKind: cloud.AzureCloudResourceFactKind, payload: fmt.Sprintf(`{"arm_resource_id":%q,"resource_type":"microsoft.compute/virtualmachines","subscription_id":"11111111-2222-3333-4444-555555555555","location":"eastus"}`, azureID)},
	})

	// Part A: 4 independent single-connection workers race Handle() concurrently on the same scope.
	const workers = 4
	workerHandlers := make([]reducercloudinventory.CloudInventoryAdmissionHandler, 0, workers)
	for i := 0; i < workers; i++ {
		workerDB := openReducerFairnessClaimerDB(t, ctx, targetDSN)
		workerHandlers = append(workerHandlers, newProductionLikeCloudInventoryHandler(workerDB))
	}
	var ready sync.WaitGroup
	ready.Add(workers)
	start := make(chan struct{})
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		h := workerHandlers[i]
		go func(idx int) {
			ready.Done()
			<-start
			_, err := h.Handle(ctx, reducercontract.Intent{
				IntentID:     fmt.Sprintf("intent-conc-%d", idx),
				ScopeID:      cloudScope,
				GenerationID: cloudGen,
				SourceSystem: "reducer",
				Domain:       reducer.DomainCloudInventoryAdmission,
			})
			errs <- err
		}(i)
	}
	ready.Wait()
	close(start)
	for i := 0; i < workers; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent worker Handle() error = %v", err)
		}
	}
	admitted := readAdmittedOriginsByRawIdentity(t, ctx, database, cloudScope, cloudGen)
	if len(admitted) != 3 {
		t.Fatalf("admitted count after contention = %d, want 3", len(admitted))
	}
	for _, id := range []string{awsARN, gcpLink, azureID} {
		if got := admitted[id]["management_origin"]; got != "applied" {
			t.Fatalf("contended %s management_origin = %v, want applied", id, got)
		}
	}

	// Part B: Producer-Consumer interleaving: Producer rotates active state generations (managed <-> data)
	// while Consumer claims + handles + acks reducerqueue.ReducerQueue work items across concurrent barriers.
	consumerConn := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	producerConn := openReducerFairnessClaimerDB(t, ctx, targetDSN)
	consumerHandler := newProductionLikeCloudInventoryHandler(consumerConn)
	consumerQueue := reducerqueue.NewReducerQueue(liveSQLDB{DB: consumerConn}, "live-ci-consumer", time.Minute)
	consumerQueue.ClaimDomain = reducer.DomainCloudInventoryAdmission

	prevGen := "sg-conc-0"
	for round := 1; round <= 4; round++ {
		nextGen := fmt.Sprintf("sg-conc-%d", round)
		mode := "managed"
		addrPrefix := ""
		wantFinalOrigin := "applied"
		if round%2 == 0 {
			mode = "data"
			addrPrefix = "data."
			wantFinalOrigin = "observed"
		}
		workID := reducerqueue.ReducerWorkItemID(runtime.ReducerIntent{
			ScopeID: cloudScope, GenerationID: cloudGen, Domain: reducer.DomainCloudInventoryAdmission,
		})
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at
) VALUES ($1, $2, $3, 'reducer', $4, 'cloud_inventory', $2, 'pending', 0, '{}'::jsonb, now(), now())
ON CONFLICT (work_item_id) DO UPDATE SET status = 'pending', lease_owner = NULL, claim_until = NULL, cross_scope_replay_required = FALSE`,
			workID, cloudScope, cloudGen, string(reducer.DomainCloudInventoryAdmission)); err != nil {
			t.Fatalf("upsert work item round %d: %v", round, err)
		}

		claimedIntent, claimed, err := consumerQueue.Claim(ctx)
		if err != nil || !claimed {
			t.Fatalf("round %d Claim = (%v, %v), want true/nil", round, claimed, err)
		}

		var barrier sync.WaitGroup
		barrier.Add(2)
		goStart := make(chan struct{})
		pairErrs := make(chan error, 2)
		go func() {
			barrier.Done()
			<-goStart
			pairErrs <- activateNextStateSnapshotGeneration(ctx, producerConn, stateScope, prevGen, nextGen, "lin-conc", round+1, []tfstateOriginStateSeed{
				{factID: fmt.Sprintf("r-%d-aws", round), address: addrPrefix + "aws_s3_bucket.conc", mode: mode, resType: "aws_s3_bucket", attributes: map[string]any{"arn": awsARN}},
				{factID: fmt.Sprintf("r-%d-gcp", round), address: addrPrefix + "google_compute_instance.vm1", mode: mode, resType: "google_compute_instance", attributes: map[string]any{"id": gcpStateID, "self_link": gcpSelfLink}},
				{factID: fmt.Sprintf("r-%d-az", round), address: addrPrefix + "azurerm_linux_virtual_machine.vm1", mode: mode, resType: "azurerm_linux_virtual_machine", attributes: map[string]any{"id": azureID}},
			})
		}()
		go func() {
			barrier.Done()
			<-goStart
			res, err := consumerHandler.Handle(ctx, claimedIntent)
			if err != nil {
				pairErrs <- err
				return
			}
			pairErrs <- consumerQueue.Ack(ctx, claimedIntent, res)
		}()
		barrier.Wait()
		close(goStart)
		for i := 0; i < 2; i++ {
			if err := <-pairErrs; err != nil {
				t.Fatalf("round %d producer/consumer error = %v", round, err)
			}
		}

		// Converge cleanly after the barrier and verify active generation truth.
		if _, err := consumerHandler.Handle(ctx, claimedIntent); err != nil {
			t.Fatalf("round %d converge Handle error = %v", round, err)
		}
		gotMap := readAdmittedOriginsByRawIdentity(t, ctx, database, cloudScope, cloudGen)
		for _, id := range []string{awsARN, gcpLink, azureID} {
			if got := gotMap[id]["management_origin"]; got != wantFinalOrigin {
				t.Fatalf("round %d converged %s origin = %v, want %q", round, id, got, wantFinalOrigin)
			}
		}
		prevGen = nextGen
	}
}
