// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #13294 disposable PostgreSQL 18 proof for split claim-plane (ADR-0001) scanner_image discovery, validate_scanner_source_admission_v2, hosted tenant-grant enforcement/revocation, two-phase cursor CAS, and record_scanner_attempt_status_v1 with zero collector_instances or workflow_* rows
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/scannerimage"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	derivedscanner "github.com/eshu-hq/eshu/go/internal/workflow/planner/scannerimage"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

const (
	liveProofDatabaseIdentity = "22222222-3333-4444-8555-666666666666"
	liveProofPolicyRevision   = int64(1)
	liveProofRolePassword     = "local-proof-only"
)

type proofRole struct {
	name string
	oid  int64
	db   *sql.DB
}

func TestScannerImageWorkflowV1CoreStoreLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DISPOSABLE"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN and ESHU_POSTGRES_DISPOSABLE=1 to run the #13294 live scannerimage Postgres proof")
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

	// Confirm zero rows exist in collector_instances or workflow_* tables
	// throughout this entire test (ADR-0001 split claim-plane invariant).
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

	producer := mustCreateProofRole(t, ctx, admin, dsn, "producer")
	coordinator := mustCreateProofRole(t, ctx, admin, dsn, "coord")
	worker := mustCreateProofRole(t, ctx, admin, dsn, "worker")
	mustGrantProofProfile(t, ctx, admin, producer, "typed-source-producer")
	mustGrantProofProfile(t, ctx, admin, coordinator, "authority-control")
	mustGrantProofProfile(t, ctx, admin, worker, "runtime-writer")
	mustSeedProofPolicy(t, ctx, admin, producer, coordinator, worker)

	now := time.Now().UTC().Truncate(time.Second)
	digest := "sha256:" + strings.Repeat("a", 64)
	mustPublishObservation(t, ctx, admin, producer.oid, now, "gen-live-1", digest)
	assertZeroSplitPlaneRows()

	coordDB := postgres.SQLDB{DB: coordinator.db}
	store := scannerimage.NewStore(coordDB, coordDB)
	workerStore := scannerimage.NewStore(postgres.SQLDB{DB: worker.db}, postgres.SQLDB{DB: worker.db})
	authority := scannerimage.InstanceAuthority{
		EnabledProducers:    []string{"kubernetes_live:k8s-prod"},
		RegistryDomainsJSON: []byte(`[{"authorization_domain":"ecr-prod","registry":"registry.example.invalid","base_url":"https://registry.example.invalid"}]`),
	}
	scannerInst := workflow.CollectorInstance{
		InstanceID: "scanner-image-live", CollectorKind: scope.CollectorScannerWorker,
		Mode: workflow.CollectorModeScheduled, Enabled: true, ClaimsEnabled: true,
		Configuration:  `{"analyzer":"image_unpacking","derive_from_running_images":true,"registry_domains":[{"authorization_domain":"ecr-prod","registry":"registry.example.invalid","base_url":"https://registry.example.invalid"}]}`,
		LastObservedAt: now, CreatedAt: now, UpdatedAt: now,
	}

	// 0. Absent collector_instance scanner_authority_epochs must fail closed
	// (no fabricated epoch-1 fallback), then SyncInstanceAuthorityEpochs enables them.
	localReq := vulnconfig.RunningImageDiscoveryRequest{
		ScannerCollectorInstanceID: scannerInst.InstanceID,
		AuthorizationNamespace:     vulnconfig.ScannerAuthorizationLocal,
		DiscoveryPolicyRevision:    1,
		LocalSourceScopeIDs:        []string{"kubernetes://prod"},
		Limit:                      10,
		ExpectedRolePolicyRevision: liveProofPolicyRevision,
		ExpectedDatabaseIdentity:   liveProofDatabaseIdentity,
	}
	page0, err := store.ListAuthorizedRunningImageObservationsPage(ctx, localReq, authority)
	if err != nil || len(page0.Candidates) != 1 {
		t.Fatalf("initial discovery page: err=%v candidates=%d", err, len(page0.Candidates))
	}
	run0, items0, targets0, _, err := (derivedscanner.WorkPlanner{}).PlanDerivedImageWork(ctx, derivedscanner.DerivedImagePlanRequest{
		Instance: scannerInst, ObservedAt: now, PlanKey: "derived-live-no-epoch",
		AuthorizationNamespace: vulnconfig.ScannerAuthorizationLocal, Candidates: page0.Candidates,
	})
	if err != nil {
		t.Fatalf("PlanDerivedImageWork(no epoch): %v", err)
	}
	prepNoEpoch, err := store.PreparePage(ctx, run0, items0, targets0, localReq, authority, page0.ExpectedCursor, page0.NextCursor, nil)
	if err != nil || len(prepNoEpoch.EligibleItems) != 0 || prepNoEpoch.AdmissionSkipped["derived_target_admission_unauthorized"]["ecr-prod"] != 1 {
		t.Fatalf("absent epoch PreparePage = err:%v eligible:%d skipped:%+v, want fail-closed", err, len(prepNoEpoch.EligibleItems), prepNoEpoch.AdmissionSkipped)
	}

	// Sync active collector_instance epochs via sync_scanner_instance_authority_epoch_v1.
	if err := store.SyncInstanceAuthorityEpochs(ctx, liveProofPolicyRevision, liveProofDatabaseIdentity, []scannerimage.InstanceEpochState{
		{InstanceID: "k8s-prod", Active: true},
		{InstanceID: scannerInst.InstanceID, Active: true},
	}); err != nil {
		t.Fatalf("SyncInstanceAuthorityEpochs(active): %v", err)
	}

	// 1. Local mode: discover -> plan -> PreparePage (Phase A) -> AdvanceCursor (Phase C).
	page, err := store.ListAuthorizedRunningImageObservationsPage(ctx, localReq, authority)
	if err != nil {
		t.Fatalf("ListAuthorizedRunningImageObservationsPage(local): %v", err)
	}
	if len(page.Candidates) != 1 || page.ExpectedCursor.Version != 1 || page.NextCursor.Version != 2 {
		t.Fatalf("unexpected local discovery page: candidates=%d cursor=%d->%d",
			len(page.Candidates), page.ExpectedCursor.Version, page.NextCursor.Version)
	}

	run, items, targets, _, err := (derivedscanner.WorkPlanner{}).PlanDerivedImageWork(ctx, derivedscanner.DerivedImagePlanRequest{
		Instance:               scannerInst,
		ObservedAt:             now,
		PlanKey:                "derived-live-r1-v1",
		AuthorizationNamespace: vulnconfig.ScannerAuthorizationLocal,
		Candidates:             page.Candidates,
	})
	if err != nil || len(items) != 1 || len(targets) != 1 {
		t.Fatalf("PlanDerivedImageWork(local): err=%v items=%d targets=%d", err, len(items), len(targets))
	}

	prep, err := store.PreparePage(ctx, run, items, targets, localReq, authority, page.ExpectedCursor, page.NextCursor, nil)
	if err != nil {
		t.Fatalf("PreparePage(local): %v", err)
	}
	if len(prep.EligibleItems) != 1 || prep.CursorAdvanced {
		t.Fatalf("PreparePage(local) = eligible:%d advanced:%v, want 1 / false", len(prep.EligibleItems), prep.CursorAdvanced)
	}

	// ListPendingAttempts exposes the pending attempt and its durable run_id using core-only tables.
	pending, err := store.ListPendingAttempts(ctx, "", 10)
	if err != nil || len(pending) != 1 || pending[0].WorkItemID != items[0].WorkItemID || pending[0].RunID != run.RunID || pending[0].CreatedAt.IsZero() || pending[0].HasScanResult {
		t.Fatalf("ListPendingAttempts = (%+v, %v), want 1 pending attempt with run_id=%q", pending, err, run.RunID)
	}

	// Phase C cursor CAS advances v1 -> v2; a duplicate CAS returns ErrCursorAdvanced.
	if err := store.AdvanceCursor(ctx, localReq, page.ExpectedCursor, page.NextCursor); err != nil {
		t.Fatalf("AdvanceCursor(local): %v", err)
	}
	if err := store.AdvanceCursor(ctx, localReq, page.ExpectedCursor, page.NextCursor); !errors.Is(err, scannerimage.ErrCursorAdvanced) {
		t.Fatalf("duplicate AdvanceCursor = %v, want ErrCursorAdvanced", err)
	}

	// Mark attempt failed_terminal via record_scanner_attempt_status_v1; verify
	// monotonic terminal guard blocks regression back to claimed.
	updated, err := workerStore.RecordAttemptStatus(ctx, items[0].WorkItemID, "failed_terminal", liveProofPolicyRevision, liveProofDatabaseIdentity)
	if err != nil || !updated {
		t.Fatalf("RecordAttemptStatus(failed_terminal) = (%v, %v), want (true, nil)", updated, err)
	}
	regressed, err := workerStore.RecordAttemptStatus(ctx, items[0].WorkItemID, "claimed", liveProofPolicyRevision, liveProofDatabaseIdentity)
	if err != nil || regressed {
		t.Fatalf("terminal regression RecordAttemptStatus(claimed) = (%v, %v), want (false, nil)", regressed, err)
	}

	// Next cycle suppresses the already-terminal binding and advances cursor v2 -> v3 in Phase A.
	page2, err := store.ListAuthorizedRunningImageObservationsPage(ctx, localReq, authority)
	if err != nil || page2.ExpectedCursor.Version != 2 {
		t.Fatalf("second discovery page: err=%v cursor=%d", err, page2.ExpectedCursor.Version)
	}
	run2, items2, targets2, _, err := (derivedscanner.WorkPlanner{}).PlanDerivedImageWork(ctx, derivedscanner.DerivedImagePlanRequest{
		Instance: scannerInst, ObservedAt: now.Add(2 * time.Minute), PlanKey: "derived-live-r1-v1",
		AuthorizationNamespace: vulnconfig.ScannerAuthorizationLocal, Candidates: page2.Candidates,
	})
	if err != nil {
		t.Fatalf("PlanDerivedImageWork(second): %v", err)
	}
	prep2, err := store.PreparePage(ctx, run2, items2, targets2, localReq, authority, page2.ExpectedCursor, page2.NextCursor, nil)
	if err != nil || len(prep2.EligibleItems) != 0 || !prep2.CursorAdvanced {
		t.Fatalf("second PreparePage = err:%v eligible:%d advanced:%v, want nil / 0 / true", err, len(prep2.EligibleItems), prep2.CursorAdvanced)
	}

	// 2. Hosted mode positive admission: active tenant_scope_grants admits work,
	// advances cursor via CAS, and RecordAttemptStatus("completed") stamps completed_at.
	mustSeedHostedTenantGrant(t, ctx, admin, now, "tenant-ok", "ws-ok", "kubernetes://prod", "workload", "policy-ok-1")
	hostedOKReq := vulnconfig.RunningImageDiscoveryRequest{
		ScannerCollectorInstanceID: scannerInst.InstanceID,
		AuthorizationNamespace:     vulnconfig.ScannerAuthorizationHosted,
		TenantID:                   "tenant-ok",
		WorkspaceID:                "ws-ok",
		SubjectClass:               "workload",
		PolicyRevisionHash:         "policy-ok-1",
		DiscoveryPolicyRevision:    1,
		Limit:                      10,
		ExpectedRolePolicyRevision: liveProofPolicyRevision,
		ExpectedDatabaseIdentity:   liveProofDatabaseIdentity,
	}
	okPage, err := store.ListAuthorizedRunningImageObservationsPage(ctx, hostedOKReq, authority)
	if err != nil || len(okPage.Candidates) != 1 {
		t.Fatalf("hosted positive discovery: err=%v candidates=%d", err, len(okPage.Candidates))
	}
	okRun, okItems, okTargets, _, err := (derivedscanner.WorkPlanner{}).PlanDerivedImageWork(ctx, derivedscanner.DerivedImagePlanRequest{
		Instance: scannerInst, ObservedAt: now, PlanKey: "derived-hosted-ok-r1-v0",
		AuthorizationNamespace: vulnconfig.ScannerAuthorizationHosted,
		TenantID:               "tenant-ok", WorkspaceID: "ws-ok",
		SubjectClass: "workload", PolicyRevisionHash: "policy-ok-1",
		Candidates: okPage.Candidates,
	})
	if err != nil || len(okItems) != 1 {
		t.Fatalf("PlanDerivedImageWork(hosted ok): err=%v items=%d", err, len(okItems))
	}
	okPrep, err := store.PreparePage(ctx, okRun, okItems, okTargets, hostedOKReq, authority, okPage.ExpectedCursor, okPage.NextCursor, nil)
	if err != nil || len(okPrep.EligibleItems) != 1 || okPrep.CursorAdvanced {
		t.Fatalf("PreparePage(hosted ok) = err:%v eligible:%d advanced:%v", err, len(okPrep.EligibleItems), okPrep.CursorAdvanced)
	}
	if err := store.AdvanceCursor(ctx, hostedOKReq, okPage.ExpectedCursor, okPage.NextCursor); err != nil {
		t.Fatalf("AdvanceCursor(hosted ok): %v", err)
	}
	completed, err := workerStore.RecordAttemptStatus(ctx, okItems[0].WorkItemID, "completed", liveProofPolicyRevision, liveProofDatabaseIdentity)
	if err != nil || !completed {
		t.Fatalf("RecordAttemptStatus(completed) = (%v, %v), want (true, nil)", completed, err)
	}
	var completedCount int
	if err := admin.QueryRowContext(ctx, `SELECT count(*) FROM scanner_image_targets WHERE scan_scope_id=$1 AND completed_at IS NOT NULL`, okTargets[0].ScanTargetID).Scan(&completedCount); err != nil || completedCount != 1 {
		t.Fatalf("expected scanner_image_targets.completed_at set, count=%d err=%v", completedCount, err)
	}

	// 3. Hosted mode grant revocation: tombstoning tenant_scope_grants between discovery
	// and admission fails closed via validate_scanner_source_admission_v2.
	mustSeedHostedTenantGrant(t, ctx, admin, now, "tenant-live", "ws-live", "kubernetes://prod", "workload", "policy-live-1")
	hostedReq := vulnconfig.RunningImageDiscoveryRequest{
		ScannerCollectorInstanceID: scannerInst.InstanceID,
		AuthorizationNamespace:     vulnconfig.ScannerAuthorizationHosted,
		TenantID:                   "tenant-live",
		WorkspaceID:                "ws-live",
		SubjectClass:               "workload",
		PolicyRevisionHash:         "policy-live-1",
		DiscoveryPolicyRevision:    1,
		Limit:                      10,
		ExpectedRolePolicyRevision: liveProofPolicyRevision,
		ExpectedDatabaseIdentity:   liveProofDatabaseIdentity,
	}
	hPage, err := store.ListAuthorizedRunningImageObservationsPage(ctx, hostedReq, authority)
	if err != nil || len(hPage.Candidates) != 1 {
		t.Fatalf("hosted discovery page: err=%v candidates=%d", err, len(hPage.Candidates))
	}
	hRun, hItems, hTargets, _, err := (derivedscanner.WorkPlanner{}).PlanDerivedImageWork(ctx, derivedscanner.DerivedImagePlanRequest{
		Instance: scannerInst, ObservedAt: now, PlanKey: "derived-hosted-r1-v0",
		AuthorizationNamespace: vulnconfig.ScannerAuthorizationHosted,
		TenantID:               "tenant-live", WorkspaceID: "ws-live",
		SubjectClass: "workload", PolicyRevisionHash: "policy-live-1",
		Candidates: hPage.Candidates,
	})
	if err != nil {
		t.Fatalf("PlanDerivedImageWork(hosted): %v", err)
	}
	// Revoke tenant_scope_grants between discovery and admission -> validate_scanner_source_admission_v2 returns no rows (skip + cursor advance).
	if _, err := admin.ExecContext(ctx, `UPDATE tenant_scope_grants SET tombstoned_at=NOW() WHERE tenant_id='tenant-live'`); err != nil {
		t.Fatalf("revoke tenant_scope_grants: %v", err)
	}
	hPrep, err := store.PreparePage(ctx, hRun, hItems, hTargets, hostedReq, authority, hPage.ExpectedCursor, hPage.NextCursor, nil)
	if err != nil {
		t.Fatalf("PreparePage(hosted revoked): %v", err)
	}
	if len(hPrep.EligibleItems) != 0 || !hPrep.CursorAdvanced || hPrep.AdmissionSkipped["derived_target_admission_unauthorized"]["ecr-prod"] != 1 {
		t.Fatalf("hosted revoked PreparePage = eligible:%d advanced:%v skipped:%+v, want 0/true/1",
			len(hPrep.EligibleItems), hPrep.CursorAdvanced, hPrep.AdmissionSkipped)
	}
	assertZeroSplitPlaneRows()
}

