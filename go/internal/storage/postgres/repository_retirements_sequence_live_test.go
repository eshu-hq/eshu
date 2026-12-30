// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	retirementrunner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
	retirementstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement/store"
)

// TestRetirementFenceThenPurgeLive proves the operator trigger's store
// sequence against real Postgres: FenceRepository marks and fences one
// seeded repository, then PurgeRetired purges exactly that fenced
// repository to complete. The purge live tests seed their tombstone with
// the standalone mark, so this is the only live proof of the designed
// mark-then-fence-then-purge order the trigger (#8602) invokes.
func TestRetirementFenceThenPurgeLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "retire_trigger_seq",
		"set ESHU_POSTGRES_DSN to run the retirement trigger-sequence Postgres proof")
	partition := "PARTITION:trigger-live"
	scopeIDs := seedPurgeLiveScope(t, ctx, database, partition)

	fencer := retirementstore.NewRetirementFencer(SQLDB{DB: database}, SQLDB{DB: database})
	fenced, err := fencer.FenceRepository(ctx, retirementstore.FenceRequest{
		Retirements: []retirementstore.FenceRetirement{{
			RetirementID: "rr_trigger_live",
			RepoID:       partition,
			ScopeID:      scopeIDs[0],
		}},
		ReasonCode:         retirementstore.RetirementReasonOperatorRetired,
		ReasonHash:         "sha256:live-reason",
		ActorClass:         "operator",
		ActorIDHash:        "sha256:live-actor",
		IdempotencyKeyHash: "sha256:live-key",
	})
	if err != nil {
		t.Fatalf("FenceRepository: %v", err)
	}
	if len(fenced.RepoIDs) != 1 || fenced.RepoIDs[0] != partition {
		t.Fatalf("fenced repos = %v, want [%s]", fenced.RepoIDs, partition)
	}

	store := retirementstore.NewRetirementStore(SQLDB{DB: database})
	open, err := store.GetOpen(ctx, partition)
	if err != nil {
		t.Fatalf("GetOpen after fence: %v", err)
	}
	if open == nil {
		t.Fatal("no open tombstone after the fence")
	}
	if open.State != retirementstore.RetirementStatePending || open.Phase != retirementstore.RetirementPhaseFenced {
		t.Fatalf("tombstone = %s/%s, want pending/fenced", open.State, open.Phase)
	}

	purger := retirementstore.NewRetirementPurger(SQLDB{DB: database}, SQLDB{DB: database})
	purged, err := purger.PurgeRetired(ctx, retirementstore.PurgeRequest{RepoIDs: fenced.RepoIDs})
	if err != nil {
		t.Fatalf("PurgeRetired: %v", err)
	}
	if len(purged.Blocked) != 0 {
		t.Fatalf("blocked = %+v, want none on terminal generations", purged.Blocked)
	}
	if len(purged.Completed) != 1 || purged.Completed[0] != partition {
		t.Fatalf("completed = %v, want [%s]", purged.Completed, partition)
	}

	complete, err := store.GetOpen(ctx, partition)
	if err != nil {
		t.Fatalf("GetOpen after purge: %v", err)
	}
	if complete == nil || complete.State != retirementstore.RetirementStateComplete {
		t.Fatalf("tombstone after purge = %+v, want complete", complete)
	}
}

// TestRetirementTriggerSequenceRefusesUnfencedLive proves the trigger's
// second acceptance refusal against real Postgres: purging a repository
// the fence never marked fails with ErrRetirementNoOpenTombstone and
// writes nothing.
func TestRetirementTriggerSequenceRefusesUnfencedLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "retire_trigger_unfenced",
		"set ESHU_POSTGRES_DSN to run the retirement unfenced-refusal Postgres proof")
	purger := retirementstore.NewRetirementPurger(SQLDB{DB: database}, SQLDB{DB: database})
	_, err := purger.PurgeRetired(ctx,
		retirementstore.PurgeRequest{RepoIDs: []string{"PARTITION:trigger-never-fenced"}})
	if err == nil {
		t.Fatal("PurgeRetired on an unfenced repository succeeded, want ErrRetirementNoOpenTombstone")
	}
	if !errors.Is(err, retirementstore.ErrRetirementNoOpenTombstone) {
		t.Fatalf("error = %v, want ErrRetirementNoOpenTombstone", err)
	}
}

