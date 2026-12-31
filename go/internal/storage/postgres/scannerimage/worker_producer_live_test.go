// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #13319 disposable PostgreSQL 18 proof for split claim-plane (ADR-0001) producer staging v2 (start_running_image_collection_v2, stage_running_image_page_v1, publish_running_image_generation_v2), worker target lookup v2 (authorize_scanner_attempt_v2), scan-result receipt v1 (record_scanner_scan_result_v1), revocation/drift denial matrix, and extensionhost/scannerimage host wiring with zero collector_instances or workflow_* rows
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost"
	scannerimagehost "github.com/eshu-hq/eshu/go/internal/collector/extensionhost/scannerimage"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgcontainerimage "github.com/eshu-hq/eshu/go/internal/storage/postgres/containerimage"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/scannerimage"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	derivedscanner "github.com/eshu-hq/eshu/go/internal/workflow/planner/scannerimage"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

func TestScannerImageProducerAndWorkerSplitPlaneLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DISPOSABLE"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN and ESHU_POSTGRES_DISPOSABLE=1 to run the #13319 live split-plane proof")
	}
	adminDSN, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("derive admin DSN: %v", err)
	}
	ctx, admin := postgresproof.OpenDisposableBootstrapDatabase(
		t, adminDSN, optIn, 2*time.Minute,
		func(ctx context.Context, db *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db})
		},
	)
	assertZeroSplitPlaneRows := func() {
		t.Helper()
		for _, table := range []string{"collector_instances", "workflow_runs", "workflow_work_items", "workflow_claims"} {
			var count int
			if err := admin.QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(&count); err != nil {
				t.Fatalf("count %s: %v", table, err)
			}
			if count != 0 {
				t.Fatalf("expected 0 rows in %s under split claim-plane, got %d", table, count)
			}
		}
	}

	producer := mustCreateProofRole(t, ctx, admin, dsn, "prodv2")
	coordinator := mustCreateProofRole(t, ctx, admin, dsn, "coordv2")
	worker := mustCreateProofRole(t, ctx, admin, dsn, "workerv2")
	mustGrantProofProfile(t, ctx, admin, producer, "typed-source-producer")
	mustGrantProofProfile(t, ctx, admin, coordinator, "authority-control")
	mustGrantProofProfile(t, ctx, admin, worker, "runtime-writer")
	mustSeedProofPolicy(t, ctx, admin, producer, coordinator, worker)

	coordDB := postgres.SQLDB{DB: coordinator.db}
	coordStore := scannerimage.NewStore(coordDB, coordDB)
	workerDB := postgres.SQLDB{DB: worker.db}
	workerStore := scannerimage.NewStore(workerDB, nil)
	producerStore := pgcontainerimage.RunningImageSourceStore{
		DB:              postgres.SQLDB{DB: producer.db},
		SplitClaimPlane: true,
	}

	now := time.Now().UTC().Truncate(time.Second)
	digestA := "sha256:" + strings.Repeat("a", 64)
	digestB := "sha256:" + strings.Repeat("b", 64)
	domainsJSON := []byte(`[{"authorization_domain":"ecr-prod","registry":"registry.example.invalid","base_url":"https://registry.example.invalid"}]`)
	driftedDomainsJSON := []byte(`[{"authorization_domain":"ecr-prod","registry":"registry.example.invalid","base_url":"https://drifted.example.invalid"}]`)

	// 1. Producer start_running_image_collection_v2 fails closed before collector_instance epochs are synced.
	if _, err := producerStore.StartCollection(ctx, pgcontainerimage.RunningImageCollectionStart{
		ProducerInstanceID: "k8s-prod", SourceScopeID: "kubernetes://prod",
		FreshGenerationID: "prod-gen-fail", ProducerClass: vulnconfig.RunningImageProducerKubernetesPod,
		ObservationClass: vulnconfig.RunningImageClassRunningContainer,
		ObservedFrom:     now.Add(-time.Hour), ObservedThrough: now,
		ConsistencyClass: "observed_interval", LeaseSeconds: 300,
		PolicyRevision: liveProofPolicyRevision, DatabaseIdentity: liveProofDatabaseIdentity,
	}); err == nil {
		t.Fatal("StartCollection(v2) succeeded before epoch sync, want denial")
	}

	// Sync active collector_instance epochs for producer and scanner.
	if err := coordStore.SyncInstanceAuthorityEpochs(ctx, liveProofPolicyRevision, liveProofDatabaseIdentity, []scannerimage.InstanceEpochState{
		{InstanceID: "k8s-prod", Active: true},
		{InstanceID: "scanner-image-live", Active: true},
	}); err != nil {
		t.Fatalf("SyncInstanceAuthorityEpochs(active): %v", err)
	}

	// 2. Producer v2 full staging flow: StartCollection(v2) -> StagePage(v1) -> PublishGeneration(v2).
	mustStageAndPublishV2(t, ctx, producerStore, now, "prod-gen-1", digestA)
	assertZeroSplitPlaneRows()

	// 3. Producer publish_running_image_generation_v2 fails closed if instance epoch flips inactive mid-collection.
	fenceRevoked, err := producerStore.StartCollection(ctx, pgcontainerimage.RunningImageCollectionStart{
		ProducerInstanceID: "k8s-prod", SourceScopeID: "kubernetes://prod",
		FreshGenerationID: "prod-gen-revoked", ProducerClass: vulnconfig.RunningImageProducerKubernetesPod,
		ObservationClass: vulnconfig.RunningImageClassRunningContainer,
		ObservedFrom:     now.Add(-time.Hour), ObservedThrough: now.Add(time.Minute),
		ConsistencyClass: "observed_interval", LeaseSeconds: 300,
		PolicyRevision: liveProofPolicyRevision, DatabaseIdentity: liveProofDatabaseIdentity,
	})
	if err != nil {
		t.Fatalf("StartCollection(v2 mid-collection): %v", err)
	}
	resRev, err := producerStore.StagePage(ctx, sampleProducerPage("prod-gen-revoked", fenceRevoked, digestB))
	if err != nil || resRev.Status != "accepted" {
		t.Fatalf("StagePage(mid-collection) = (%+v, %v)", resRev, err)
	}
	manifestRev, err := pgcontainerimage.RunningImageManifestSHA256([]string{resRev.RequestSHA256})
	if err != nil {
		t.Fatalf("RunningImageManifestSHA256: %v", err)
	}
	if err := coordStore.SyncInstanceAuthorityEpochs(ctx, liveProofPolicyRevision, liveProofDatabaseIdentity, []scannerimage.InstanceEpochState{
		{InstanceID: "k8s-prod", Active: false},
	}); err != nil {
		t.Fatalf("SyncInstanceAuthorityEpochs(producer inactive): %v", err)
	}
	if _, err := producerStore.PublishGeneration(ctx, pgcontainerimage.RunningImagePublication{
		ProducerInstanceID: "k8s-prod", SourceScopeID: "kubernetes://prod",
		SourceGenerationID: "prod-gen-revoked", CollectionFence: fenceRevoked,
		ExpectedPages: 1, ExpectedSlots: 1, ManifestSHA256: manifestRev,
		PolicyRevision: liveProofPolicyRevision, DatabaseIdentity: liveProofDatabaseIdentity,
	}); err == nil {
		t.Fatal("PublishGeneration(v2) succeeded while producer epoch inactive, want denial")
	}
	// Re-activate producer epoch so discovery and worker proof proceed against prod-gen-1.
	if err := coordStore.SyncInstanceAuthorityEpochs(ctx, liveProofPolicyRevision, liveProofDatabaseIdentity, []scannerimage.InstanceEpochState{
		{InstanceID: "k8s-prod", Active: true},
	}); err != nil {
		t.Fatalf("SyncInstanceAuthorityEpochs(producer reactivate): %v", err)
	}

	// 4. Derived-planner local discovery + Phase A + Phase C.
	authority := scannerimage.InstanceAuthority{
		EnabledProducers:    []string{"kubernetes_live:k8s-prod"},
		RegistryDomainsJSON: domainsJSON,
	}
	scannerInst := workflow.CollectorInstance{
		InstanceID: "scanner-image-live", CollectorKind: scope.CollectorScannerWorker,
		Mode: workflow.CollectorModeScheduled, Enabled: true, ClaimsEnabled: true,
		Configuration:  `{"analyzer":"image_unpacking","derive_from_running_images":true,"registry_domains":` + string(domainsJSON) + `}`,
		LastObservedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	localReq := vulnconfig.RunningImageDiscoveryRequest{
		ScannerCollectorInstanceID: scannerInst.InstanceID,
		AuthorizationNamespace:     vulnconfig.ScannerAuthorizationLocal,
		DiscoveryPolicyRevision:    1,
		LocalSourceScopeIDs:        []string{"kubernetes://prod"},
		Limit:                      10,
		ExpectedRolePolicyRevision: liveProofPolicyRevision,
		ExpectedDatabaseIdentity:   liveProofDatabaseIdentity,
	}
	page, err := coordStore.ListAuthorizedRunningImageObservationsPage(ctx, localReq, authority)
	if err != nil || len(page.Candidates) != 1 {
		t.Fatalf("local discovery: err=%v candidates=%d", err, len(page.Candidates))
	}
	run, items, targets, _, err := (derivedscanner.WorkPlanner{}).PlanDerivedImageWork(ctx, derivedscanner.DerivedImagePlanRequest{
		Instance: scannerInst, ObservedAt: now, PlanKey: "derived-13319-local-v1",
		AuthorizationNamespace: vulnconfig.ScannerAuthorizationLocal, Candidates: page.Candidates,
	})
	if err != nil || len(items) != 1 {
		t.Fatalf("PlanDerivedImageWork(local): err=%v items=%d", err, len(items))
	}
	prep, err := coordStore.PreparePage(ctx, run, items, targets, localReq, authority, page.ExpectedCursor, page.NextCursor, nil)
	if err != nil || len(prep.EligibleItems) != 1 || prep.CursorAdvanced {
		t.Fatalf("PreparePage(local) = eligible:%d advanced:%v err:%v", len(prep.EligibleItems), prep.CursorAdvanced, err)
	}
	if err := coordStore.AdvanceCursor(ctx, localReq, page.ExpectedCursor, page.NextCursor); err != nil {
		t.Fatalf("AdvanceCursor(local): %v", err)
	}

	claimedItem := prep.EligibleItems[0]
	claimedItem.CurrentClaimID = "claim-13319-1"
	claimedItem.CurrentFencingToken = 1
	claimedItem.CurrentOwnerID = "worker-pod-1"

	// 5. Worker target lookup v2 positive path via extensionhost/scannerimage.DerivedImageTargetResolver.
	resolver := scannerimagehost.DerivedImageTargetResolver(workerStore, domainsJSON)
	delivered, err := resolver(ctx, claimedItem)
	if err != nil {
		t.Fatalf("DerivedImageTargetResolver(happy): %v", err)
	}
	if delivered["scope_id"] != claimedItem.ScopeID || delivered["manifest_digest"] != digestA {
		t.Fatalf("unexpected delivered target: %v", delivered)
	}

	// Negative matrix: wrong role profile (producer cannot call authorize_scanner_attempt_v2).
	if _, err := scannerimage.NewStore(postgres.SQLDB{DB: producer.db}, nil).LookupAuthorizedTarget(ctx, scannerimage.LookupTargetRequest{
		WorkItemID: claimedItem.WorkItemID, ScanScopeID: claimedItem.ScopeID, ScanGenerationID: claimedItem.GenerationID,
		ScannerCollectorInstanceID: claimedItem.CollectorInstanceID, RegistryDomainsJSON: domainsJSON,
		ClaimID: claimedItem.CurrentClaimID, FencingToken: claimedItem.CurrentFencingToken, OwnerID: claimedItem.CurrentOwnerID,
	}); err == nil {
		t.Fatal("producer role called authorize_scanner_attempt_v2 and succeeded, want denial")
	}

	// Negative matrix: mismatched scan_generation_id fails closed at the DB witness (SQLSTATE 28000).
	wrongGenItem := claimedItem
	wrongGenItem.GenerationID = claimedItem.GenerationID + "-wrong"
	if _, err := resolver(ctx, wrongGenItem); !errors.Is(err, collector.ErrSlotScopeTransport) || !errors.Is(err, scannerimage.ErrTargetNotAuthorized) {
		t.Fatalf("mismatched scan_generation_id lookup error = %v, want terminal ErrTargetNotAuthorized", err)
	}
	if _, err := workerStore.RecordScanResult(ctx, scannerimage.RecordScanResultRequest{
		ResultReceiptID: "scanner-receipt:wrong-gen",
		LookupTargetRequest: scannerimage.LookupTargetRequest{
			WorkItemID: wrongGenItem.WorkItemID, ScanScopeID: wrongGenItem.ScopeID, ScanGenerationID: wrongGenItem.GenerationID,
			ScannerCollectorInstanceID: wrongGenItem.CollectorInstanceID, RegistryDomainsJSON: domainsJSON,
			ClaimID: wrongGenItem.CurrentClaimID, FencingToken: wrongGenItem.CurrentFencingToken, OwnerID: wrongGenItem.CurrentOwnerID,
		},
	}); !errors.Is(err, scannerimage.ErrTargetNotAuthorized) {
		t.Fatalf("mismatched scan_generation_id receipt error = %v, want ErrTargetNotAuthorized", err)
	}

	// Negative matrix: drifted registry_domains fails closed (terminal ErrSlotScopeTransport + ErrTargetNotAuthorized).
	if _, err := scannerimagehost.DerivedImageTargetResolver(workerStore, driftedDomainsJSON)(ctx, claimedItem); !errors.Is(err, collector.ErrSlotScopeTransport) || !errors.Is(err, scannerimage.ErrTargetNotAuthorized) {
		t.Fatalf("drifted registry_domains error = %v, want terminal ErrTargetNotAuthorized", err)
	}

	// 6. Worker scan result receipt v1 via extensionhost/scannerimage.OutcomeRecorder.
	recorder, err := scannerimagehost.NewOutcomeRecorder(workerStore, domainsJSON, nil)
	if err != nil {
		t.Fatalf("NewOutcomeRecorder: %v", err)
	}
	outcome := extensionhost.ClaimOutcome{Item: claimedItem, State: sdkcollector.ResultComplete}
	if err := recorder.RecordClaimCommitted(ctx, outcome); err != nil {
		t.Fatalf("RecordClaimCommitted(first): %v", err)
	}
	// Idempotent duplicate retry for exact same claim succeeds.
	if err := recorder.RecordClaimCommitted(ctx, outcome); err != nil {
		t.Fatalf("RecordClaimCommitted(idempotent retry): %v", err)
	}
	// Post-completion lookup fails closed because attempt is now terminal (completed).
	if _, err := resolver(ctx, claimedItem); !errors.Is(err, scannerimage.ErrTargetNotAuthorized) {
		t.Fatalf("post-completion lookup error = %v, want ErrTargetNotAuthorized", err)
	}
	// Mismatched claim trying to reuse the same receipt/work item fails closed.
	conflictingItem := claimedItem
	conflictingItem.CurrentClaimID = "claim-other"
	if _, err := workerStore.RecordScanResult(ctx, scannerimage.RecordScanResultRequest{
		ResultReceiptID: scannerimagehost.ReceiptIDForWorkItem(claimedItem),
		LookupTargetRequest: scannerimage.LookupTargetRequest{
			WorkItemID: conflictingItem.WorkItemID, ScanScopeID: conflictingItem.ScopeID, ScanGenerationID: conflictingItem.GenerationID,
			ScannerCollectorInstanceID: conflictingItem.CollectorInstanceID, RegistryDomainsJSON: domainsJSON,
			ClaimID: conflictingItem.CurrentClaimID, FencingToken: conflictingItem.CurrentFencingToken, OwnerID: conflictingItem.CurrentOwnerID,
		},
	}); !errors.Is(err, scannerimage.ErrTargetNotAuthorized) {
		t.Fatalf("conflicting claim receipt error = %v, want ErrTargetNotAuthorized", err)
	}

	var receiptCount, completedTargets int
	if err := admin.QueryRowContext(ctx, `SELECT count(*) FROM scanner_image_scan_results WHERE work_item_id=$1`, claimedItem.WorkItemID).Scan(&receiptCount); err != nil || receiptCount != 1 {
		t.Fatalf("scanner_image_scan_results count = %d (err=%v), want 1", receiptCount, err)
	}
	if err := admin.QueryRowContext(ctx, `SELECT count(*) FROM scanner_image_targets WHERE scan_scope_id=$1 AND completed_at IS NOT NULL`, claimedItem.ScopeID).Scan(&completedTargets); err != nil || completedTargets != 1 {
		t.Fatalf("completed scanner_image_targets = %d (err=%v), want 1", completedTargets, err)
	}

	// Next derived-planner cycle suppresses the completed binding and advances cursor in Phase A.
	page2, err := coordStore.ListAuthorizedRunningImageObservationsPage(ctx, localReq, authority)
	if err != nil {
		t.Fatalf("second local discovery: %v", err)
	}
	run2, items2, targets2, _, err := (derivedscanner.WorkPlanner{}).PlanDerivedImageWork(ctx, derivedscanner.DerivedImagePlanRequest{
		Instance: scannerInst, ObservedAt: now.Add(2 * time.Minute), PlanKey: "derived-13319-local-v2",
		AuthorizationNamespace: vulnconfig.ScannerAuthorizationLocal, Candidates: page2.Candidates,
	})
	if err != nil {
		t.Fatalf("PlanDerivedImageWork(second): %v", err)
	}
	prep2, err := coordStore.PreparePage(ctx, run2, items2, targets2, localReq, authority, page2.ExpectedCursor, page2.NextCursor, nil)
	if err != nil || len(prep2.EligibleItems) != 0 || !prep2.CursorAdvanced {
		t.Fatalf("second PreparePage = eligible:%d advanced:%v err:%v, want 0/true/nil", len(prep2.EligibleItems), prep2.CursorAdvanced, err)
	}

	// 7. Hosted mode worker lookup + mid-flight tenant_scope_grants revocation + scanner epoch revocation.
	mustSeedHostedTenantGrant(t, ctx, admin, now, "tenant-w2", "ws-w2", "kubernetes://prod", "workload", "policy-w2")
	hostedReq := vulnconfig.RunningImageDiscoveryRequest{
		ScannerCollectorInstanceID: scannerInst.InstanceID,
		AuthorizationNamespace:     vulnconfig.ScannerAuthorizationHosted,
		TenantID:                   "tenant-w2", WorkspaceID: "ws-w2",
		SubjectClass: "workload", PolicyRevisionHash: "policy-w2",
		DiscoveryPolicyRevision: 1, Limit: 10,
		ExpectedRolePolicyRevision: liveProofPolicyRevision,
		ExpectedDatabaseIdentity:   liveProofDatabaseIdentity,
	}
	hPage, err := coordStore.ListAuthorizedRunningImageObservationsPage(ctx, hostedReq, authority)
	if err != nil || len(hPage.Candidates) != 1 {
		t.Fatalf("hosted discovery: err=%v candidates=%d", err, len(hPage.Candidates))
	}
	hRun, hItems, hTargets, _, err := (derivedscanner.WorkPlanner{}).PlanDerivedImageWork(ctx, derivedscanner.DerivedImagePlanRequest{
		Instance: scannerInst, ObservedAt: now, PlanKey: "derived-13319-hosted-v1",
		AuthorizationNamespace: vulnconfig.ScannerAuthorizationHosted,
		TenantID:               "tenant-w2", WorkspaceID: "ws-w2",
		SubjectClass: "workload", PolicyRevisionHash: "policy-w2",
		Candidates: hPage.Candidates,
	})
	if err != nil || len(hItems) != 1 {
		t.Fatalf("PlanDerivedImageWork(hosted): err=%v items=%d", err, len(hItems))
	}
	hPrep, err := coordStore.PreparePage(ctx, hRun, hItems, hTargets, hostedReq, authority, hPage.ExpectedCursor, hPage.NextCursor, nil)
	if err != nil || len(hPrep.EligibleItems) != 1 {
		t.Fatalf("PreparePage(hosted) = eligible:%d err:%v", len(hPrep.EligibleItems), err)
	}
	hostedClaim := hPrep.EligibleItems[0]
	hostedClaim.CurrentClaimID = "claim-hosted-1"
	hostedClaim.CurrentFencingToken = 1
	hostedClaim.CurrentOwnerID = "worker-hosted-1"

	if _, err := resolver(ctx, hostedClaim); err != nil {
		t.Fatalf("hosted lookup before revocation: %v", err)
	}
	// Revoking tenant_scope_grants mid-flight denies worker lookup and scan receipt immediately.
	if _, err := admin.ExecContext(ctx, `UPDATE tenant_scope_grants SET tombstoned_at=NOW() WHERE tenant_id='tenant-w2'`); err != nil {
		t.Fatalf("revoke hosted tenant grant: %v", err)
	}
	if _, err := resolver(ctx, hostedClaim); !errors.Is(err, scannerimage.ErrTargetNotAuthorized) {
		t.Fatalf("hosted lookup after tenant grant revocation = %v, want ErrTargetNotAuthorized", err)
	}
	if err := recorder.RecordClaimCommitted(ctx, extensionhost.ClaimOutcome{Item: hostedClaim, State: sdkcollector.ResultComplete}); !errors.Is(err, scannerimage.ErrTargetNotAuthorized) {
		t.Fatalf("hosted receipt after tenant grant revocation = %v, want ErrTargetNotAuthorized", err)
	}

	// Restoring a revoked tenant grant bumps scope_grant_epoch monotonically,
	// so the pre-revocation attempt MUST stay denied (never resurrected).
	if _, err := admin.ExecContext(ctx, `UPDATE tenant_scope_grants SET tombstoned_at=NULL WHERE tenant_id='tenant-w2'`); err != nil {
		t.Fatalf("restore hosted tenant grant: %v", err)
	}
	if _, err := resolver(ctx, hostedClaim); !errors.Is(err, scannerimage.ErrTargetNotAuthorized) {
		t.Fatalf("pre-revocation attempt after grant restore = %v, want ErrTargetNotAuthorized", err)
	}

	// 8. Fresh hosted tenant proves scanner_authority_epochs disable denies lookup,
	// and re-enabling bumps scanner_instance_epoch monotonically so stale attempts stay denied.
	mustSeedHostedTenantGrant(t, ctx, admin, now, "tenant-w3", "ws-w3", "kubernetes://prod", "workload", "policy-w3")
	hostedReq3 := vulnconfig.RunningImageDiscoveryRequest{
		ScannerCollectorInstanceID: scannerInst.InstanceID,
		AuthorizationNamespace:     vulnconfig.ScannerAuthorizationHosted,
		TenantID:                   "tenant-w3", WorkspaceID: "ws-w3",
		SubjectClass: "workload", PolicyRevisionHash: "policy-w3",
		DiscoveryPolicyRevision: 1, Limit: 10,
		ExpectedRolePolicyRevision: liveProofPolicyRevision,
		ExpectedDatabaseIdentity:   liveProofDatabaseIdentity,
	}
	hPage3, err := coordStore.ListAuthorizedRunningImageObservationsPage(ctx, hostedReq3, authority)
	if err != nil || len(hPage3.Candidates) != 1 {
		t.Fatalf("hosted discovery w3: err=%v candidates=%d", err, len(hPage3.Candidates))
	}
	hRun3, hItems3, hTargets3, _, err := (derivedscanner.WorkPlanner{}).PlanDerivedImageWork(ctx, derivedscanner.DerivedImagePlanRequest{
		Instance: scannerInst, ObservedAt: now, PlanKey: "derived-13319-hosted-w3-v1",
		AuthorizationNamespace: vulnconfig.ScannerAuthorizationHosted,
		TenantID:               "tenant-w3", WorkspaceID: "ws-w3",
		SubjectClass: "workload", PolicyRevisionHash: "policy-w3",
		Candidates: hPage3.Candidates,
	})
	if err != nil || len(hItems3) != 1 {
		t.Fatalf("PlanDerivedImageWork(hosted w3): err=%v items=%d", err, len(hItems3))
	}
	hPrep3, err := coordStore.PreparePage(ctx, hRun3, hItems3, hTargets3, hostedReq3, authority, hPage3.ExpectedCursor, hPage3.NextCursor, nil)
	if err != nil || len(hPrep3.EligibleItems) != 1 {
		t.Fatalf("PreparePage(hosted w3) = eligible:%d err:%v", len(hPrep3.EligibleItems), err)
	}
	hostedClaim3 := hPrep3.EligibleItems[0]
	hostedClaim3.CurrentClaimID = "claim-hosted-3"
	hostedClaim3.CurrentFencingToken = 1
	hostedClaim3.CurrentOwnerID = "worker-hosted-3"
	if _, err := resolver(ctx, hostedClaim3); err != nil {
		t.Fatalf("hosted w3 lookup before scanner disable: %v", err)
	}
	if err := coordStore.SyncInstanceAuthorityEpochs(ctx, liveProofPolicyRevision, liveProofDatabaseIdentity, []scannerimage.InstanceEpochState{
		{InstanceID: scannerInst.InstanceID, Active: false},
	}); err != nil {
		t.Fatalf("disable scanner epoch: %v", err)
	}
	if _, err := resolver(ctx, hostedClaim3); !errors.Is(err, scannerimage.ErrTargetNotAuthorized) {
		t.Fatalf("lookup after scanner epoch disable = %v, want ErrTargetNotAuthorized", err)
	}
	if err := coordStore.SyncInstanceAuthorityEpochs(ctx, liveProofPolicyRevision, liveProofDatabaseIdentity, []scannerimage.InstanceEpochState{
		{InstanceID: scannerInst.InstanceID, Active: true},
	}); err != nil {
		t.Fatalf("reenable scanner epoch: %v", err)
	}
	if _, err := resolver(ctx, hostedClaim3); !errors.Is(err, scannerimage.ErrTargetNotAuthorized) {
		t.Fatalf("lookup after scanner epoch bump = %v, want ErrTargetNotAuthorized", err)
	}

	assertZeroSplitPlaneRows()
}

