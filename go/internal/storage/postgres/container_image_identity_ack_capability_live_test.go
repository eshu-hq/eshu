// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const legacyContainerImageIdentityAckQuery = `
UPDATE fact_work_items
SET status = 'succeeded',
    lease_owner = NULL,
    claim_until = NULL,
    visible_at = NULL,
    updated_at = $1,
    failure_class = NULL,
    failure_message = NULL,
    failure_details = NULL
WHERE work_item_id = $2
  AND stage = 'reducer'
  AND lease_owner = $3
  AND status IN ('claimed', 'running')
`

func TestContainerImageIdentityAckAttemptFenceMixedVersionLive(t *testing.T) {
	db := openContainerImageIdentityPre529DMLProofDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	// Live clock: the ACK fence requires claim_until > clock_timestamp(),
	// so a fixed seed date rots into permanent fence rejections.
	now := time.Now().UTC().Truncate(time.Microsecond)

	const (
		scopeMarkedSingle  = "repository:5854-ack-marked-single"
		scopeUnmarked      = "repository:5854-ack-before-marker"
		scopeMarkedBatch   = "repository:5854-ack-marked-batch"
		scopeUnmarkedBatch = "repository:5854-ack-unmarked-batch"
		scopeReclaim       = "repository:5854-ack-reclaim"
		scopeLegacyV2      = "repository:5854-ack-legacy-v2"
		legacyOwner        = "legacy-reducer-5854"
		capableOwner       = "capable-reducer-5854"
		markedSingle       = "generation:5854-ack-marked-single"
		unmarked           = "generation:5854-ack-before-marker"
		markedBatch        = "generation:5854-ack-marked-batch"
		unmarkedBatch      = "generation:5854-ack-unmarked-batch"
		reclaimGen         = "generation:5854-ack-reclaim"
		legacyV2Gen        = "generation:5854-ack-legacy-v2"
	)
	for _, fixture := range []struct {
		scopeID      string
		generationID string
	}{
		{scopeMarkedSingle, markedSingle},
		{scopeUnmarked, unmarked},
		{scopeMarkedBatch, markedBatch},
		{scopeUnmarkedBatch, unmarkedBatch},
		{scopeReclaim, reclaimGen},
		{scopeLegacyV2, legacyV2Gen},
	} {
		seedContainerImageIdentityAckScope(t, ctx, db, fixture.scopeID)
		seedContainerImageIdentityAckGeneration(
			t,
			ctx,
			db,
			fixture.scopeID,
			fixture.generationID,
		)
	}

	seedContainerImageIdentityAckWorkItem(
		t, ctx, db, "ack-5854-marked-single", scopeMarkedSingle, markedSingle,
		legacyOwner, now.Add(time.Minute), now,
	)
	insertContainerImageIdentityCutoverMarker(t, ctx, db, scopeMarkedSingle, markedSingle)
	// The replacement guard must also preserve an existing marker without
	// advancing either claim latch a second time.
	insertContainerImageIdentityCutoverMarker(t, ctx, db, scopeMarkedSingle, markedSingle)

	seedContainerImageIdentityAckWorkItem(
		t, ctx, db, "ack-5854-legacy-v2", scopeLegacyV2, legacyV2Gen,
		legacyOwner, now.Add(time.Minute), now,
	)
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET container_image_identity_v3_required = FALSE,
    container_image_identity_v3_authorized_status = ''
WHERE work_item_id = 'ack-5854-legacy-v2'
`); err != nil {
		t.Fatalf("mark synthetic legacy-v2 attempt: %v", err)
	}
	insertContainerImageIdentityCutoverMarker(t, ctx, db, scopeLegacyV2, legacyV2Gen)
	var legacyV2Status, legacyV2V3Authorized string
	var legacyV2V3Required bool
	if err := db.QueryRowContext(ctx, `
SELECT status, container_image_identity_v3_required,
       container_image_identity_v3_authorized_status
FROM fact_work_items
WHERE work_item_id = 'ack-5854-legacy-v2'
`).Scan(&legacyV2Status, &legacyV2V3Required, &legacyV2V3Authorized); err != nil {
		t.Fatalf("read synthetic legacy-v2 attempt: %v", err)
	}
	if legacyV2Status != "running" || legacyV2V3Required || legacyV2V3Authorized != "" {
		t.Fatalf(
			"legacy-v2 marker state = %q required=%t authorized=%q, want running/false/empty",
			legacyV2Status,
			legacyV2V3Required,
			legacyV2V3Authorized,
		)
	}
	insertContainerImageIdentityV2Fact(t, ctx, db, scopeMarkedSingle, markedSingle, "single")
	_, err := db.ExecContext(
		ctx,
		containerImageIdentityAckLegacyFactInsertSQL("single"),
		scopeMarkedSingle,
		markedSingle,
	)
	var legacySQLState interface{ SQLState() string }
	if !errors.As(err, &legacySQLState) || legacySQLState.SQLState() != "55000" {
		t.Fatalf("post-cutover legacy fact error = %v, want SQLSTATE 55000", err)
	}
	legacyResult, legacyErr := db.ExecContext(
		ctx,
		legacyContainerImageIdentityAckQuery,
		now,
		"ack-5854-marked-single",
		legacyOwner,
	)
	assertContainerImageIdentityLegacyAckFenced(
		t, ctx, db, "ack-5854-marked-single", legacyResult, legacyErr, 1, "pending", "",
	)
	assertContainerImageIdentityAckFactCount(
		t, ctx, db, scopeMarkedSingle, markedSingle, "image_ref_v2", 1,
	)
	capableQueue := ReducerQueue{
		database:      SQLDB{DB: db},
		LeaseOwner:    capableOwner,
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now },
	}
	// The fence cleared the lease, so the capable owner claims the fenced
	// row through the queue instead of a hand-built intent.
	markedSingleClaim, ok, err := capableQueue.Claim(ctx)
	if err != nil || !ok || markedSingleClaim.IntentID != "ack-5854-marked-single" {
		t.Fatalf("claim fenced marked single = %+v ok=%t err=%v", markedSingleClaim, ok, err)
	}
	if err := capableQueue.Ack(ctx, markedSingleClaim, reducercontract.Result{}); err != nil {
		t.Fatalf("capable single ACK: %v", err)
	}
	assertContainerImageIdentityAckWorkItemState(
		t, ctx, db, "ack-5854-marked-single", "succeeded", "",
	)

	seedContainerImageIdentityAckWorkItem(
		t, ctx, db, "ack-5854-before-marker", scopeUnmarked, unmarked,
		legacyOwner, now.Add(time.Minute), now,
	)
	result, err := db.ExecContext(
		ctx,
		containerImageIdentityAckLegacyFactInsertSQL("before-marker"),
		scopeUnmarked,
		unmarked,
	)
	if err != nil {
		t.Fatalf("pre-cutover legacy fact insert: %v", err)
	}
	assertContainerImageIdentityAckRowsAffected(t, result, 1)
	legacyResult, legacyErr = db.ExecContext(
		ctx,
		legacyContainerImageIdentityAckQuery,
		now,
		"ack-5854-before-marker",
		legacyOwner,
	)
	// Pre-marker rows carry no v2 requirement, so the fence resets the
	// authorized status to empty rather than pending.
	assertContainerImageIdentityLegacyAckFenced(
		t, ctx, db, "ack-5854-before-marker", legacyResult, legacyErr, 1, "", "",
	)
	preCutover, ok, err := capableQueue.Claim(ctx)
	if err != nil || !ok || preCutover.IntentID != "ack-5854-before-marker" {
		t.Fatalf("claim fenced pre-cutover = %+v ok=%t err=%v", preCutover, ok, err)
	}
	if err := capableQueue.Ack(ctx, preCutover, reducercontract.Result{}); err != nil {
		t.Fatalf("capable pre-cutover ACK: %v", err)
	}
	reopened, err := capableQueue.ReopenSucceeded(
		ctx,
		"ack-5854-before-marker",
		telemetry.RequeueReasonMaintenanceReopen,
	)
	if err != nil || !reopened {
		t.Fatalf("reopen pre-cutover legacy success = %t, %v", reopened, err)
	}
	current, ok, err := capableQueue.Claim(ctx)
	if err != nil || !ok || current.IntentID != "ack-5854-before-marker" ||
		current.ClaimEpoch != 3 {
		t.Fatalf("claim pre-cutover legacy success = %+v ok=%t err=%v", current, ok, err)
	}
	completeContainerImageIdentityAckCutover(
		t, ctx, db, scopeUnmarked, unmarked, "before-marker",
	)
	assertContainerImageIdentityAckFactCount(
		t, ctx, db, scopeUnmarked, unmarked, "", 0,
	)
	assertContainerImageIdentityAckFactCount(
		t, ctx, db, scopeUnmarked, unmarked, "image_ref_v2", 1,
	)

	seedContainerImageIdentityAckWorkItem(
		t, ctx, db, "ack-5854-batch-marked", scopeMarkedBatch, markedBatch,
		legacyOwner, now.Add(time.Minute), now,
	)
	seedContainerImageIdentityAckWorkItem(
		t, ctx, db, "ack-5854-batch-unmarked", scopeUnmarkedBatch, unmarkedBatch,
		legacyOwner, now.Add(time.Minute), now,
	)
	insertContainerImageIdentityCutoverMarker(t, ctx, db, scopeMarkedBatch, markedBatch)
	legacyResult, legacyErr = db.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'succeeded',
    lease_owner = NULL,
    claim_until = NULL,
    updated_at = $1
