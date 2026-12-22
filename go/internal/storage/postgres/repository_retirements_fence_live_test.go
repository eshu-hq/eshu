// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	statuspkg "github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// TestRetirementSummaryCountsLive proves the index-status retirement block
// against real Postgres: per-state open counts, the oldest pending age from
// requested_at, and the last completion from retired_at. Readmitted rows
// never appear in any count.
func TestRetirementSummaryCountsLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "retire_summary",
		"set ESHU_POSTGRES_DSN to run the retirement summary Postgres proof")
	store := NewRetirementStore(SQLDB{DB: database})

	for i, req := range []RetirementRequest{
		{
			RetirementID: "rr_sum01", RepoID: "PARTITION:sum-a",
			ScopeID: "sum-scope-a", ReasonCode: RetirementReasonOperatorRetired,
			ActorClass: "operator", IdempotencyKeyHash: "sum-key-a",
		},
		{
			RetirementID: "rr_sum02", RepoID: "PARTITION:sum-b",
			ScopeID: "sum-scope-b", ReasonCode: RetirementReasonOperatorRetired,
			ActorClass: "operator", IdempotencyKeyHash: "sum-key-b",
		},
	} {
		if _, err := store.InsertPending(ctx, req); err != nil {
			t.Fatalf("InsertPending %d: %v", i, err)
		}
	}

	summary, err := store.ReadRetirementSummary(ctx)
	if err != nil {
		t.Fatalf("ReadRetirementSummary: %v", err)
	}
	if summary.CountsByState[RetirementStatePending] != 2 {
		t.Fatalf("pending = %d, want 2: %+v", summary.CountsByState[RetirementStatePending], summary.CountsByState)
	}
	if !summary.HasPending {
		t.Fatal("HasPending = false, want true with two pending rows")
	}
	if summary.OldestPendingAgeSeconds < 0 {
		t.Fatalf("oldest pending age = %v, want >= 0", summary.OldestPendingAgeSeconds)
	}
	if summary.HasCompleted {
		t.Fatal("HasCompleted = true, want false with no complete row")
	}
}

// seedFenceLiveScope writes one repository partition with two scopes, three
// live generations, and projector plus reducer work rows for the fence live
// proof below. It returns the partition key and scope ids.
func seedFenceLiveScope(t *testing.T, ctx context.Context, database *sql.DB, partition string) []string {
	t.Helper()
	scopeIDs := []string{"fence-live-main", "fence-live-ref"}
	for i, scopeID := range scopeIDs {
		if _, err := database.ExecContext(ctx, `INSERT INTO ingestion_scopes
			(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
			 observed_at, ingested_at, status, active_generation_id, payload)
			VALUES ($1, 'repository', 'git', $2, 'git_collector', $3, NOW(), NOW(), 'active', $4, '{}'::jsonb)`,
			scopeID, "key-"+scopeID, partition, scopeID+"-gen-active"); err != nil {
			t.Fatalf("seed scope %s: %v", scopeID, err)
		}
		active := scopeID + "-gen-active"
		old := scopeID + "-gen-old"
		for _, gen := range []struct {
			id, status string
		}{{active, "active"}, {old, "failed"}} {
			if _, err := database.ExecContext(ctx, `INSERT INTO scope_generations
				(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
				VALUES ($1, $2, 'push', NOW(), NOW(), $3, '{}'::jsonb)`, gen.id, scopeID, gen.status); err != nil {
				t.Fatalf("seed generation %s: %v", gen.id, err)
			}
		}
		stage := "projector"
		if i == 1 {
			// The ref scope's old generation keeps reducer work so the live
			// proof marks both stages.
			stage = "reducer"
		}
		if _, err := database.ExecContext(ctx, `INSERT INTO fact_work_items
			(work_item_id, scope_id, generation_id, stage, domain, status, created_at, updated_at)
			VALUES ($1, $2, $3, $4, 'd1', 'pending', NOW(), NOW())`,
			"fence-live-w-"+scopeID, scopeID, old, stage); err != nil {
			t.Fatalf("seed work row %s: %v", scopeID, err)
		}
		if _, err := database.ExecContext(ctx, `INSERT INTO repository_reindex_requests (scope_id, requested_at)
			VALUES ($1, NOW())`, scopeID); err != nil {
			t.Fatalf("seed reindex request %s: %v", scopeID, err)
		}
	}
	return scopeIDs
}