// claimedPurgeAdapter adapts RetirementPurger to the runner's purge seam
// for the claimed purge live proof, mirroring the reducer wiring adapter.
type claimedPurgeAdapter struct {
	purger retirementstore.RetirementPurger
}

func (a claimedPurgeAdapter) PurgeClaimedRetirement(
	ctx context.Context, req retirementrunner.ClaimedPurgeRequest,
) (retirementrunner.ClaimedPurgeResult, error) {
	result, err := a.purger.PurgeClaimedRetirement(ctx, retirementstore.ClaimedPurgeRequest{
		RetirementID: req.RetirementID, LeaseOwner: req.LeaseOwner,
		LeaseEpoch: req.LeaseEpoch, ClaimUntil: req.ClaimUntil,
	})
	if err != nil {
		return retirementrunner.ClaimedPurgeResult{}, err
	}
	out := retirementrunner.ClaimedPurgeResult{
		Completed: result.Completed, GenerationsPurged: result.GenerationsPurged,
		ScopesDeleted:        result.ScopesDeleted,
		TaintNodesPruned:     result.RowsDeleted["code_taint_evidence_projected_node"],
		InterprocEdgesPruned: result.RowsDeleted["code_interproc_projected_edge"],
		RowsDeleted:          result.RowsDeleted,
	}
	if result.Blocked != nil {
		out.BlockedReason = result.Blocked.Reason
		out.BlockingStatuses = result.Blocked.Statuses
	}
	return out, nil
}