WHERE work_item_id IN ($2, $3)
  AND stage = 'reducer'
  AND lease_owner = $4
  AND status IN ('claimed', 'running')
`, now, "ack-5854-batch-marked", "ack-5854-batch-unmarked", legacyOwner)
	if legacyErr != nil {
		t.Fatalf("mixed batch legacy ACK error = %v, want fenced success", legacyErr)
	}
	assertContainerImageIdentityAckRowsAffected(t, legacyResult, 2)
	assertContainerImageIdentityWorkItemFenced(
		t, ctx, db, "ack-5854-batch-marked", 1, "pending", "",
	)
	assertContainerImageIdentityWorkItemFenced(
		t, ctx, db, "ack-5854-batch-unmarked", 1, "", "",
	)
	// The fence cleared both leases, so the capable owner claims the fenced
	// rows through the queue (either order) and completes them as a batch.
	batchIntents := make([]reducercontract.Intent, 0, 2)
	for range 2 {
		batched, ok, err := capableQueue.Claim(ctx)
		if err != nil || !ok {
			t.Fatalf("claim fenced mixed batch = %+v ok=%t err=%v", batched, ok, err)
		}
		batchIntents = append(batchIntents, batched)
	}
	if err := capableQueue.AckBatch(ctx, batchIntents, nil); err != nil {
		t.Fatalf("capable mixed batch ACK: %v", err)
	}
	assertContainerImageIdentityAckWorkItemState(
		t, ctx, db, "ack-5854-batch-marked", "succeeded", "",
	)
	assertContainerImageIdentityAckWorkItemState(
		t, ctx, db, "ack-5854-batch-unmarked", "succeeded", "",
	)

	seedContainerImageIdentityAckWorkItem(
		t, ctx, db, "ack-5854-reclaim", scopeReclaim, reclaimGen,
		legacyOwner, now.Add(-time.Minute), now.Add(-2*time.Minute),
	)
	insertContainerImageIdentityCutoverMarker(t, ctx, db, scopeReclaim, reclaimGen)
	legacyResult, legacyErr = db.ExecContext(
		ctx,
		legacyContainerImageIdentityAckQuery,
		now,
		"ack-5854-reclaim",
		legacyOwner,
	)
	assertContainerImageIdentityLegacyAckFenced(
		t, ctx, db, "ack-5854-reclaim", legacyResult, legacyErr, 1, "pending", "",
	)
	reclaimQueue := ReducerQueue{
		database:      SQLDB{DB: db},
		LeaseOwner:    capableOwner,
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now },
		ClaimDomain:   reducer.DomainContainerImageIdentity,
	}
	claimed, ok, err := reclaimQueue.Claim(ctx)
	if err != nil {
		t.Fatalf("reclaim expired legacy lease: %v", err)
	}
	if !ok || claimed.IntentID != "ack-5854-reclaim" {
		t.Fatalf("reclaimed intent = %+v ok=%t, want ack-5854-reclaim", claimed, ok)
	}
	if err := reclaimQueue.Ack(ctx, claimed, reducercontract.Result{}); err != nil {
		t.Fatalf("attempt-bound ACK after lease reclaim: %v", err)
	}
	assertContainerImageIdentityAckWorkItemState(
		t, ctx, db, "ack-5854-reclaim", "succeeded", "",
	)
}

func openContainerImageIdentityAckCapabilityProofDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the ACK attempt fence proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	schema := fmt.Sprintf("eshu_5854_ack_attempt_fence_%d", time.Now().UnixNano())
	adminDB := openActiveOCIWarningIndexProofDB(t, dsn)
	// Pin pg_trgm to public before creating the schema (#9572): the
	// bootstrap's unqualified CREATE EXTENSION would otherwise install the
	// opclass into this private schema, hiding it from sibling schemas on
	// the same shared proof database. The advisory-locked shared install
	// serializes concurrent bootstraps on one database.
	postgresproof.InstallTrigramExtension(ctx, t, adminDB)
	if _, err := adminDB.ExecContext(ctx, "CREATE SCHEMA "+quoteSQLIdentifier(schema)); err != nil {
		t.Fatalf("create ACK attempt fence schema: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, err := adminDB.ExecContext(
			cleanupCtx,
			"DROP SCHEMA IF EXISTS "+quoteSQLIdentifier(schema)+" CASCADE",
		); err != nil {
			t.Errorf("drop ACK attempt fence schema: %v", err)
		}
	})
	db := openActiveOCIWarningIndexProofDB(
		t,
		activeOCIWarningIndexSchemaDSN(t, dsn, schema),
	)
	if err := ApplyBootstrap(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("apply ACK attempt fence schema: %v", err)
	}
	return db
}

// openContainerImageIdentityAckDMLProofDB returns an isolated-schema handle
// backed by a process-scoped resettable schema bootstrapped with full
// ApplyBootstrap (#13110). Use this for DML-only ACK/completion proofs so the
// scheduled-ack leg pays one bootstrap instead of one per test/subtest. Tests
// that mutate DDL (triggers, constraints, columns, indexes, functions) must
// stay on openContainerImageIdentityAckCapabilityProofDB.
func openContainerImageIdentityAckDMLProofDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the ACK attempt fence proof")
	}
	return sharedAckProofSchemaCache.acquire(
		t,
		dsn,
		ackProofSchemaVariantFull,
		func(ctx context.Context, db *sql.DB) error {
			return ApplyBootstrap(ctx, SQLDB{DB: db})
		},
	)
}

// openContainerImageIdentityPre529DMLProofDB is the pre-529 twin of
// openContainerImageIdentityAckDMLProofDB for DML-only historical proofs
// bootstrapped strictly through migration 528.
func openContainerImageIdentityPre529DMLProofDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the pre-529 ACK attempt fence proof")
	}
	return sharedAckProofSchemaCache.acquire(
		t,
		dsn,
		ackProofSchemaVariantPre529,
		applyContainerImageIdentityPre529Bootstrap,
	)
}

func applyContainerImageIdentityPre529Bootstrap(ctx context.Context, db *sql.DB) error {
	exec := SQLDB{DB: db}
	defs := skipPublicOnlyDefinitionsForIsolatedTestBootstrap(ctx, exec, BootstrapDefinitions(), slog.Default())
	pre529 := make([]Definition, 0, len(defs))
	for _, def := range defs {
		if def.Name == "drop_fact_work_item_leases_and_obsolete_triggers" {
			break
		}
		pre529 = append(pre529, def)
	}
	return applyBootstrapDefinitionsWith(ctx, exec, pre529, slog.Default(), schemaBootstrapCoordination{})
}

// openContainerImageIdentityPre529ProofDB bootstraps an isolated schema
// strictly through migration 528 (stopping before migration 529, which drops
// the retired 088/096/338/513 rolling-upgrade triggers). Historical tests that
// exercise pre-529 legacy-ACK or legacy-claim rolling-upgrade triggers use
// this opener so they continue proving the historical migrations without
// weakening post-529 full-bootstrap catalog assertions.
func openContainerImageIdentityPre529ProofDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the pre-529 ACK attempt fence proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	schema := fmt.Sprintf("eshu_5854_pre529_%d", time.Now().UnixNano())
	adminDB := openActiveOCIWarningIndexProofDB(t, dsn)
	postgresproof.InstallTrigramExtension(ctx, t, adminDB)
	if _, err := adminDB.ExecContext(ctx, "CREATE SCHEMA "+quoteSQLIdentifier(schema)); err != nil {
		t.Fatalf("create pre-529 proof schema: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, err := adminDB.ExecContext(
			cleanupCtx,
			"DROP SCHEMA IF EXISTS "+quoteSQLIdentifier(schema)+" CASCADE",
		); err != nil {
			t.Errorf("drop pre-529 proof schema: %v", err)
		}
	})
	db := openActiveOCIWarningIndexProofDB(
		t,
		activeOCIWarningIndexSchemaDSN(t, dsn, schema),
	)
	if err := applyContainerImageIdentityPre529Bootstrap(ctx, db); err != nil {
		t.Fatalf("apply pre-529 proof schema: %v", err)
	}
	return db
}

// TestAckProofSchemaCacheResetMatchesFreshBootstrapLive proves that mutating
// tables (including tables with ON TRUNCATE triggers and sequences) inside a
// cached ACK proof schema and releasing it restores the exact table row counts,
// seeded rows, trigger states, and sequence states of a fresh bootstrap.
func TestAckProofSchemaCacheResetMatchesFreshBootstrapLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	fresh := openContainerImageIdentityAckCapabilityProofDB(t)
	wantRows := readAckProofSchemaRowCounts(t, ctx, fresh)
	wantTriggers := readAckProofSchemaTriggerStates(t, ctx, fresh)
	wantSeqs := readAckProofSchemaSequenceStates(t, ctx, fresh)
	wantFreshContents := readAckProofSeededTableContents(t, ctx, fresh, true)

	var reusedSchema string
	var wantExactContents string
	t.Run("dirty_write_then_reset", func(t *testing.T) {
		db := openContainerImageIdentityAckDMLProofDB(t)
		if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&reusedSchema); err != nil {
			t.Fatalf("read cached schema name: %v", err)
		}
		wantExactContents = readAckProofSeededTableContents(t, ctx, db, false)
		now := time.Now().UTC().Truncate(time.Second)
		seedContainerImageIdentityAckScope(t, ctx, db, "repository:13110-dirty-reset")
		seedContainerImageIdentityAckGeneration(t, ctx, db, "repository:13110-dirty-reset", "generation:13110-dirty-reset")
		seedValueFlowRefreshAckWorkItem(
			t, ctx, db, "work_13110_dirty_reset", reducer.DomainAWSResourceMaterialization,
			"repository:13110-dirty-reset", "generation:13110-dirty-reset",
			"owner-13110", now.Add(time.Minute), now,
		)
		if _, err := db.ExecContext(ctx, `
