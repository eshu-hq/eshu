// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

func openIsolatedLiveDB(t *testing.T, prefix, skipMessage string) (*sql.DB, context.Context) {
	t.Helper()
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip(skipMessage)
	}
	optIn := os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run this proof on a disposable PostgreSQL database (absent opt-in skips, never fails)")
	}
	admin, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("derive postgres administrative DSN: %v", err)
	}
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, admin, optIn, 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
		return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
	})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	_ = prefix
	return database, ctx
}

func mustWorkflowFailure(t *testing.T, db *sql.DB, workItemID string, claimID string, wantClass string, wantMessage string) {
	t.Helper()

	var itemClass sql.NullString
	var itemMessage sql.NullString
	if err := db.QueryRowContext(context.Background(), `
SELECT last_failure_class, last_failure_message
FROM workflow_work_items
WHERE work_item_id = $1
`, workItemID).Scan(&itemClass, &itemMessage); err != nil {
		t.Fatalf("query workflow work item %q failure metadata error = %v, want nil", workItemID, err)
	}
	if !itemClass.Valid || itemClass.String != wantClass {
		t.Fatalf("work item %q failure_class = %q valid=%v, want %q", workItemID, itemClass.String, itemClass.Valid, wantClass)
	}
	if !itemMessage.Valid || itemMessage.String != wantMessage {
		t.Fatalf("work item %q failure_message = %q valid=%v, want %q", workItemID, itemMessage.String, itemMessage.Valid, wantMessage)
	}

	var claimClass sql.NullString
	var claimMessage sql.NullString
	if err := db.QueryRowContext(context.Background(), `
SELECT failure_class, failure_message
FROM workflow_claims
WHERE claim_id = $1
`, claimID).Scan(&claimClass, &claimMessage); err != nil {
		t.Fatalf("query workflow claim %q failure metadata error = %v, want nil", claimID, err)
	}
	if !claimClass.Valid || claimClass.String != wantClass {
		t.Fatalf("claim %q failure_class = %q valid=%v, want %q", claimID, claimClass.String, claimClass.Valid, wantClass)
	}
	if !claimMessage.Valid || claimMessage.String != wantMessage {
		t.Fatalf("claim %q failure_message = %q valid=%v, want %q", claimID, claimMessage.String, claimMessage.Valid, wantMessage)
	}
}

// mustWorkflowStructuredFailure asserts the #7926 bounded classification
// round-trip: the operation token, HTTP status, and terminal flag written by
// FailClaimTerminal must read back from both the work item and the claim row.

func mustWorkflowVisibleAt(t *testing.T, db *sql.DB, workItemID string, want time.Time) {
	t.Helper()

	var got time.Time
	if err := db.QueryRowContext(context.Background(), `
SELECT visible_at
FROM workflow_work_items
WHERE work_item_id = $1
`, workItemID).Scan(&got); err != nil {
		t.Fatalf("query work item %q visible_at error = %v, want nil", workItemID, err)
	}
	if !got.Equal(want) {
		t.Fatalf("work item %q visible_at = %v, want %v", workItemID, got, want)
	}
}

// mustWorkflowNullStructuredFailure asserts the #10472 fallback scope: the
// store stamps only the class and message fallbacks, while a blank caller
// operation and status code keep the legacy NULL round-trip and the terminal
// flag round-trips false on both rows.

func workItemTerminalState(t *testing.T, db *sql.DB, workItemID string) (status, class string, attempt int) {
	t.Helper()

	var gotStatus sql.NullString
	var gotClass sql.NullString
	var gotAttempt int
	if err := db.QueryRowContext(context.Background(), `
SELECT status, last_failure_class, attempt_count
FROM workflow_work_items
WHERE work_item_id = $1
`, workItemID).Scan(&gotStatus, &gotClass, &gotAttempt); err != nil {
		t.Fatalf("query work item %q error = %v, want nil", workItemID, err)
	}
	if gotStatus.Valid {
		status = gotStatus.String
	}
	if gotClass.Valid {
		class = gotClass.String
	}
	return status, class, gotAttempt
}

// upsertScopeGeneration inserts one scope generation row for the
// reconciliation proofs.
func upsertScopeGeneration(ctx context.Context, database postgres.SQLDB, generation scope.ScopeGeneration) error {
	_, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, trigger_run_id, observed_at, ingested_at, status, payload)
VALUES ($1, $2, $3, $4, $5, $6, '{}'::jsonb)
ON CONFLICT (generation_id) DO NOTHING`,
		generation.GenerationID, generation.ScopeID, string(generation.TriggerKind),
		generation.ObservedAt.UTC(), generation.IngestedAt.UTC(),
		string(generation.Status))
	return err
}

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

func readScannerProofCursor(t *testing.T, ctx context.Context, admin *sql.DB, instanceID string, policyRevision int64) vulnconfig.RunningImageDiscoveryCursor {
	t.Helper()
	var cursor vulnconfig.RunningImageDiscoveryCursor
	err := admin.QueryRowContext(ctx, `SELECT version, cycle_upper_observation_id,
		after_observation_id, after_authorization_domain
		FROM scanner_image_discovery_cursors
		WHERE scanner_collector_instance_id=$1 AND authorization_namespace='local'
		  AND tenant_id='' AND workspace_id='' AND subject_class=''
		  AND policy_revision_hash='' AND discovery_policy_revision=$2`,
		instanceID, policyRevision).Scan(
		&cursor.Version, &cursor.CycleUpperObservationID,
		&cursor.AfterObservationID, &cursor.AfterAuthorizationDomain)
	switch {
	case err == nil:
	case errors.Is(err, sql.ErrNoRows):
		cursor = vulnconfig.RunningImageDiscoveryCursor{}
	default:
		t.Fatal(err)
	}
	return cursor
}