// seedClaimedLedgerRows writes the post-census ledger rows the claimed
// purge must prune or preserve: the retired scopes' repository-scoped
// taint/interproc rows go, the global fixpoint's interproc rows, every
// projected_source_edge row, and the sibling scope's rows stay.
func seedClaimedLedgerRows(t *testing.T, ctx context.Context, database *sql.DB, retiredScope, siblingScope string) {
	t.Helper()
	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload) VALUES ($1, 'repository', 'git', 'key-sibling', 'git_collector', 'PARTITION:sibling-live', NOW(), NOW(), 'active', NULL, '{}'::jsonb)`, []any{siblingScope}},
		{`INSERT INTO code_taint_evidence_projected_node (evidence_source, scope_id, generation_id, node_uid, updated_at) VALUES ('reducer/code-taint', $1, 'gen-old', 'node-retired', NOW())`, []any{retiredScope}},
		{`INSERT INTO code_taint_evidence_projected_node (evidence_source, scope_id, generation_id, node_uid, updated_at) VALUES ('reducer/code-taint', $1, 'gen-live', 'node-sibling', NOW())`, []any{siblingScope}},
		{`INSERT INTO code_interproc_projected_edge (evidence_source, scope_id, generation_id, source_function_uid, updated_at) VALUES ('reducer/code-interproc', $1, 'gen-old', 'fn-retired', NOW())`, []any{retiredScope}},
		{`INSERT INTO code_interproc_projected_edge (evidence_source, scope_id, generation_id, source_function_uid, updated_at) VALUES ('reducer/code-value-flow', $1, 'gen-old', 'fn-fixpoint', NOW())`, []any{retiredScope}},
		{`INSERT INTO code_interproc_projected_edge (evidence_source, scope_id, generation_id, source_function_uid, updated_at) VALUES ('reducer/code-interproc', $1, 'gen-live', 'fn-sibling', NOW())`, []any{siblingScope}},
		{`INSERT INTO projected_source_edge (evidence_source, scope_id, generation_id, source_uid, updated_at) VALUES ('reducer/aws-relationships', $1, 'gen-old', 'uid-retired', NOW())`, []any{retiredScope}},
	} {
		if _, err := database.ExecContext(ctx, stmt.query, stmt.args...); err != nil {
			t.Fatalf("seed claimed ledger %q: %v", stmt.query[:40], err)
		}
	}
}

// TestRetirementClaimedPurgeFinalizeLive is the #10822 S4 live proof:
// the lease-guarded single-transaction purge completes the tombstone,
// merges rows_deleted additively over the barrier and graph-stage
// counts, prunes exactly the repository-scoped taint/interproc ledger
// rows, and preserves the fixpoint, projected_source_edge, and sibling
// rows. A stale owner and a stale epoch each fail ErrLeaseLost with
// every delete rolled back, and the runner stage parks
// claim_fence_busy inside the takeover safety window before completing
// once it has passed.
func TestRetirementClaimedPurgeFinalizeLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "retire_claimed_purge",
		"set ESHU_POSTGRES_DSN to run the retirement claimed purge Postgres proof")
	partition := "PARTITION:claimed-live"
	scopeIDs := seedPurgeLiveScope(t, ctx, database, partition)
	siblingScope := "sibling-live-main"
	seedClaimedLedgerRows(t, ctx, database, scopeIDs[0], siblingScope)

	store := retirementstore.NewRetirementStore(SQLDB{DB: database})
	if _, err := store.InsertPending(ctx, retirementstore.RetirementRequest{
		RetirementID: "rr_claimed_live", RepoID: partition, ScopeID: scopeIDs[0],
		ReasonCode: retirementstore.RetirementReasonOperatorRetired, ActorClass: "operator",
		IdempotencyKeyHash: "claimed-live-key",
	}); err != nil {
		t.Fatalf("InsertPending: %v", err)
	}
	if _, err := database.ExecContext(ctx, `UPDATE repository_retirements
		SET state = 'running', phase = 'purge', lease_owner = 'owner-a', lease_epoch = 3,
			claim_until = NOW() + interval '5 minutes',
			rows_deleted = '{"shared_projection_intents":11,"shared_projection_unroutable_intents":3,"g5_canonical":6,"parameter_retract_skipped":1}'::jsonb
		WHERE retirement_id = 'rr_claimed_live'`); err != nil {
		t.Fatalf("claim tombstone: %v", err)
	}
	purger := retirementstore.NewRetirementPurger(SQLDB{DB: database}, SQLDB{DB: database})
	req := retirementstore.ClaimedPurgeRequest{RetirementID: "rr_claimed_live", LeaseOwner: "owner-a", LeaseEpoch: 3}

	// Stale owner and stale epoch: ErrLeaseLost, zero deletes, tombstone
	// untouched.
	stale := req
	stale.LeaseOwner = "owner-old"
	if _, err := purger.PurgeClaimedRetirement(ctx, stale); !errors.Is(err, pgretirement.ErrLeaseLost) {
		t.Fatalf("stale owner err = %v, want ErrLeaseLost", err)
	}
	stale = req
	stale.LeaseEpoch = 2
	if _, err := purger.PurgeClaimedRetirement(ctx, stale); !errors.Is(err, pgretirement.ErrLeaseLost) {
		t.Fatalf("stale epoch err = %v, want ErrLeaseLost", err)
	}
	if count := liveCount(t, ctx, database, `SELECT count(*) FROM ingestion_scopes WHERE scope_id = ANY($1)`, scopeIDs); count != 2 {
		t.Fatalf("retired scopes after stale attempts = %d, want 2 (all deletes rolled back)", count)
	}
	if count := liveCount(t, ctx, database, `SELECT count(*) FROM code_taint_evidence_projected_node WHERE scope_id = $1`, scopeIDs[0]); count != 1 {
		t.Fatalf("taint rows after stale attempts = %d, want 1", count)
	}
	var state, phase string
	if err := database.QueryRowContext(ctx, `SELECT state, phase FROM repository_retirements WHERE retirement_id = 'rr_claimed_live'`).Scan(&state, &phase); err != nil {
		t.Fatalf("read tombstone: %v", err)
	}
	if state != "running" || phase != "purge" {
		t.Fatalf("tombstone after stale attempts = %s/%s, want running/purge", state, phase)
	}

	// Inside the takeover safety window the runner stage parks and the
	// purger never runs; past the window it finalizes.
	stage := &retirementrunner.PurgeStage{Purger: claimedPurgeAdapter{purger: purger}}
	rec := &pgretirement.ClaimedRetirement{
		RetirementID: "rr_claimed_live", RepoID: partition, ScopeID: scopeIDs[0],
		State: "running", Phase: "purge", LeaseOwner: "owner-a", LeaseEpoch: 3,
		ClaimUntil: time.Now().Add(5 * time.Minute), TakeoverAt: time.Now(),
	}
	err := stage.Run(ctx, rec)
	var parkErr *retirementrunner.ParkError
	if !errors.As(err, &parkErr) || parkErr.Reason != retirementrunner.BlockedClaimFenceBusy {
		t.Fatalf("in-window stage err = %v, want claim_fence_busy park", err)
	}
	if count := liveCount(t, ctx, database, `SELECT count(*) FROM ingestion_scopes WHERE scope_id = ANY($1)`, scopeIDs); count != 2 {
		t.Fatalf("retired scopes inside window = %d, want 2 (finalize is unsafe yet)", count)
	}
	rec.TakeoverAt = time.Now().Add(-2 * retirementrunner.DefaultMaxGraphStatementTimeout)
	if err := stage.Run(ctx, rec); err != nil {
		t.Fatalf("past-window stage: %v", err)
	}
	if rec.State != "complete" || rec.Phase != "done" {
		t.Fatalf("rec = %s/%s, want complete/done", rec.State, rec.Phase)
	}

	// Finalize landed: terminal state, lease cleared, retired_at set,
	// and the additive ledger kept every prior count (the sweep
	// recounted 2 seeded shared intents, so 11 becomes 13, never 2).
	var leaseOwner sql.NullString
	var claimUntil, retiredAt sql.NullTime
	var ledgerJSON string
	if err := database.QueryRowContext(ctx, `SELECT state, phase, retired_at, lease_owner, claim_until, rows_deleted::text
		FROM repository_retirements WHERE retirement_id = 'rr_claimed_live'`).
		Scan(&state, &phase, &retiredAt, &leaseOwner, &claimUntil, &ledgerJSON); err != nil {
		t.Fatalf("read finalized tombstone: %v", err)
	}
	if state != retirementstore.RetirementStateComplete || phase != retirementstore.RetirementPhaseDone || !retiredAt.Valid || leaseOwner.Valid || claimUntil.Valid {
		t.Fatalf("finalized tombstone = %s/%s retired=%v lease=%v claim=%v", state, phase, retiredAt.Valid, leaseOwner.Valid, claimUntil.Valid)
	}
	var ledger map[string]int64
	if err := json.Unmarshal([]byte(ledgerJSON), &ledger); err != nil {
		t.Fatalf("finalized ledger: %v", err)
	}
	if ledger["shared_projection_intents"] != 13 || ledger["shared_projection_unroutable_intents"] != 5 ||
		ledger["g5_canonical"] != 6 || ledger["parameter_retract_skipped"] != 1 {
		t.Fatalf("finalized ledger lost prior stage counts: %v", ledger)
	}
	if ledger["code_taint_evidence_projected_node"] != 1 || ledger["code_interproc_projected_edge"] != 1 ||
		ledger["ingestion_scopes"] != 2 {
		t.Fatalf("finalized ledger prune counts = %v", ledger)
	}

	// Pruned exactly the retired scopes' repository-scoped rows.
	for query, want := range map[string]int64{
		`SELECT count(*) FROM ingestion_scopes WHERE scope_id = ANY($1)`: 0,
	} {
		if count := liveCount(t, ctx, database, query, scopeIDs); count != want {
			t.Fatalf("%q = %d, want %d", query, count, want)
		}
	}
	for _, check := range []struct {
		name, query string
		arg         any
		want        int64
	}{
		{"taint retired pruned", `SELECT count(*) FROM code_taint_evidence_projected_node WHERE evidence_source = 'reducer/code-taint' AND scope_id = $1`, scopeIDs[0], 0},
		{"taint sibling kept", `SELECT count(*) FROM code_taint_evidence_projected_node WHERE scope_id = $1`, siblingScope, 1},
		{"interproc retired pruned", `SELECT count(*) FROM code_interproc_projected_edge WHERE evidence_source = 'reducer/code-interproc' AND scope_id = $1`, scopeIDs[0], 0},
		{"fixpoint kept", `SELECT count(*) FROM code_interproc_projected_edge WHERE evidence_source = 'reducer/code-value-flow' AND scope_id = $1`, scopeIDs[0], 1},
		{"interproc sibling kept", `SELECT count(*) FROM code_interproc_projected_edge WHERE scope_id = $1`, siblingScope, 1},
		{"projected_source_edge kept", `SELECT count(*) FROM projected_source_edge WHERE scope_id = $1`, scopeIDs[0], 1},
		{"sibling scope kept", `SELECT count(*) FROM ingestion_scopes WHERE scope_id = $1`, siblingScope, 1},
	} {
		if count := liveCount(t, ctx, database, check.query, check.arg); count != check.want {
			t.Fatalf("%s = %d, want %d", check.name, count, check.want)
		}
	}

	// A repeat claimed purge on the completed row is idempotent.
	again, err := purger.PurgeClaimedRetirement(ctx, req)
	if err != nil || !again.Completed || !again.AlreadyComplete {
		t.Fatalf("repeat claimed purge = %+v, %v; want idempotent completion", again, err)
	}
}