INSERT INTO cross_scope_completion_events (
    producer_domain, producer_item_count, status, visible_at, created_at, updated_at
) VALUES ('aws_resource_materialization', 1, 'pending', $1, $1, $1)
`, now); err != nil {
			t.Fatalf("seed dirty completion event: %v", err)
		}
		if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items SET status = 'pending' WHERE work_item_id = $1
`, refreshSingletonItem); err != nil {
			t.Fatalf("mutate migration-seeded singleton: %v", err)
		}
		if _, err := db.ExecContext(ctx, `SELECT nextval('container_image_identity_activation_epoch_seq')`); err != nil {
			t.Fatalf("advance standalone sequence: %v", err)
		}
	})

	t.Run("reused_schema_matches_fresh_bootstrap", func(t *testing.T) {
		db := openContainerImageIdentityAckDMLProofDB(t)
		var gotSchema string
		if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&gotSchema); err != nil {
			t.Fatalf("read reused schema name: %v", err)
		}
		if gotSchema != reusedSchema {
			t.Fatalf("reused schema = %q, want %q (cache missed)", gotSchema, reusedSchema)
		}
		gotRows := readAckProofSchemaRowCounts(t, ctx, db)
		gotTriggers := readAckProofSchemaTriggerStates(t, ctx, db)
		gotSeqs := readAckProofSchemaSequenceStates(t, ctx, db)
		gotExactContents := readAckProofSeededTableContents(t, ctx, db, false)
		gotFreshContents := readAckProofSeededTableContents(t, ctx, db, true)
		if gotRows != wantRows {
			t.Fatalf("row counts after reset differ from fresh bootstrap:\ngot:\n%s\nwant:\n%s", gotRows, wantRows)
		}
		if gotTriggers != wantTriggers {
			t.Fatalf("trigger states after reset differ from fresh bootstrap:\ngot:\n%s\nwant:\n%s", gotTriggers, wantTriggers)
		}
		if gotSeqs != wantSeqs {
			t.Fatalf("sequence states after reset differ from fresh bootstrap:\ngot:\n%s\nwant:\n%s", gotSeqs, wantSeqs)
		}
		if gotExactContents != wantExactContents {
			t.Fatalf("seeded table contents after reset differ from pre-mutation baseline:\ngot:\n%s\nwant:\n%s", gotExactContents, wantExactContents)
		}
		if gotFreshContents != wantFreshContents {
			t.Fatalf("seeded table non-timestamp contents after reset differ from fresh bootstrap:\ngot:\n%s\nwant:\n%s", gotFreshContents, wantFreshContents)
		}
		var singletonStatus string
		if err := db.QueryRowContext(ctx, `SELECT status FROM fact_work_items WHERE work_item_id = $1`, refreshSingletonItem).Scan(&singletonStatus); err != nil {
			t.Fatalf("read restored singleton: %v", err)
		}
		if singletonStatus != "succeeded" {
			t.Fatalf("restored singleton status = %q, want succeeded", singletonStatus)
		}
	})

	t.Run("ddl_mutation_detected_and_rejected_on_reset", func(t *testing.T) {
		dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
		slot := createAckProofSchemaSlot(
			t,
			dsn,
			ackProofSchemaVariantFull,
			func(ctx context.Context, db *sql.DB) error {
				return ApplyBootstrap(ctx, SQLDB{DB: db})
			},
		)
		defer slot.drop()

		workDB := openActiveOCIWarningIndexProofDB(t, activeOCIWarningIndexSchemaDSN(t, dsn, slot.workSchema))

		// Verify in-place DDL mutations that preserve object names (column,
		// constraint, index predicate, function body, policy, sequence options)
		// all change the catalog fingerprint.
		assertFingerprintMutation := func(name string, setupSQL string, mutateSQL string) {
			t.Helper()
			tx, err := workDB.BeginTx(ctx, nil)
			if err != nil {
				t.Fatalf("%s: begin tx: %v", name, err)
			}
			defer func() { _ = tx.Rollback() }()
			if _, err := tx.ExecContext(ctx, "SET LOCAL search_path TO "+quoteSQLIdentifier(slot.workSchema)+", public"); err != nil {
				t.Fatalf("%s: pin search_path: %v", name, err)
			}
			if setupSQL != "" {
				if _, err := tx.ExecContext(ctx, setupSQL); err != nil {
					t.Fatalf("%s: setup DDL: %v", name, err)
				}
			}
			beforeFP, err := captureAckProofCatalogFingerprint(ctx, tx, slot.workSchema)
			if err != nil {
				t.Fatalf("%s: before fingerprint: %v", name, err)
			}
			if _, err := tx.ExecContext(ctx, mutateSQL); err != nil {
				t.Fatalf("%s: mutate DDL: %v", name, err)
			}
			afterFP, err := captureAckProofCatalogFingerprint(ctx, tx, slot.workSchema)
			if err != nil {
				t.Fatalf("%s: after fingerprint: %v", name, err)
			}
			if afterFP == beforeFP {
				t.Fatalf("%s: catalog fingerprint did not change after DDL mutation (%s)", name, afterFP)
			}
		}

		assertFingerprintMutation(
			"column_add_with_default",
			"",
			`ALTER TABLE ingestion_scopes ADD COLUMN ack_cache_ddl_canary_col text DEFAULT 'canary'`,
		)
		assertFingerprintMutation(
			"constraint_add",
			"",
			`ALTER TABLE ingestion_scopes ADD CONSTRAINT ack_cache_ddl_canary_chk CHECK (scope_id <> '')`,
		)
		assertFingerprintMutation(
			"index_definition_change_same_name",
			`CREATE INDEX ack_cache_ddl_canary_idx ON ingestion_scopes (scope_id)`,
			`DROP INDEX ack_cache_ddl_canary_idx; CREATE INDEX ack_cache_ddl_canary_idx ON ingestion_scopes (scope_id) WHERE scope_id <> ''`,
		)
		assertFingerprintMutation(
			"function_body_change_same_signature",
			`CREATE FUNCTION ack_cache_ddl_canary() RETURNS integer LANGUAGE sql AS $$ SELECT 1 $$`,
			`CREATE OR REPLACE FUNCTION ack_cache_ddl_canary() RETURNS integer LANGUAGE sql AS $$ SELECT 2 $$`,
		)
		assertFingerprintMutation(
			"policy_add",
			"",
			`CREATE POLICY ack_cache_ddl_canary_pol ON ingestion_scopes USING (true)`,
		)
		assertFingerprintMutation(
			"sequence_option_change",
			"",
			`ALTER SEQUENCE container_image_identity_activation_epoch_seq INCREMENT BY 2`,
		)

		// Commit an in-place column mutation (no new relation name) and verify
		// slot.reset rejects and evicts the poisoned slot.
		if _, err := workDB.ExecContext(ctx, `ALTER TABLE ingestion_scopes ADD COLUMN ack_cache_ddl_canary_col text`); err != nil {
			t.Fatalf("add DDL canary column: %v", err)
		}
		_ = workDB.Close()

		err := slot.reset(ctx)
		if err == nil || !strings.Contains(err.Error(), "catalog drift detected") {
			t.Fatalf("slot.reset after DDL mutation = %v, want catalog drift error", err)
		}
	})
}

