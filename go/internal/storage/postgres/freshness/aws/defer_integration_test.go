// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awsfreshnessstore_test

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/aws"
)

// TestAWSFreshnessStoreDeferredTriggerWaitsForNotBeforeIntegration is the
// #12470 burst-bound RED against real Postgres: a deferred trigger returns to
// 'queued' with a not_before time, the claim query skips it until then, a new
// event for the same freshness key coalesces into it without clearing
// not_before, and once not_before passes it is claimable again with a fresh
// fencing token. Nothing is lost along the way.
func TestAWSFreshnessStoreDeferredTriggerWaitsForNotBeforeIntegration(t *testing.T) {
	dsn := os.Getenv(freshnessClaimLeaseProofDSNEnv)
	if dsn == "" {
		t.Skip("set ESHU_FRESHNESS_CLAIM_LEASE_PROOF_DSN to run the AWS freshness deferral integration proof")
	}
	db := freshnessLeaseProofDB(t, dsn)
	store := awsfreshnessstore.NewAWSFreshnessStore(postgres.SQLDB{DB: db})
	ctx := context.Background()
	if err := store.EnsureSchema(ctx); err != nil {
		t.Fatalf("EnsureSchema() error = %v", err)
	}

	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	trigger := freshness.Trigger{
		EventID: "gd-evt-1", Kind: freshness.EventKindConfigChange,
		AccountID: "123456789012", Region: "us-east-1", ServiceKind: "guardduty",
		ResourceType: "Instance", ResourceID: "i-0abc", ObservedAt: now,
	}
	if _, err := store.StoreTrigger(ctx, trigger, now); err != nil {
		t.Fatalf("StoreTrigger() error = %v", err)
	}
	claims := claimAWSFreshness(t, store, now, 1)
	notBefore := now.Add(time.Hour)
	if err := store.MarkTriggersDeferred(ctx, claims, now, notBefore); err != nil {
		t.Fatalf("MarkTriggersDeferred() error = %v", err)
	}
	assertAWSFreshnessTriggerStatus(t, db, claims[0].TriggerID, string(freshness.TriggerStatusQueued))
	assertAWSFreshnessNotBefore(t, db, claims[0].TriggerID, notBefore)

	claimAWSFreshness(t, store, now.Add(30*time.Minute), 0)

	// A later event for the same key coalesces into the deferred row and
	// keeps its not_before: the burst bound survives new deliveries.
	later := trigger
	later.EventID = "gd-evt-2"
	later.ObservedAt = now.Add(40 * time.Minute)
	stored, err := store.StoreTrigger(ctx, later, now.Add(40*time.Minute))
	if err != nil {
		t.Fatalf("StoreTrigger(later) error = %v", err)
	}
	if stored.TriggerID != claims[0].TriggerID || stored.DuplicateCount != 1 {
		t.Fatalf("later trigger = %+v, want it coalesced into %q", stored, claims[0].TriggerID)
	}
	assertAWSFreshnessNotBefore(t, db, claims[0].TriggerID, notBefore)
	claimAWSFreshness(t, store, now.Add(59*time.Minute), 0)

	reclaimed := claimAWSFreshness(t, store, notBefore, 1)
	if reclaimed[0].EventID != "gd-evt-2" {
		t.Fatalf("reclaimed event = %q, want the newest coalesced event gd-evt-2", reclaimed[0].EventID)
	}
	if reclaimed[0].ClaimFencingToken <= claims[0].ClaimFencingToken {
		t.Fatalf("fencing token = %d, want above the deferred claim's %d", reclaimed[0].ClaimFencingToken, claims[0].ClaimFencingToken)
	}
	if err := store.MarkTriggersHandedOff(ctx, reclaimed, notBefore); err != nil {
		t.Fatalf("MarkTriggersHandedOff() error = %v", err)
	}
	assertAWSFreshnessTriggerStatus(t, db, reclaimed[0].TriggerID, string(freshness.TriggerStatusHandedOff))
}

// TestAWSFreshnessStoreStaleHolderCannotDeferReapedClaimIntegration proves the
// deferral write is fenced like handoff and failure: a holder whose lease was
// reaped and re-claimed by another owner cannot push the new claim back to
// 'queued'.
func TestAWSFreshnessStoreStaleHolderCannotDeferReapedClaimIntegration(t *testing.T) {
	dsn := os.Getenv(freshnessClaimLeaseProofDSNEnv)
	if dsn == "" {
		t.Skip("set ESHU_FRESHNESS_CLAIM_LEASE_PROOF_DSN to run the AWS freshness deferral integration proof")
	}
	db := freshnessLeaseProofDB(t, dsn)
	store := awsfreshnessstore.NewAWSFreshnessStore(postgres.SQLDB{DB: db})
	ctx := context.Background()
	if err := store.EnsureSchema(ctx); err != nil {
		t.Fatalf("EnsureSchema() error = %v", err)
	}
	now := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	if _, err := store.StoreTrigger(ctx, freshness.Trigger{
		EventID: "sh-evt-1", Kind: freshness.EventKindConfigChange,
		AccountID: "123456789012", Region: "us-west-2", ServiceKind: "securityhub", ObservedAt: now,
	}, now); err != nil {
		t.Fatalf("StoreTrigger() error = %v", err)
	}
	stale, err := store.ClaimQueuedTriggers(ctx, "claimant-stale", now.Add(-10*time.Minute), 1, time.Minute)
	if err != nil || len(stale) != 1 {
		t.Fatalf("ClaimQueuedTriggers(stale) = %d, %v; want 1", len(stale), err)
	}
	if _, err := store.ReapExpiredTriggerClaims(ctx, now, 10); err != nil {
		t.Fatalf("ReapExpiredTriggerClaims() error = %v", err)
	}
	current := claimAWSFreshness(t, store, now, 1)
	if err := store.MarkTriggersDeferred(ctx, stale, now, now.Add(time.Hour)); err != nil {
		t.Fatalf("MarkTriggersDeferred(stale) error = %v", err)
	}
	assertAWSFreshnessTriggerStatus(t, db, current[0].TriggerID, string(freshness.TriggerStatusClaimed))
}

func claimAWSFreshness(t *testing.T, store *awsfreshnessstore.AWSFreshnessStore, at time.Time, want int) []freshness.StoredTrigger {
	t.Helper()
	claims, err := store.ClaimQueuedTriggers(context.Background(), "workflow-coordinator", at, 10, 5*time.Minute)
	if err != nil {
		t.Fatalf("ClaimQueuedTriggers(%s) error = %v", at, err)
	}
	if len(claims) != want {
		t.Fatalf("ClaimQueuedTriggers(%s) claimed %d, want %d", at, len(claims), want)
	}
	return claims
}

func assertAWSFreshnessNotBefore(t *testing.T, db *sql.DB, triggerID string, want time.Time) {
	t.Helper()
	var got sql.NullTime
	if err := db.QueryRowContext(context.Background(), "SELECT not_before FROM aws_freshness_triggers WHERE trigger_id = $1", triggerID).Scan(&got); err != nil {
		t.Fatalf("read not_before: %v", err)
	}
	if !got.Valid || !got.Time.Equal(want) {
		t.Fatalf("not_before = %v, want %s", got, want)
	}
}