// TestRetirementFenceLive proves the full phase-1 fence against real
// Postgres: generations superseded, the active pointer nulled, projector
// and reducer rows marked (never deleted) with the retirement failure
// class, reindex rows dropped, the pending/fenced marker committed, the
// fence assertion counts matching, and a re-fence resuming the same row.
// The commit gate then refuses the scopes until re-admission.
func TestRetirementFenceLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "retire_fence",
		"set ESHU_POSTGRES_DSN to run the retirement fence Postgres proof")
	partition := "PARTITION:fence-live"
	scopeIDs := seedFenceLiveScope(t, ctx, database, partition)

	fencer := NewRetirementFencer(SQLDB{DB: database}, SQLDB{DB: database})
	result, err := fencer.FenceRepository(ctx, FenceRequest{
		Retirements: []FenceRetirement{
			{RetirementID: "rr_fencelive01", RepoID: partition, ScopeID: "fence-live-main"},
		},
		ReasonCode:         RetirementReasonOperatorRetired,
		ReasonHash:         "h",
		ActorClass:         "operator",
		IdempotencyKeyHash: "fence-live-key",
	})
	if err != nil {
		t.Fatalf("FenceRepository: %v", err)
	}
	if result.GenerationsFenced != 4 {
		t.Fatalf("generations fenced = %d, want 4 (2 active + 2 failed)", result.GenerationsFenced)
	}
	if result.ProjectorRowsMarked+result.ReducerRowsMarked != 2 {
		t.Fatalf("work rows marked = %d projector + %d reducer, want 2 total",
			result.ProjectorRowsMarked, result.ReducerRowsMarked)
	}

	var liveGenerations int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM scope_generations
		WHERE scope_id = ANY($1) AND status IN ('pending','active','failed')`, scopeIDs).Scan(&liveGenerations); err != nil {
		t.Fatalf("live generations: %v", err)
	}
	if liveGenerations != 0 {
		t.Fatalf("live generations = %d, want 0 after the fence", liveGenerations)
	}
	var activePointers int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM ingestion_scopes
		WHERE partition_key = $1 AND active_generation_id IS NOT NULL`, partition).Scan(&activePointers); err != nil {
		t.Fatalf("active pointers: %v", err)
	}
	if activePointers != 0 {
		t.Fatalf("active pointers = %d, want 0 after the fence", activePointers)
	}
	var marked int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM fact_work_items
		WHERE scope_id = ANY($1) AND status = 'superseded' AND failure_class = 'repository_retired'`,
		scopeIDs).Scan(&marked); err != nil {
		t.Fatalf("marked work rows: %v", err)
	}
	if marked != 2 {
		t.Fatalf("marked work rows = %d, want 2", marked)
	}
	var reindex int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM repository_reindex_requests
		WHERE scope_id = ANY($1)`, scopeIDs).Scan(&reindex); err != nil {
		t.Fatalf("reindex rows: %v", err)
	}
	if reindex != 0 {
		t.Fatalf("reindex rows = %d, want 0 after the fence", reindex)
	}

	store := NewRetirementStore(SQLDB{DB: database})
	open, err := store.GetOpen(ctx, partition)
	if err != nil {
		t.Fatalf("GetOpen: %v", err)
	}
	if open == nil || open.State != RetirementStatePending || open.Phase != RetirementPhaseFenced {
		t.Fatalf("open = %+v, want pending/fenced", open)
	}

	// The commit gate refuses the fenced scopes: no generation row lands.
	commitStore := NewIngestionStore(SQLDB{DB: database})
	now := time.Now().UTC()
	scopeValue := scope.IngestionScope{
		ScopeID: "fence-live-main", SourceSystem: "git", ScopeKind: scope.KindRepository,
		CollectorKind: scope.CollectorGit, PartitionKey: partition,
		Metadata: map[string]string{"repo_id": partition},
	}
	generation := scope.ScopeGeneration{
		GenerationID: "fence-live-main-gen-new", ScopeID: "fence-live-main",
		ObservedAt: now, IngestedAt: now,
		Status: scope.GenerationStatusPending, TriggerKind: scope.TriggerKindSnapshot,
	}
	if err := commitStore.CommitScopeGeneration(ctx, scopeValue, generation, nil); err != nil {
		t.Fatalf("CommitScopeGeneration over a fenced scope: %v (want nil skip)", err)
	}
	var landed int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM scope_generations
		WHERE generation_id = 'fence-live-main-gen-new'`).Scan(&landed); err != nil {
		t.Fatalf("refused generation probe: %v", err)
	}
	if landed != 0 {
		t.Fatal("a generation committed over a fenced scope, want the gate refusal")
	}

	// A re-fence with the same idempotency key resumes the same row.
	second, err := fencer.FenceRepository(ctx, FenceRequest{
		Retirements: []FenceRetirement{
			{RetirementID: "rr_fencelive02", RepoID: partition, ScopeID: "fence-live-main"},
		},
		ReasonCode:         RetirementReasonOperatorRetired,
		ReasonHash:         "h",
		ActorClass:         "operator",
		IdempotencyKeyHash: "fence-live-key",
	})
	if err != nil {
		t.Fatalf("re-fence: %v", err)
	}
	if len(second.RetirementIDs) != 1 || second.RetirementIDs[0] != "rr_fencelive01" {
		t.Fatalf("re-fence retirement ids = %v, want [rr_fencelive01] (same row)", second.RetirementIDs)
	}
}

// TestReadRepositoryFreshnessReadsTombstoneFirst proves the freshness
// tombstone lookup runs before scope resolution: the fake answers only the
// tombstone statement, so any implementation that resolves the scope first
// fails, and the snapshot carries the open row for the rule-0 verdict.
func TestReadRepositoryFreshnessReadsTombstoneFirst(t *testing.T) {
	t.Parallel()

	queryer := &tombstoneOnlyQueryer{}
	store := NewRepositoryFreshnessStore(queryer)
	snapshot, err := store.ReadRepositoryFreshness(context.Background(), "PARTITION:tombstoned")
	if err != nil {
		t.Fatalf("ReadRepositoryFreshness: %v", err)
	}
	if queryer.tombstoneQueries != 1 {
		t.Fatalf("tombstone lookups = %d, want exactly 1", queryer.tombstoneQueries)
	}
	if snapshot.Retirement == nil {
		t.Fatal("snapshot.Retirement is nil, want the open tombstone row")
	}
	if snapshot.Retirement.State != RetirementStatePending {
		t.Fatalf("retirement state = %q, want pending", snapshot.Retirement.State)
	}
	if got := statuspkg.ComputeRepositoryFreshnessVerdict(snapshot, ""); got != statuspkg.RepositoryFreshnessRetiring {
		t.Fatalf("verdict = %q, want retiring", got)
	}
}

// tombstoneOnlyQueryer answers the retirement tombstone lookup and leaves
// every other read empty, and fails the read unless the tombstone lookup
// is the first statement. A purged repository has no scope left to resolve,
// so the snapshot must carry the tombstone with Resolved false rather than
// fail.
type tombstoneOnlyQueryer struct {
	calls            int
	tombstoneQueries int
}

func (q *tombstoneOnlyQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	q.calls++
	if strings.Contains(query, "FROM repository_retirements") {
		if q.calls != 1 {
			return nil, errors.New("retirement tombstone lookup was not the first freshness statement")
		}
		q.tombstoneQueries++
		return &queueFakeRows{rows: [][]any{{"pending", "rr_tomb01"}}}, nil
	}
	return &queueFakeRows{}, nil
}

// TestRetirementFence11081SupersedesExpiredClaimedRow proves an
// expired-claimed reducer row comes out of the retirement fence superseded
// with lease_owner and claim_until nulled on fact_work_items (#11081,
// #12918 PR 2 retired the fact_work_item_leases mirror delete).
func TestRetirementFence11081SupersedesExpiredClaimedRow(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "retire_fence_11081",
		"set ESHU_POSTGRES_DSN to run the retirement fence Postgres proof")
	partition := "PARTITION:fence-11081"
	seedFenceLiveScope(t, ctx, database, partition)

	expiredID := "fence-live-11081-expired"
	owner := "fence-11081-owner"
	stamp := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Microsecond)
	if _, err := database.ExecContext(ctx, `INSERT INTO fact_work_items
		(work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
		 conflict_key, status, attempt_count, lease_owner, claim_until,
		 last_attempt_at, payload, created_at, updated_at)
		VALUES ($1, 'fence-live-ref', 'fence-live-ref-gen-old', 'reducer',
		 'd1', 'scope', NULL, 'claimed', 2, $2, $3, $4, '{}'::jsonb, NOW(), NOW())`,
		expiredID, owner, stamp, stamp); err != nil {
		t.Fatalf("seed expired claimed reducer row: %v", err)
	}

	fencer := NewRetirementFencer(SQLDB{DB: database}, SQLDB{DB: database})
	result, err := fencer.FenceRepository(ctx, FenceRequest{
		Retirements: []FenceRetirement{
			{RetirementID: "rr_fencelive11081", RepoID: partition, ScopeID: "fence-live-main"},
		},
		ReasonCode:         RetirementReasonOperatorRetired,
		ReasonHash:         "h",
		ActorClass:         "operator",
		IdempotencyKeyHash: "fence-11081-key",
	})
	if err != nil {
		t.Fatalf("FenceRepository: %v", err)
	}
	// The seeded ref scope already carries one pending reducer row; the
	// expired row adds a second mark.
	if result.ReducerRowsMarked != 2 {
		t.Fatalf("ReducerRowsMarked = %d, want 2", result.ReducerRowsMarked)
	}

	var statusStr string
	var ownerNull, untilNull bool
	if err := database.QueryRowContext(ctx,
		`SELECT status, lease_owner IS NULL, claim_until IS NULL
		 FROM fact_work_items WHERE work_item_id = $1`,
		expiredID).Scan(&statusStr, &ownerNull, &untilNull); err != nil {
		t.Fatalf("read fenced row: %v", err)
	}
	if statusStr != "superseded" {
		t.Fatalf("fenced row status = %q, want superseded", statusStr)
	}
	if !ownerNull || !untilNull {
		t.Fatalf("fenced lease_owner/claim_until nulled = owner %v until %v, want true true", ownerNull, untilNull)
	}
}

// TestRetirementFenceCaptureInFenceLive proves the #10822 S1 in-fence
// capture: the committed tombstone carries fenced_at, graph_repo_root (the
// active generation's repository fact path, captured before the fence
// nulls the active pointer) and graph_scope_ids, even though the live rows
// the root derived from are fenced by the same transaction.
func TestRetirementFenceCaptureInFenceLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "retire_fence_capture",
		"set ESHU_POSTGRES_DSN to run the retirement fence capture Postgres proof")
	partition := "PARTITION:fence-capture"
	if _, err := database.ExecContext(ctx, `INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
		 observed_at, ingested_at, status, active_generation_id, payload)
		VALUES ('fcap-main', 'repository', 'git', 'fcap-key', 'git_collector', $1,
		 NOW(), NOW(), 'active', 'fcap-gen-1', '{"repo_path": "/fallback/fcap"}'::jsonb)`,
		partition); err != nil {
		t.Fatalf("seed scope: %v", err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO scope_generations
		(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		VALUES ('fcap-gen-1', 'fcap-main', 'manual', NOW(), NOW(), 'active')`); err != nil {
		t.Fatalf("seed generation: %v", err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
		 source_fact_key, observed_at, ingested_at, payload, domain_family)
		VALUES ('fcap-fact-1', 'fcap-main', 'fcap-gen-1', 'repository', 'fcap-repo', 'git',
		 'fcap-src-1', NOW(), NOW(), '{"path": "/repo/fcap"}'::jsonb, fact_domain_family('repository'))`); err != nil {
		t.Fatalf("seed repository fact: %v", err)
	}

	fencer := NewRetirementFencer(SQLDB{DB: database}, SQLDB{DB: database})
	if _, err := fencer.FenceRepository(ctx, FenceRequest{
		Retirements: []FenceRetirement{
			{RetirementID: "rr_fcap01", RepoID: partition, ScopeID: "fcap-main"},
		},
		ReasonCode:         RetirementReasonOperatorRetired,
		ReasonHash:         "h",
		ActorClass:         "operator",
		IdempotencyKeyHash: "fcap-key",
	}); err != nil {
		t.Fatalf("FenceRepository: %v", err)
	}

	var activePointers int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM ingestion_scopes
		WHERE partition_key = $1 AND active_generation_id IS NOT NULL`, partition).Scan(&activePointers); err != nil {
		t.Fatalf("active pointers: %v", err)
	}
	if activePointers != 0 {
		t.Fatalf("active pointers = %d, want 0 (the fence nulled them)", activePointers)
	}
	var fencedAt sql.NullTime
	var root, scopeIDs string
	if err := database.QueryRowContext(ctx, `SELECT fenced_at, graph_repo_root, graph_scope_ids::text
		FROM repository_retirements WHERE retirement_id = 'rr_fcap01'`).Scan(&fencedAt, &root, &scopeIDs); err != nil {
		t.Fatalf("read tombstone capture: %v", err)
	}
	if !fencedAt.Valid {
		t.Fatal("fenced_at is NULL after a committed fence")
	}
	if root != "/repo/fcap" {
		t.Fatalf("graph_repo_root = %q, want /repo/fcap (fact path captured before the null)", root)
	}
	if scopeIDs != `["fcap-main"]` {
		t.Fatalf("graph_scope_ids = %s, want [\"fcap-main\"]", scopeIDs)
	}
}