func mustStageAndPublishV2(
	t *testing.T,
	ctx context.Context,
	store pgcontainerimage.RunningImageSourceStore,
	now time.Time,
	genID, digest string,
) {
	t.Helper()
	fence, err := store.StartCollection(ctx, pgcontainerimage.RunningImageCollectionStart{
		ProducerInstanceID: "k8s-prod", SourceScopeID: "kubernetes://prod",
		FreshGenerationID: genID, ProducerClass: vulnconfig.RunningImageProducerKubernetesPod,
		ObservationClass: vulnconfig.RunningImageClassRunningContainer,
		ObservedFrom:     now.Add(-time.Hour), ObservedThrough: now,
		ConsistencyClass: "observed_interval", LeaseSeconds: 300,
		PolicyRevision: liveProofPolicyRevision, DatabaseIdentity: liveProofDatabaseIdentity,
	})
	if err != nil || fence <= 0 {
		t.Fatalf("StartCollection(v2) = (%d, %v)", fence, err)
	}
	res, err := store.StagePage(ctx, sampleProducerPage(genID, fence, digest))
	if err != nil || res.Status != "accepted" {
		t.Fatalf("StagePage(v1) = (%+v, %v)", res, err)
	}
	manifest, err := pgcontainerimage.RunningImageManifestSHA256([]string{res.RequestSHA256})
	if err != nil {
		t.Fatalf("RunningImageManifestSHA256: %v", err)
	}
	epoch, err := store.PublishGeneration(ctx, pgcontainerimage.RunningImagePublication{
		ProducerInstanceID: "k8s-prod", SourceScopeID: "kubernetes://prod",
		SourceGenerationID: genID, CollectionFence: fence,
		ExpectedPages: 1, ExpectedSlots: 1, ManifestSHA256: manifest,
		PolicyRevision: liveProofPolicyRevision, DatabaseIdentity: liveProofDatabaseIdentity,
	})
	if err != nil || epoch <= 0 {
		t.Fatalf("PublishGeneration(v2) = (%d, %v)", epoch, err)
	}
}