func mustCreateProofRole(t *testing.T, ctx context.Context, admin *sql.DB, baseDSN, suffix string) *proofRole {
	t.Helper()
	name := fmt.Sprintf("scanner_v1_proof_%s_%d", suffix, time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, `CREATE ROLE "`+name+`" LOGIN PASSWORD '`+liveProofRolePassword+`'`); err != nil {
		t.Fatal(err)
	}
	var oid int64
	if err := admin.QueryRowContext(ctx, `SELECT oid::bigint FROM pg_roles WHERE rolname=$1`, name).Scan(&oid); err != nil {
		t.Fatal(err)
	}
	var currentDB string
	if err := admin.QueryRowContext(ctx, `SELECT current_database()`).Scan(&currentDB); err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatal(err)
	}
	parsed.User = url.UserPassword(name, liveProofRolePassword)
	parsed.Path = "/" + currentDB
	pool, err := sql.Open("pgx", parsed.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.ExecContext(ctx, `GRANT CONNECT ON DATABASE "`+currentDB+`" TO "`+name+`"`); err != nil {
		_ = pool.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = pool.Close()
		_, _ = admin.ExecContext(context.Background(), `DROP ROLE IF EXISTS "`+name+`"`)
	})
	return &proofRole{name: name, oid: oid, db: pool}
}