func readAckProofSeededTableContents(t *testing.T, ctx context.Context, db *sql.DB, omitTimestamptz bool) string {
	t.Helper()
	var schema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatalf("read current_schema: %v", err)
	}
	tables, err := listAckProofSchemaUserTables(ctx, db, schema)
	if err != nil {
		t.Fatalf("list user tables for content comparison: %v", err)
	}
	nonEmpty, err := listAckProofNonEmptyTables(ctx, db, schema, tables)
	if err != nil {
		t.Fatalf("list non-empty tables for content comparison: %v", err)
	}
	var lines []string
	for _, tbl := range nonEmpty {
		rowExpr := "to_jsonb(r)"
		if omitTimestamptz {
			tsCols, err := listAckProofTimestamptzColumns(ctx, db, schema, tbl)
			if err != nil {
				t.Fatalf("list timestamptz columns for %s: %v", tbl, err)
			}
			for _, col := range tsCols {
				rowExpr = fmt.Sprintf("(%s - '%s')", rowExpr, strings.ReplaceAll(col, "'", "''"))
			}
		}
		var dump string
		query := fmt.Sprintf(
			`SELECT COALESCE(jsonb_agg(%s ORDER BY (%s)::text), '[]'::jsonb)::text FROM %s.%s AS r`,
			rowExpr,
			rowExpr,
			quoteSQLIdentifier(schema),
			quoteSQLIdentifier(tbl),
		)
		if err := db.QueryRowContext(ctx, query).Scan(&dump); err != nil {
			t.Fatalf("dump seeded table %s: %v", tbl, err)
		}
		lines = append(lines, tbl+"="+dump)
	}
	return strings.Join(lines, "\n")
}

