// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12470 disposable PostgreSQL proof that the AWS freshness status read leaves queued triggers deferred to a future not_before out of the oldest queued age and reports them as deferred_count, counts a queued row whose not_before has passed as claimable, ignores non-queued rows, and reports zero age with every queued row deferred; isolated bootstrapped schema per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"database/sql"
	"testing"
	"time"
)

// TestReadAWSFreshnessSnapshotExcludesDeferredTriggersLive seeds the oldest
// queued trigger as deferred, so an age that counted it would be visibly
// wrong, then defers every queued trigger.
func TestReadAWSFreshnessSnapshotExcludesDeferredTriggersLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "aws_freshness_status", "set ESHU_POSTGRES_DSN to run the #12470 AWS freshness status live proof")
	asOf := time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)
	insert := func(id, status string, receivedAgo time.Duration, notBefore sql.NullTime) {
		t.Helper()
		received := asOf.Add(-receivedAgo)
		if _, err := database.ExecContext(ctx, `
INSERT INTO aws_freshness_triggers (
    trigger_id, delivery_key, freshness_key, event_kind, event_id, account_id, region,
    service_kind, status, observed_at, received_at, updated_at, not_before
) VALUES ($1, $1, $1, 'config_change', $1, '123456789012', 'us-east-1', 'guardduty', $2, $3, $3, $3, $4)`,
			id, status, received, notBefore); err != nil {
			t.Fatalf("insert trigger %s: %v", id, err)
		}
	}
	future := sql.NullTime{Time: asOf.Add(30 * time.Minute), Valid: true}
	insert("deferred-oldest", "queued", 30*time.Minute, future)
	insert("not-before-passed", "queued", 20*time.Minute, sql.NullTime{Time: asOf.Add(-time.Minute), Valid: true})
	insert("claimable", "queued", 10*time.Minute, sql.NullTime{})
	insert("claimed-older", "claimed", time.Hour, sql.NullTime{})

	snapshot, err := readAWSFreshnessSnapshot(ctx, SQLDB{DB: database}, asOf)
	if err != nil {
		t.Fatalf("readAWSFreshnessSnapshot() error = %v", err)
	}
	if snapshot.OldestQueuedAge != 20*time.Minute || snapshot.DeferredCount != 1 {
		t.Fatalf("oldest queued age = %s deferred = %d; want 20m0s (the not_before-passed row) and 1", snapshot.OldestQueuedAge, snapshot.DeferredCount)
	}

	if _, err := database.ExecContext(ctx, `UPDATE aws_freshness_triggers SET not_before = $1 WHERE status = 'queued'`, future.Time); err != nil {
		t.Fatalf("defer every queued trigger: %v", err)
	}
	snapshot, err = readAWSFreshnessSnapshot(ctx, SQLDB{DB: database}, asOf)
	if err != nil {
		t.Fatalf("readAWSFreshnessSnapshot(all deferred) error = %v", err)
	}
	if snapshot.OldestQueuedAge != 0 || snapshot.DeferredCount != 3 {
		t.Fatalf("all deferred: oldest queued age = %s deferred = %d; want 0s and 3", snapshot.OldestQueuedAge, snapshot.DeferredCount)
	}
}