func mustGrantProofProfile(t *testing.T, ctx context.Context, admin *sql.DB, role *proofRole, profile string) {
	t.Helper()
	quoted := `"` + role.name + `"`
	rows, err := admin.QueryContext(ctx, `SELECT object_kind, object_identity, privilege_name
		FROM eshu_security.role_acl_inventory
		WHERE inventory_version=1 AND profile=$1 AND required AND object_kind<>'table_owner'`, profile)
	if err != nil {
		t.Fatal(err)
	}
	type grantItem struct{ kind, id, priv string }
	var items []grantItem
	for rows.Next() {
		var g grantItem
		if err := rows.Scan(&g.kind, &g.id, &g.priv); err != nil {
			_ = rows.Close()
			t.Fatal(err)
		}
		items = append(items, g)
	}
	_ = rows.Close()
	for _, g := range items {
		var stmt string
		switch g.kind {
		case "table":
			stmt = `GRANT ` + g.priv + ` ON TABLE ` + g.id + ` TO ` + quoted
		case "function":
			stmt = `GRANT ` + g.priv + ` ON FUNCTION ` + g.id + ` TO ` + quoted
		case "schema":
			stmt = `GRANT ` + g.priv + ` ON SCHEMA ` + g.id + ` TO ` + quoted
		}
		if stmt != "" {
			if _, err := admin.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("grant %s on %s: %v", g.priv, g.id, err)
			}
		}
	}
	if profile == "authority-control" {
		if _, err := admin.ExecContext(ctx, `GRANT SELECT ON tenants,workspaces,tenant_scope_grants,scanner_image_discovery_cursors,scanner_image_targets,scanner_image_target_sources,scanner_image_target_attempts,scanner_image_scan_results TO `+quoted); err != nil {
			t.Fatal(err)
		}
		if _, err := admin.ExecContext(ctx, `GRANT INSERT,UPDATE ON scanner_image_targets,scanner_image_target_sources,scanner_image_target_attempts TO `+quoted); err != nil {
			t.Fatal(err)
		}
	}
}