func listAckProofTimestamptzColumns(ctx context.Context, q ackProofSQLQueryer, schema, table string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `
SELECT a.attname
FROM pg_attribute AS a
JOIN pg_class AS c ON c.oid = a.attrelid
JOIN pg_namespace AS n ON n.oid = c.relnamespace
JOIN pg_type AS t ON t.oid = a.atttypid
WHERE n.nspname = $1
  AND c.relname = $2
  AND a.attnum > 0
  AND NOT a.attisdropped
  AND t.typname IN ('timestamptz', 'timestamp')
ORDER BY a.attnum
`, schema, table)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var cols []string
	for rows.Next() {
		var col string
		if err := rows.Scan(&col); err != nil {
			return nil, err
		}
		cols = append(cols, col)
	}
	return cols, rows.Err()
}

func readAckProofSchemaRowCounts(t *testing.T, ctx context.Context, db *sql.DB) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, `
SELECT c.relname,
       (xpath('/row/c/text()', query_to_xml(format('SELECT count(*) AS c FROM %I.%I', n.nspname, c.relname), false, true, '')))[1]::text
FROM pg_class AS c
JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = current_schema()
  AND c.relkind IN ('r', 'p')
  AND NOT c.relispartition
ORDER BY c.relname
`)
	if err != nil {
		t.Fatalf("read schema row counts: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var name, count string
		if err := rows.Scan(&name, &count); err != nil {
			t.Fatalf("scan schema row count: %v", err)
		}
		lines = append(lines, name+"="+count)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate schema row counts: %v", err)
	}
	return strings.Join(lines, "\n")
}

