// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimageretention_test

import (
	"fmt"
	"sync"
	"testing"
	"time"

	containerimage "github.com/eshu-hq/eshu/go/internal/reducer/container/image/identity"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	pgcontainerimage "github.com/eshu-hq/eshu/go/internal/storage/postgres/containerimage"
	containerimageretention "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/containerimage"
)

func (f *liveFixture) seedPublishableScope(t *testing.T, scopeID, generationID string) int64 {
	t.Helper()
	f.seedScope(t, scopeID)
	f.exec(t, `INSERT INTO scope_generations (
		generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload
	) VALUES ($1, $2, 'test', now(), now(), 'active', '{}'::jsonb)`, generationID, scopeID)
	f.exec(t, `UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scopeID, generationID)
	var epoch int64
	if err := f.db.QueryRowContext(f.ctx, `
		SELECT activation_epoch
		FROM container_image_identity_scope_state
		WHERE scope_id = $1 AND active_generation_id = $2
	`, scopeID, generationID).Scan(&epoch); err != nil {
		t.Fatalf("read activation_epoch for %s: %v", scopeID, err)
	}
	return epoch
}

func (f *liveFixture) seedClaimedWorkItem(
	t *testing.T,
	intentID, scopeID, generationID string,
	claimEpoch int64,
) {
	t.Helper()
	f.exec(t, `INSERT INTO fact_work_items (
		work_item_id, scope_id, generation_id, stage, domain, status,
		created_at, updated_at, container_image_identity_v2_required,
		container_image_identity_claim_epoch, container_image_identity_v2_authorized_status,
		container_image_identity_v3_required, container_image_identity_v3_authorized_status
	) VALUES (
		$1, $2, $3, 'reducer', 'container_image_identity', 'claimed',
		now(), now(), TRUE, $4, 'claimed', TRUE, 'claimed'
	)`, intentID, scopeID, generationID, claimEpoch)
}

func (f *liveFixture) finishWorkItem(t *testing.T, intentID string) {
	t.Helper()
	f.exec(t, `UPDATE fact_work_items
		SET status = 'succeeded',
		    container_image_identity_v2_authorized_status = 'succeeded',
		    container_image_identity_v3_authorized_status = 'succeeded'
		WHERE work_item_id = $1`, intentID)
}

func (f *liveFixture) newSupportWriter() containerimage.PostgresContainerImageIdentitySupportWriter {
	return containerimage.PostgresContainerImageIdentitySupportWriter{
		ActivationLookup:  pgcontainerimage.NewContainerImageIdentityScopeStateStore(f.database),
		HeldSupportLoader: pgcontainerimage.NewContainerImageIdentityHeldSupportStore(f.database),
		ClaimedExecer:     pgcontainerimage.ContainerImageIdentityClaimedExecer{DB: f.database},
	}
}

func raceDecisions(prefix string, count int) []containerimage.ContainerImageIdentityDecision {
	out := make([]containerimage.ContainerImageIdentityDecision, 0, count)
	for i := range count {
		digest := fmt.Sprintf("sha256:%064x", i+1)
		out = append(out, containerimage.ContainerImageIdentityDecision{
			ImageRef:            fmt.Sprintf("registry.example.com/%s/app-%d@%s", prefix, i, digest),
			Digest:              digest,
			RepositoryID:        "repository:" + prefix,
			SourceRepositoryIDs: []string{"repository:" + prefix},
			Outcome:             reducercontract.ContainerImageIdentityExactDigest,
			CanonicalWrites:     1,
			IdentityStrength:    "immutable_digest",
		})
	}
	return out
}

func (f *liveFixture) waitForPublishLockWait(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var blocked int
		err := f.db.QueryRowContext(f.ctx, `
			SELECT COUNT(*)
			FROM pg_stat_activity
			WHERE pid <> pg_backend_pid()
			  AND datname = current_database()
			  AND wait_event_type = 'Lock'
			  AND query LIKE '%container_image_identity_scope_state%'
		`).Scan(&blocked)
		if err != nil {
			t.Fatalf("poll pg_stat_activity for lock wait: %v", err)
		}
		if blocked > 0 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("timed out waiting for concurrent Publish transaction to block on Sweep's support-set lock")
}

// TestContainerImageSupportSweepConcurrentPublishModeALive proves that when
// Sweep holds FOR UPDATE on an old unreferenced support set (<= BatchRows
// children) and deletes that parent set while a concurrent Publish reuses the
// same (scope_id, content_hash), Publish does not fail with SQLSTATE 23503
// (foreign_key_violation): it serializes on the support-set row, recreates the
// set after Sweep commits, installs all child supports, and advances
// active_set_id cleanly.
func TestContainerImageSupportSweepConcurrentPublishModeALive(t *testing.T) {
	f := openLiveFixture(t)

	const (
		scopeID = "repository:12152-race-mode-a"
		genID   = "gen:12152-race-mode-a"
	)
	epoch := f.seedPublishableScope(t, scopeID, genID)
	writer := f.newSupportWriter()
	decisionsV1 := raceDecisions("mode-a-v1", 3)
	decisionsV2 := raceDecisions("mode-a-v2", 1)

	publish := func(intentID string, claimEpoch int64, decisions []containerimage.ContainerImageIdentityDecision) {
		t.Helper()
		f.seedClaimedWorkItem(t, intentID, scopeID, genID, claimEpoch)
		if _, err := writer.WriteContainerImageIdentityDecisions(f.ctx, containerimage.ContainerImageIdentityWrite{
			IntentID:        intentID,
			ClaimEpoch:      claimEpoch,
			ActivationEpoch: epoch,
			ScopeID:         scopeID,
			GenerationID:    genID,
			SourceSystem:    "git",
			Cause:           "race-mode-a",
			EvidenceAsOf:    time.Unix(1_700_000_000, 0).UTC(),
			Decisions:       decisions,
		}); err != nil {
			t.Fatalf("publish %s: %v", intentID, err)
		}
		f.finishWorkItem(t, intentID)
	}

	// Publish V1 (creates setA), then V2 (leaves setA unreferenced), then age setA past 1h grace.
	publish("intent:mode-a-1", 1, decisionsV1)
	var setAID []byte
	if err := f.db.QueryRowContext(f.ctx,
		`SELECT active_set_id FROM container_image_identity_scope_state WHERE scope_id = $1`, scopeID,
	).Scan(&setAID); err != nil {
		t.Fatalf("read setA id: %v", err)
	}
	publish("intent:mode-a-2", 2, decisionsV2)
	f.exec(t, `UPDATE container_image_identity_support_sets SET created_at = now() - interval '2 hours' WHERE set_id = $1`, setAID)

	// Prepare concurrent re-publish of V1 (same scope_id + content_hash as setA).
	f.seedClaimedWorkItem(t, "intent:mode-a-3", scopeID, genID, 3)

	sweepLocked := make(chan struct{})
	releaseSweep := make(chan struct{})
	var once sync.Once
	opts := containerimageretention.Options{
		Deletes:     true,
		GraceWindow: time.Hour,
		BatchRows:   100,
	}
	containerimageretention.SetAfterStatementForTest(&opts, func(stage string) error {
		if stage == containerimageretention.StageDeleteSupportsForTest {
			once.Do(func() {
				close(sweepLocked)
				<-releaseSweep
			})
		}
		return nil
	})

	sweepDone := make(chan error, 1)
	go func() {
		_, err := containerimageretention.Sweep(f.ctx, f.database, opts)
		sweepDone <- err
	}()

	<-sweepLocked

	publishDone := make(chan error, 1)
	go func() {
		_, err := writer.WriteContainerImageIdentityDecisions(f.ctx, containerimage.ContainerImageIdentityWrite{
			IntentID:        "intent:mode-a-3",
			ClaimEpoch:      3,
			ActivationEpoch: epoch,
			ScopeID:         scopeID,
			GenerationID:    genID,
			SourceSystem:    "git",
			Cause:           "race-mode-a-reuse",
			EvidenceAsOf:    time.Unix(1_700_000_000, 0).UTC(),
			Decisions:       decisionsV1,
		})
		publishDone <- err
	}()

	f.waitForPublishLockWait(t)
	close(releaseSweep)

	if err := <-sweepDone; err != nil {
		t.Fatalf("concurrent Sweep() error = %v", err)
	}
	if err := <-publishDone; err != nil {
		t.Fatalf("concurrent Publish() Mode A error = %v, want nil", err)
	}

	var activeSetID []byte
	var visibleCount int
	if err := f.db.QueryRowContext(f.ctx, `
		SELECT state.active_set_id,
		       (SELECT COUNT(*) FROM container_image_identity_supports sup WHERE sup.set_id = state.active_set_id)
		FROM container_image_identity_scope_state state
		WHERE state.scope_id = $1
	`, scopeID).Scan(&activeSetID, &visibleCount); err != nil {
		t.Fatalf("read post-race active set: %v", err)
	}
	if len(activeSetID) == 0 || visibleCount != len(decisionsV1) {
		t.Fatalf("post-race active set len=%d supports=%d, want non-empty set with %d supports",
			len(activeSetID), visibleCount, len(decisionsV1))
	}
}

// TestContainerImageSupportSweepConcurrentPublishModeBLive proves that when
// Sweep's first bounded batch deletes a subset of child supports (> BatchRows
// total children) and commits leaving the parent support set alive while a
// concurrent Publish reuses that same (scope_id, content_hash), Publish does
// not miscount existing_support_count from a pre-batch snapshot and fail with
// ErrContainerImageIdentityClaimRejected: it serializes on the parent row,
// refreshes created_at, recounts surviving supports on a fresh READ COMMITTED
// snapshot, restores all missing child rows, and advances active_set_id.
func TestContainerImageSupportSweepConcurrentPublishModeBLive(t *testing.T) {
	f := openLiveFixture(t)

	const (
		scopeID = "repository:12152-race-mode-b"
		genID   = "gen:12152-race-mode-b"
	)
	epoch := f.seedPublishableScope(t, scopeID, genID)
	writer := f.newSupportWriter()
	decisionsV1 := raceDecisions("mode-b-v1", 11)
	decisionsV2 := raceDecisions("mode-b-v2", 1)

	publish := func(intentID string, claimEpoch int64, decisions []containerimage.ContainerImageIdentityDecision) {
		t.Helper()
		f.seedClaimedWorkItem(t, intentID, scopeID, genID, claimEpoch)
		if _, err := writer.WriteContainerImageIdentityDecisions(f.ctx, containerimage.ContainerImageIdentityWrite{
			IntentID:        intentID,
			ClaimEpoch:      claimEpoch,
			ActivationEpoch: epoch,
			ScopeID:         scopeID,
			GenerationID:    genID,
			SourceSystem:    "git",
			Cause:           "race-mode-b",
			EvidenceAsOf:    time.Unix(1_700_000_000, 0).UTC(),
			Decisions:       decisions,
		}); err != nil {
			t.Fatalf("publish %s: %v", intentID, err)
		}
		f.finishWorkItem(t, intentID)
	}

	// Publish V1 (11 children -> setA), then V2 (leaves setA unreferenced), then age setA past 1h grace.
	publish("intent:mode-b-1", 1, decisionsV1)
	var setAID []byte
	if err := f.db.QueryRowContext(f.ctx,
		`SELECT active_set_id FROM container_image_identity_scope_state WHERE scope_id = $1`, scopeID,
	).Scan(&setAID); err != nil {
		t.Fatalf("read setA id: %v", err)
	}
	publish("intent:mode-b-2", 2, decisionsV2)
	f.exec(t, `UPDATE container_image_identity_support_sets SET created_at = now() - interval '2 hours' WHERE set_id = $1`, setAID)

	// Prepare concurrent re-publish of V1 (reusing setA while Sweep drains BatchRows=4 of 11).
	f.seedClaimedWorkItem(t, "intent:mode-b-3", scopeID, genID, 3)

	sweepDeletedBatch1 := make(chan struct{})
	releaseSweep := make(chan struct{})
	var once sync.Once
	opts := containerimageretention.Options{
		Deletes:     true,
		GraceWindow: time.Hour,
		BatchRows:   4,
	}
	containerimageretention.SetAfterStatementForTest(&opts, func(stage string) error {
		if stage == containerimageretention.StageDeleteSupportsForTest {
			once.Do(func() {
				close(sweepDeletedBatch1)
				<-releaseSweep
			})
		}
		return nil
	})

	sweepDone := make(chan error, 1)
	go func() {
		_, err := containerimageretention.Sweep(f.ctx, f.database, opts)
		sweepDone <- err
	}()

	<-sweepDeletedBatch1

	publishDone := make(chan error, 1)
	go func() {
		_, err := writer.WriteContainerImageIdentityDecisions(f.ctx, containerimage.ContainerImageIdentityWrite{
			IntentID:        "intent:mode-b-3",
			ClaimEpoch:      3,
			ActivationEpoch: epoch,
			ScopeID:         scopeID,
			GenerationID:    genID,
			SourceSystem:    "git",
			Cause:           "race-mode-b-reuse",
			EvidenceAsOf:    time.Unix(1_700_000_000, 0).UTC(),
			Decisions:       decisionsV1,
		})
		publishDone <- err
	}()

	f.waitForPublishLockWait(t)
	close(releaseSweep)

	if err := <-sweepDone; err != nil {
		t.Fatalf("concurrent Sweep() error = %v", err)
	}
	if err := <-publishDone; err != nil {
		t.Fatalf("concurrent Publish() Mode B error = %v, want nil", err)
	}

	var activeSetID []byte
	var visibleCount int
	if err := f.db.QueryRowContext(f.ctx, `
		SELECT state.active_set_id,
		       (SELECT COUNT(*) FROM container_image_identity_supports sup WHERE sup.set_id = state.active_set_id)
		FROM container_image_identity_scope_state state
		WHERE state.scope_id = $1
	`, scopeID).Scan(&activeSetID, &visibleCount); err != nil {
		t.Fatalf("read post-race active set: %v", err)
	}
	if len(activeSetID) == 0 || visibleCount != len(decisionsV1) {
		t.Fatalf("post-race active set len=%d supports=%d, want non-empty set with %d supports",
			len(activeSetID), visibleCount, len(decisionsV1))
	}
}