func mustSeedProofPolicy(t *testing.T, ctx context.Context, admin *sql.DB, producer, coordinator, worker *proofRole) {
	t.Helper()
	if _, err := admin.ExecContext(ctx, `INSERT INTO eshu_security.role_policy_state
		(policy_revision, database_oid, database_identity, system_identifier,
		 inventory_version, owner_role_oid, authority_epoch, active)
		SELECT $1, (SELECT oid FROM pg_database WHERE datname=current_database()), $2,
		 (SELECT system_identifier FROM pg_control_system()), 1,
		 (SELECT oid FROM pg_roles WHERE rolname=current_user), 1, TRUE`,
		liveProofPolicyRevision, liveProofDatabaseIdentity); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		r                     *proofRole
		workload, route, prof string
	}{
		{producer, "scanner-producer", "producer", "typed-source-producer"},
		{coordinator, "workflow-coordinator", "control", "authority-control"},
		{worker, "scanner-worker", "writer", "runtime-writer"},
	} {
		if _, err := admin.ExecContext(ctx, `INSERT INTO eshu_security.role_contracts
			(contract_id, policy_revision, workload_class, connection_route, profile,
			 session_role_oid, effective_role_oid, enabled)
			VALUES ($1,$2,$3,$4,$5,$6,$6,TRUE)`,
			"v1-proof-"+c.prof, liveProofPolicyRevision, c.workload, c.route, c.prof, c.r.oid); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := admin.ExecContext(ctx, `INSERT INTO scanner_running_image_producer_grants
		(principal_oid, producer_instance_id, source_scope_id, producer_class,
		 observation_class, contract_version, active)
		VALUES ($1,'k8s-prod','kubernetes://prod','kubernetes_pod','running_container',1,TRUE)`,
		producer.oid); err != nil {
		t.Fatal(err)
	}
}