func readAckProofSchemaTriggerStates(t *testing.T, ctx context.Context, db *sql.DB) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, `
SELECT c.relname, t.tgname, t.tgenabled
FROM pg_trigger AS t
JOIN pg_class AS c ON c.oid = t.tgrelid
JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = current_schema()
  AND NOT t.tgisinternal
ORDER BY c.relname, t.tgname
`)
	if err != nil {
		t.Fatalf("read schema trigger states: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var rel, name, enabled string
		if err := rows.Scan(&rel, &name, &enabled); err != nil {
			t.Fatalf("scan schema trigger state: %v", err)
		}
		lines = append(lines, rel+"."+name+"="+enabled)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate schema trigger states: %v", err)
	}
	return strings.Join(lines, "\n")
}

func readAckProofSchemaSequenceStates(t *testing.T, ctx context.Context, db *sql.DB) string {
	t.Helper()
	var schema string
	if err := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatalf("read current_schema: %v", err)
	}
	seqs, err := captureAckProofSequences(ctx, db, schema)
	if err != nil {
		t.Fatalf("capture schema sequences: %v", err)
	}
	lines := make([]string, len(seqs))
	for i, seq := range seqs {
		lines[i] = fmt.Sprintf("%s=%d/%t", seq.name, seq.lastValue, seq.isCalled)
	}
	return strings.Join(lines, "\n")
}

func assertContainerImageIdentityRawReopenRejected(
	t *testing.T,
	_ sql.Result,
	err error,
) {
	t.Helper()
	if err == nil || !strings.Contains(
		err.Error(),
		"fact_work_items_container_image_identity_v2_status_check",
	) {
		t.Fatalf("raw reopen error = %v, want attempt-token constraint", err)
	}
	var sqlState interface{ SQLState() string }
	if !errors.As(err, &sqlState) || sqlState.SQLState() != "23514" {
		t.Fatalf("raw reopen SQLSTATE = %v, want 23514", sqlState)
	}
}