func sampleProducerPage(genID string, fence int64, digest string) pgcontainerimage.RunningImagePage {
	return pgcontainerimage.RunningImagePage{
		ProducerInstanceID: "k8s-prod",
		SourceScopeID:      "kubernetes://prod",
		SourceGenerationID: genID,
		CollectionFence:    fence,
		DeliveryID:         "delivery-" + genID,
		PageIndex:          0,
		StartTokenSHA256:   strings.Repeat("0", 64),
		NextTokenSHA256:    strings.Repeat("0", 64),
		Terminal:           true,
		Observations: []vulnconfig.RunningImageObservation{{
			ProducerInstanceID:    "k8s-prod",
			SourceScopeID:         "kubernetes://prod",
			SourceGenerationID:    genID,
			ObjectID:              "pod-1",
			SlotID:                "c-1",
			ProducerClass:         vulnconfig.RunningImageProducerKubernetesPod,
			ObservationClass:      vulnconfig.RunningImageClassRunningContainer,
			ObservedRevision:      "rev-1",
			Registry:              "registry.example.invalid",
			Repository:            "apps/api",
			RuntimeImageReference: "registry.example.invalid/apps/api@" + digest,
			RuntimeDigest:         digest,
			RuntimeDigestKind:     vulnconfig.RunningImageDigestManifest,
			LastUpdateStatus:      "running",
		}},
		PolicyRevision:   liveProofPolicyRevision,
		DatabaseIdentity: liveProofDatabaseIdentity,
	}
}