func mustPublishObservation(t *testing.T, ctx context.Context, admin *sql.DB, producerOID int64, now time.Time, gen, digest string) {
	t.Helper()
	var grantEpoch int64
	if err := admin.QueryRowContext(ctx, `SELECT grant_epoch FROM scanner_running_image_producer_grants
		WHERE principal_oid=$1 AND producer_instance_id='k8s-prod' AND source_scope_id='kubernetes://prod'`, producerOID).Scan(&grantEpoch); err != nil {
		t.Fatal(err)
	}
	payloadHash := sha256.Sum256([]byte("obs:" + gen + ":" + digest))
	hashHex := hex.EncodeToString(payloadHash[:])
	if _, err := admin.ExecContext(ctx, `INSERT INTO scanner_running_image_generations
		(producer_instance_id,source_scope_id,source_generation_id,principal_oid,
		 collection_fence,producer_grant_epoch,producer_class,observation_class,
		 status,observed_from,observed_through,consistency_class,expected_pages,
		 expected_slots,manifest_sha256,publication_epoch)
		VALUES ('k8s-prod','kubernetes://prod',$1,$2,1,$3,'kubernetes_pod','running_container',
		        'published',$4,$5,'observed_interval',1,1,$6,1)`,
		gen, producerOID, grantEpoch, now.Add(-time.Hour), now, hashHex); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.ExecContext(ctx, `INSERT INTO scanner_running_image_delivery_receipts
		(producer_instance_id,source_scope_id,source_generation_id,delivery_id,request_sha256)
		VALUES ('k8s-prod','kubernetes://prod',$1,'delivery-1',$2)`, gen, hashHex); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.ExecContext(ctx, `INSERT INTO scanner_running_image_observations
		(producer_instance_id,source_scope_id,source_generation_id,delivery_id,
		 object_id,slot_id,producer_class,observation_class,observed_revision,
		 registry,repository,runtime_image_reference,runtime_digest,
		 runtime_digest_kind,payload_sha256)
		VALUES ('k8s-prod','kubernetes://prod',$1,'delivery-1',
		        'pod-1','c-1','kubernetes_pod','running_container','rev-1',
		        'registry.example.invalid','apps/api',$2,$3,'manifest',$4)`,
		gen, "registry.example.invalid/apps/api@"+digest, digest, hashHex); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.ExecContext(ctx, `INSERT INTO scanner_running_image_active_scopes
		(producer_instance_id,source_scope_id,published_generation_id,active,published_at)
		VALUES ('k8s-prod','kubernetes://prod',$1,TRUE,$2)`, gen, now); err != nil {
		t.Fatal(err)
	}
}

func mustSeedHostedTenantGrant(t *testing.T, ctx context.Context, admin *sql.DB, now time.Time, tenantID, workspaceID, scopeID, subjectClass, policyHash string) {
	t.Helper()
	if _, err := admin.ExecContext(ctx, `INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status)
		VALUES ($1,'kubernetes','kubernetes_live',$1,'kubernetes_live',$1,$2,$2,'active')
		ON CONFLICT (scope_id) DO NOTHING`, scopeID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.ExecContext(ctx, `INSERT INTO tenants (tenant_id, status, policy_revision_hash, created_at, updated_at)
		VALUES ($1,'active',$2,$3,$3)`, tenantID, policyHash, now); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.ExecContext(ctx, `INSERT INTO workspaces (tenant_id, workspace_id, status, policy_revision_hash, created_at, updated_at)
		VALUES ($1,$2,'active',$3,$4,$4)`, tenantID, workspaceID, policyHash, now); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.ExecContext(ctx, `INSERT INTO tenant_scope_grants (tenant_id, workspace_id, scope_id, subject_class, grant_source, policy_revision_hash, effective_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,'operator',$5,$6,$6,$6)`, tenantID, workspaceID, scopeID, subjectClass, policyHash, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
}
