// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement_test

import (
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
)

// TestAdvanceGraphCursorLive is the PG18 proof for the S3 durable
// graph progress (#10822): a counted cursor advance persists the cursor
// and the rows_deleted ledger atomically, the monotonic guard refuses
// a rewind, a phase drift reports ErrPhaseMismatch while a stale
// lease_epoch reports ErrLeaseLost, and the graph_retract -> census ->
// purge advance chain survives a takeover re-claim with the cursor and
// ledger intact.
func TestAdvanceGraphCursorLive(t *testing.T) {
	f := openLiveStore(t)
	f.seedTombstone(t, "rr_graph", "pending", true)

	rec, err := f.store.ClaimNext(f.ctx, "owner-a", time.Minute)
	if err != nil || rec == nil {
		t.Fatalf("ClaimNext = %v, %v", rec, err)
	}
	f.exec(t, `UPDATE repository_retirements SET phase = 'graph_retract' WHERE retirement_id = 'rr_graph'`)

	// Counted advance: cursor and ledger land together.
	if err := f.store.AdvanceGraphCursor(f.ctx, "rr_graph", "owner-a", rec.LeaseEpoch, "graph_retract", 3, "g5_canonical", 12); err != nil {
		t.Fatalf("AdvanceGraphCursor counted: %v", err)
	}
	// Plain advance.
	if err := f.store.AdvanceGraphCursor(f.ctx, "rr_graph", "owner-a", rec.LeaseEpoch, "graph_retract", 4, "", 0); err != nil {
		t.Fatalf("AdvanceGraphCursor plain: %v", err)
	}
	// The G5p skip flag rides the same ledger.
	if err := f.store.AdvanceGraphCursor(f.ctx, "rr_graph", "owner-a", rec.LeaseEpoch, "graph_retract", 5, retirement.ParameterRetractSkippedKey, 1); err != nil {
		t.Fatalf("AdvanceGraphCursor skip flag: %v", err)
	}
	// Monotonic guard: rewinding (or re-advancing the same value)
	// reports a phase/cursor drift, not a lost lease.
	err = f.store.AdvanceGraphCursor(f.ctx, "rr_graph", "owner-a", rec.LeaseEpoch, "graph_retract", 5, "", 0)
	if !errors.Is(err, retirement.ErrPhaseMismatch) {
		t.Fatalf("rewind err = %v, want ErrPhaseMismatch", err)
	}
	// Wrong expected phase: same drift classification.
	err = f.store.AdvanceGraphCursor(f.ctx, "rr_graph", "owner-a", rec.LeaseEpoch, "barrier", 6, "", 0)
	if !errors.Is(err, retirement.ErrPhaseMismatch) {
		t.Fatalf("phase drift err = %v, want ErrPhaseMismatch", err)
	}
	// Stale epoch: lease lost, nothing written.
	err = f.store.AdvanceGraphCursor(f.ctx, "rr_graph", "owner-a", rec.LeaseEpoch-1, "graph_retract", 6, "g6", 99)
	if !errors.Is(err, retirement.ErrLeaseLost) {
		t.Fatalf("stale epoch err = %v, want ErrLeaseLost", err)
	}
	// Wrong owner: lease lost.
	err = f.store.AdvanceGraphCursor(f.ctx, "rr_graph", "owner-x", rec.LeaseEpoch, "graph_retract", 6, "g6", 99)
	if !errors.Is(err, retirement.ErrLeaseLost) {
		t.Fatalf("wrong owner err = %v, want ErrLeaseLost", err)
	}

	// Advance the phase chain, then expire the lease and re-claim: the
	// takeover sees the exact durable graph state.
	if err := f.store.AdvancePhase(f.ctx, "rr_graph", "owner-a", rec.LeaseEpoch, "graph_retract", "census"); err != nil {
		t.Fatalf("AdvancePhase census: %v", err)
	}
	if err := f.store.AdvancePhase(f.ctx, "rr_graph", "owner-a", rec.LeaseEpoch, "census", "purge"); err != nil {
		t.Fatalf("AdvancePhase purge: %v", err)
	}
	f.exec(t, `UPDATE repository_retirements SET claim_until = NOW() - interval '1 minute' WHERE retirement_id = 'rr_graph'`)
	rec2, err := f.store.ClaimNext(f.ctx, "owner-b", time.Minute)
	if err != nil || rec2 == nil {
		t.Fatalf("takeover ClaimNext = %v, %v", rec2, err)
	}
	if rec2.RetirementID != "rr_graph" || !rec2.TookOver {
		t.Fatalf("takeover claim = %+v", rec2)
	}
	if rec2.Phase != "purge" || rec2.GraphStepCursor != 5 {
		t.Fatalf("takeover phase/cursor = %s/%d, want purge/5", rec2.Phase, rec2.GraphStepCursor)
	}
	if rec2.RowsDeleted["g5_canonical"] != 12 || rec2.RowsDeleted[retirement.ParameterRetractSkippedKey] != 1 || rec2.RowsDeleted["g6"] != 0 {
		t.Fatalf("takeover RowsDeleted = %v, want g5_canonical=12 skip=1 and no stale-owner g6 write", rec2.RowsDeleted)
	}
	if rec2.GraphRepoRoot != "/repo/rr_graph" || len(rec2.GraphScopeIDs) != 1 || rec2.GraphScopeIDs[0] != "scope-rr_graph" {
		t.Fatalf("takeover capture = %q %v", rec2.GraphRepoRoot, rec2.GraphScopeIDs)
	}
	// The stale owner stays fenced out after the takeover.
	err = f.store.AdvanceGraphCursor(f.ctx, "rr_graph", "owner-a", rec.LeaseEpoch, "purge", 6, "", 0)
	if !errors.Is(err, retirement.ErrLeaseLost) {
		t.Fatalf("post-takeover stale err = %v, want ErrLeaseLost", err)
	}
}