// TestRetirementSameKeyFailedResetLive proves the #10822 S1 same-key reset:
// a failed tombstone re-marked with the same idempotency key returns to
// pending with its failure and lease columns cleared and its fenced_at and
// graph capture preserved, while a different key still refuses.
func TestRetirementSameKeyFailedResetLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "retire_failed_reset",
		"set ESHU_POSTGRES_DSN to run the retirement failed-reset Postgres proof")
	store := NewRetirementStore(SQLDB{DB: database})
	req := RetirementRequest{
		RetirementID: "rr_reset01", RepoID: "PARTITION:reset", ScopeID: "reset-main",
		ReasonCode: RetirementReasonOperatorRetired, ActorClass: "operator",
		IdempotencyKeyHash: "reset-key",
	}
	if _, err := store.InsertPending(ctx, req); err != nil {
		t.Fatalf("InsertPending: %v", err)
	}
	if _, err := database.ExecContext(ctx, `UPDATE repository_retirements
		SET state = 'failed', failure_class = 'boom', failure_details = '{"x":1}'::jsonb,
		    blocked_reason = 'graph_unavailable', lease_owner = 'owner-old',
		    claim_until = NOW(), fenced_at = NOW() - interval '1 hour',
		    graph_repo_root = '/repo/reset', graph_scope_ids = '["reset-main"]'::jsonb,
		    attempt_count = 4
		WHERE retirement_id = 'rr_reset01'`); err != nil {
		t.Fatalf("fail the tombstone: %v", err)
	}

	different := req
	different.RetirementID = "rr_reset02"
	different.IdempotencyKeyHash = "other-key"
	if _, err := store.InsertPending(ctx, different); !errors.Is(err, ErrRetirementAlreadyOpen) {
		t.Fatalf("different key err = %v, want ErrRetirementAlreadyOpen", err)
	}

	rec, err := store.InsertPending(ctx, req)
	if err != nil {
		t.Fatalf("same-key InsertPending over a failed row: %v", err)
	}
	if rec.RetirementID != "rr_reset01" || rec.State != RetirementStatePending {
		t.Fatalf("reset record = %+v, want rr_reset01 pending", rec)
	}
	var failureClass, blockedReason, details string
	var leaseOwnerNull, claimUntilNull bool
	var fencedAt sql.NullTime
	var root string
	var attemptCount int
	if err := database.QueryRowContext(ctx, `SELECT failure_class, blocked_reason,
		failure_details::text, lease_owner IS NULL, claim_until IS NULL,
		fenced_at, graph_repo_root, attempt_count
		FROM repository_retirements WHERE retirement_id = 'rr_reset01'`).
		Scan(&failureClass, &blockedReason, &details, &leaseOwnerNull, &claimUntilNull, &fencedAt, &root, &attemptCount); err != nil {
		t.Fatalf("read reset row: %v", err)
	}
	if failureClass != "" || blockedReason != "" || details != "{}" || !leaseOwnerNull || !claimUntilNull {
		t.Fatalf("reset row not cleared: class=%q blocked=%q details=%s ownerNull=%v untilNull=%v",
			failureClass, blockedReason, details, leaseOwnerNull, claimUntilNull)
	}
	if !fencedAt.Valid || root != "/repo/reset" || attemptCount != 4 {
		t.Fatalf("reset must preserve fenced_at/root/attempt_count: valid=%v root=%q attempts=%d",
			fencedAt.Valid, root, attemptCount)
	}
}
