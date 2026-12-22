// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #10822 S1 disposable PostgreSQL 18 proof of in-fence graph key/root capture with fenced_at before active_generation_id nulling, and same-key failed->pending reset preserving fenced_at/root/attempt_count while rejecting different keys
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"database/sql"
	"errors"
	"testing"
)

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
