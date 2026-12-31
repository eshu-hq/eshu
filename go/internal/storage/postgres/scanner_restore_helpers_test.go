// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	pgcontainerimage "github.com/eshu-hq/eshu/go/internal/storage/postgres/containerimage"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	control "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

// Root live proof bindings directly into workflow/control so EXPLAIN and lock
// proofs always exercise the shipped SQL and advisory lock derivation.
var (
	workflowPlanningLockKey             = control.WorkflowPlanningLockKey
	scannerDiscoveryCandidatesQuery     = control.ScannerDiscoveryCandidatesQuery
	scannerDiscoverySkipCountsStatement = control.ScannerDiscoverySkipCountsStatement
)

// scannerCanonicalSourceProofQuery mirrors the control store's canonical
// source admission statement for the external admission proofs.
const scannerCanonicalSourceProofQuery = `
SELECT source_instance_id,source_scope_id,source_generation_id,
       source_registry,source_repository,source_runtime_ref,
       source_runtime_digest,source_runtime_digest_kind,
       source_payload_sha256,domain_config_sha256,domain_config,
       producer_principal_oid,source_activation_epoch,producer_grant_epoch,
       source_instance_epoch,tenant_epoch,workspace_epoch,scope_grant_epoch,
       registry_epoch,role_policy_revision,database_identity,
       manifest_verification_epoch
FROM eshu_security.validate_scanner_source_admission_v1(
    $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11::text[],$12,$13::uuid)`

// proveScannerSource runs the canonical source proof the admission matrix
// asserts on, returning only the authorization outcome.
func proveScannerSource(
	ctx context.Context,
	tx db.Queryer,
	item workflow.WorkItem,
	target vulnconfig.ScannerImageTarget,
	source vulnconfig.ScannerImageSourceBinding,
	request vulnconfig.RunningImageDiscoveryRequest,
) (struct{}, error) {
	if source.SourceObservationID <= 0 || source.SourceFactID != "" ||
		request.ScannerCollectorInstanceID != item.CollectorInstanceID ||
		request.AuthorizationNamespace != target.AuthorizationNamespace ||
		request.TenantID != target.TenantID ||
		request.WorkspaceID != target.WorkspaceID ||
		request.SubjectClass != target.SubjectClass ||
		request.PolicyRevisionHash != target.PolicyRevisionHash {
		return struct{}{}, control.ErrScannerTargetNotAuthorized
	}
	rows, err := tx.QueryContext(ctx, scannerCanonicalSourceProofQuery,
		source.SourceObservationID, item.CollectorInstanceID,
		string(target.AuthorizationNamespace), target.TenantID,
		target.WorkspaceID, target.SubjectClass, target.PolicyRevisionHash,
		target.AuthorizationDomain, target.ManifestDigest,
		source.ManifestVerificationID, request.LocalSourceScopeIDs,
		request.ExpectedRolePolicyRevision, request.ExpectedDatabaseIdentity)
	if err != nil {
		return struct{}{}, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, control.ErrScannerTargetNotAuthorized
	}
	return struct{}{}, nil
}

// mustStageScannerProofGeneration stages and publishes one terminal page of
// manifest observations through the producer principal and returns the
// observation IDs in intake order.
func mustStageScannerProofGeneration(t *testing.T, ctx context.Context, admin *sql.DB, source pgcontainerimage.RunningImageSourceStore,
	now time.Time, generation string, observations []vulnconfig.RunningImageObservation,
) []int64 {
	t.Helper()
	fence, err := source.StartCollection(ctx, pgcontainerimage.RunningImageCollectionStart{
		ProducerInstanceID: "source-instance", SourceScopeID: "source-scope",
		FreshGenerationID: generation, ProducerClass: vulnconfig.RunningImageProducerKubernetesPod,
		ObservationClass: vulnconfig.RunningImageClassRunningContainer,
		ObservedFrom:     now.Add(-time.Hour), ObservedThrough: now,
		ConsistencyClass: "observed_interval", LeaseSeconds: 600,
		PolicyRevision: scannerProofPolicyRevision, DatabaseIdentity: scannerProofDatabaseIdentity,
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := source.StagePage(ctx, pgcontainerimage.RunningImagePage{
		ProducerInstanceID: "source-instance", SourceScopeID: "source-scope",
		SourceGenerationID: generation, CollectionFence: fence,
		DeliveryID: "delivery-" + generation, PageIndex: 0,
		StartTokenSHA256: strings.Repeat("0", 64), NextTokenSHA256: strings.Repeat("1", 64),
		Terminal: true, Observations: observations,
		PolicyRevision: scannerProofPolicyRevision, DatabaseIdentity: scannerProofDatabaseIdentity,
	})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Status != "accepted" {
		t.Fatalf("stage page status = %q, want accepted", receipt.Status)
	}
	manifest := sha256.Sum256([]byte("0:" + receipt.RequestSHA256))
	if _, err := source.PublishGeneration(ctx, pgcontainerimage.RunningImagePublication{
		ProducerInstanceID: "source-instance", SourceScopeID: "source-scope",
		SourceGenerationID: generation, CollectionFence: fence,
		ExpectedPages: 1, ExpectedSlots: len(observations),
		ManifestSHA256: hex.EncodeToString(manifest[:]),
		PolicyRevision: scannerProofPolicyRevision, DatabaseIdentity: scannerProofDatabaseIdentity,
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := admin.QueryContext(ctx, `SELECT observation_id
		FROM scanner_running_image_observations
		WHERE producer_instance_id='source-instance' AND source_scope_id='source-scope'
		  AND source_generation_id=$1 ORDER BY observation_id`, generation)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(ids) != len(observations) {
		t.Fatalf("staged observations = %d, want %d", len(ids), len(observations))
	}
	return ids
}

func scannerProofDiscoveryRequest(instanceID string) vulnconfig.RunningImageDiscoveryRequest {
	return vulnconfig.RunningImageDiscoveryRequest{
		ScannerCollectorInstanceID: instanceID,
		AuthorizationNamespace:     vulnconfig.ScannerAuthorizationLocal,
		LocalSourceScopeIDs:        []string{"source-scope"},
		DiscoveryPolicyRevision:    1,
		ExpectedRolePolicyRevision: scannerProofPolicyRevision,
		ExpectedDatabaseIdentity:   scannerProofDatabaseIdentity,
		Limit:                      256,
	}
}
