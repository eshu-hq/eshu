// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	ownerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
)

// TestCloudResourceStampBackfillConcurrentWritersLive is the #12438
// contention proof: while the stamp backfill pages through more than one
// keyset page of unstamped CloudResource owner rows, concurrent writers
// insert new unstamped owners both behind and ahead of the page cursor and
// swap winners on shared uids through the production order-key upsert. Run
// under -race. The invariants, checked after the writers stop and one final
// repair pass runs:
//
//   - stamp coherence: every stamped row's four stamps describe the fact
//     its own winning_row names as source_fact_id, never a mix of two
//     contributors (the stamp update joins fact_records on the row version
//     being updated, and a builder-stamped winner swap replaces the whole
//     row atomically);
//   - no eligible row stays unstamped once the final repair pass lands,
//     including behind-cursor inserts the in-flight first pass missed;
//   - the marker exists and the stamped summary agrees with the legacy
//     fact-join summary on the final state.
func TestCloudResourceStampBackfillConcurrentWritersLive(t *testing.T) {
	db, ctx := openCloudResourceDisposableQueryLiveDB(t)
	database := storagepostgres.SQLDB{DB: db}

	const (
		scopeID = "aws:cloud:111122223333:us-east-1:s3"
		genID   = "gen-contention"
		// Pre-seeded unstamped owners, > one 500-row backfill page so the
		// first pass holds a live keyset cursor while writers run.
		seedOwners    = 1100
		swapRounds    = 60
		behindInserts = 25
		aheadInserts  = 25
	)
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'aws_cloud', 'aws', 'aws:111122223333', 'aws', $1, now(), now(), 'active', NULL)`, scopeID); err != nil {
		t.Fatalf("insert scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
VALUES ($1, $2, 'active', now(), now(), 'snapshot')`, genID, scopeID); err != nil {
		t.Fatalf("insert generation: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, genID, scopeID); err != nil {
		t.Fatalf("activate generation: %v", err)
	}

	insertFact := func(ctx context.Context, factID string, tombstone bool) error {
		payload, _ := json.Marshal(map[string]any{"resource_type": "aws_s3_bucket", "arn": "arn:aws:s3:::" + factID})
		_, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES ($1, $2, $3, 'aws_resource', $1, '1.0.0', 'aws', 1, 'observed', 'aws', $1, now(), now(), $4, $5::jsonb, fact_domain_family('aws_resource'))`,
			factID, scopeID, genID, tombstone, string(payload))
		return err
	}
	insertOwner := func(ctx context.Context, uid, factID string, stamped bool) error {
		row := map[string]any{
			"uid": uid, "resource_type": "aws_s3_bucket", "collector_kind": "aws",
			"region": "us-east-1", "account_id": "111122223333",
			"arn": "arn:aws:s3:::" + uid, "source_fact_id": factID,
			"management_origin": "observed",
		}
		if stamped {
			row["scope_id"] = scopeID
			row["generation_id"] = genID
			row["source_is_tombstone"] = false
			row["source_payload_appsync_key"] = false
		}
		rowJSON, _ := json.Marshal(row)
		_, err := db.ExecContext(ctx, `
INSERT INTO graph_node_owner (uid, source_order_key, winning_row, updated_at)
VALUES ($1, 'order:' || $1, $2::jsonb, now())`, uid, string(rowJSON))
		return err
	}

	for i := 0; i < seedOwners; i++ {
		uid := fmt.Sprintf("m-%04d", i)
		if err := insertFact(ctx, "f-"+uid, false); err != nil {
			t.Fatalf("seed fact %s: %v", uid, err)
		}
		if err := insertOwner(ctx, uid, "f-"+uid, false); err != nil {
			t.Fatalf("seed owner %s: %v", uid, err)
		}
	}
	// Swap-target facts exist up front so the coherence check can compare
	// stamps against whichever fact the winner ends up naming. Even rounds
	// are tombstones, so a coherence break shows up as a flipped verdict,
	// not just a stale scope.
	for r := 0; r < swapRounds; r++ {
		if err := insertFact(ctx, fmt.Sprintf("f-swap-%02d", r), r%2 == 0); err != nil {
			t.Fatalf("seed swap fact %d: %v", r, err)
		}
	}
	if err := insertOwner(ctx, "u-swap", "f-swap-00", false); err != nil {
		t.Fatalf("seed swap owner: %v", err)
	}

	backfiller := ownerstore.CloudResourceStampBackfiller{DB: database}
	ownerStore := ownerstore.NewGraphNodeOwnerStore()
	// Run every lane from one start barrier, and count the winner changes
	// that actually landed, so a pass that never interleaved a pass with a
	// swap cannot masquerade as contention proof.
	start := make(chan struct{})
	var swapsOwned, swapsLost atomic.Int64
	var passesStamped atomic.Int64
	var writers sync.WaitGroup
	errs := make(chan error, 8)
	report := func(err error) {
		if err != nil {
			select {
			case errs <- err:
			default:
			}
		}
	}

	// One backfiller looping Run passes for the whole contention window,
	// exactly as the production repair cadence does.
	writers.Add(1)
	go func() {
		defer writers.Done()
		<-start
		for i := 0; i < 6; i++ {
			result, err := backfiller.Run(ctx)
			if err != nil {
				report(fmt.Errorf("backfill pass %d: %w", i, err))
				return
			}
			passesStamped.Add(result.RowsStamped)
		}
	}()
	// Winner swaps on one shared uid through the production order-key
	// upsert, alternating stamped (current builder) and unstamped (old
	// replica) winning rows. Strictly increasing order keys make every
	// swap a real winner change.
	writers.Add(1)
	go func() {
		defer writers.Done()
		<-start
		for r := 1; r < swapRounds; r++ {
			row := map[string]any{
				"uid": "u-swap", "resource_type": "aws_s3_bucket", "collector_kind": "aws",
				"region": "us-east-1", "account_id": "111122223333",
				"arn": "arn:aws:s3:::u-swap", "source_fact_id": fmt.Sprintf("f-swap-%02d", r),
				"management_origin": "observed",
			}
			if r%2 == 1 {
				row["scope_id"] = scopeID
				row["generation_id"] = genID
				row["source_is_tombstone"] = false // odd rounds are non-tombstone facts
				row["source_payload_appsync_key"] = false
			}
			raw, _ := json.Marshal(row)
			entry := ownerstore.GraphNodeOwnerEntry{
				// Above the seeded 'order:u-swap' key and strictly
				// increasing, so every swap really changes the winner.
				UID: "u-swap", SourceOrderKey: fmt.Sprintf("order:z-%06d", r), WinningRow: raw,
			}
			tx, err := database.Begin(ctx)
			if err != nil {
				report(fmt.Errorf("swap %d begin: %w", r, err))
				return
			}
			owned, lost, err := ownerStore.ResolveOwnedUIDs(ctx, tx, []ownerstore.GraphNodeOwnerEntry{entry}, time.Now().UTC())
			if err != nil {
				_ = tx.Rollback()
				report(fmt.Errorf("swap %d resolve: %w", r, err))
				return
			}
			if err := tx.Commit(); err != nil {
				report(fmt.Errorf("swap %d commit: %w", r, err))
				return
			}
			swapsOwned.Add(int64(len(owned)))
			swapsLost.Add(int64(lost))
		}
	}()
	// Fresh unstamped inserts behind the cursor (u-behind-* sorts before
	// the pre-seeded m-* range the first pass starts in) and ahead of it
	// (z-ahead-*), the two positions a keyset pass can miss or pick up.
	for _, lane := range []struct {
		prefix string
		count  int
	}{
		{"a-behind", behindInserts},
		{"z-ahead", aheadInserts},
	} {
		writers.Add(1)
		go func() {
			defer writers.Done()
			<-start
			for i := 0; i < lane.count; i++ {
				uid := fmt.Sprintf("%s-%02d", lane.prefix, i)
				if err := insertFact(ctx, "f-"+uid, false); err != nil {
					report(fmt.Errorf("insert fact %s: %w", uid, err))
					return
				}
				if err := insertOwner(ctx, uid, "f-"+uid, false); err != nil {
					report(fmt.Errorf("insert owner %s: %w", uid, err))
					return
				}
			}
		}()
	}
	close(start)
	writers.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent writer: %v", err)
	}
	// Every swap must have really changed the winner during the barrier
	// window, and the looping passes must have stamped rows in that same
	// window; otherwise the lanes never contended and the assertions
	// below would be vacuous.
	if got := swapsOwned.Load(); got != swapRounds-1 {
		t.Fatalf("winner swaps owned = %d lost = %d, want %d owned and 0 lost", got, swapsLost.Load(), swapRounds-1)
	}
	if got := swapsLost.Load(); got != 0 {
		t.Fatalf("winner swaps lost = %d, want 0 (order keys strictly increase)", got)
	}
	if got := passesStamped.Load(); got == 0 {
		t.Fatal("looping backfill passes stamped 0 rows during the contention window")
	}

	// One final repair pass, the same pass the periodic cadence runs.
	if _, err := backfiller.Run(ctx); err != nil {
		t.Fatalf("final repair pass: %v", err)
	}
	complete, err := ownerstore.CloudResourceStampBackfillComplete(ctx, database)
	if err != nil || !complete {
		t.Fatalf("marker after contention = %v, %v; want true, nil", complete, err)
	}

	// Coherence: no stamped row's stamps may describe a different fact
	// than the one its winning_row names.
	var incoherent, unstamped int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FILTER (WHERE coherent IS NOT TRUE), count(*) FILTER (WHERE unstamped)
FROM (
  SELECT
    owner.winning_row->>'generation_id' IS NULL AS unstamped,
    owner.winning_row->>'generation_id' IS NULL OR (
      owner.winning_row->>'scope_id' = fact.scope_id
      AND owner.winning_row->>'generation_id' = fact.generation_id
      AND (owner.winning_row->>'source_is_tombstone')::boolean = fact.is_tombstone
      AND (owner.winning_row->>'source_payload_appsync_key')::boolean =
          COALESCE(fact.payload->>'resource_type' = 'aws_appsync_api_key'
           OR fact.payload->>'data_type' = 'aws_appsync_api_key', FALSE)
    ) AS coherent
  FROM graph_node_owner AS owner
  JOIN fact_records AS fact ON fact.fact_id = owner.winning_row->>'source_fact_id'
  WHERE owner.winning_row->>'resource_type' IS NOT NULL
) AS checked`).Scan(&incoherent, &unstamped); err != nil {
		t.Fatalf("coherence check: %v", err)
	}
	if incoherent != 0 {
		t.Fatalf("%d owner rows carry stamps from a different fact than their winner", incoherent)
	}
	if unstamped != 0 {
		t.Fatalf("%d eligible owner rows still unstamped after the final repair pass", unstamped)
	}

	// Marker gating end to end: the store serves the stamped path and it
	// agrees with the legacy fact-join builder on the contended state.
	filter := CloudResourceSummaryFilter{GroupBy: "resource_type", Limit: 50, AllScopes: true}
	legacySQL, legacyArgs := buildCloudResourceSummaryQueryWithMatches(filter, cloudResourceFactMatches{})
	if !strings.Contains(legacySQL, "JOIN fact_records AS fact ON fact.fact_id = owner.winning_row->>'source_fact_id'") {
		t.Fatalf("legacy builder no longer emits the fact-join query:\n%s", legacySQL)
	}
	var legacyKey string
	var legacyCount, legacyTotal int64
	if err := db.QueryRowContext(ctx, legacySQL, legacyArgs...).Scan(&legacyKey, &legacyCount, &legacyTotal); err != nil {
		t.Fatalf("legacy summary after contention: %v", err)
	}
	served, err := NewPostgresCloudResourceListStore(db).SummarizeCloudResources(ctx, filter)
	if err != nil {
		t.Fatalf("stamped summary after contention: %v", err)
	}
	if served.Total != legacyTotal {
		t.Fatalf("stamped total = %d, legacy total = %d after contention", served.Total, legacyTotal)
	}
	// Live rows: seeded m-* + behind + ahead, plus u-swap only when its
	// final winner (round 59, odd) is not a tombstone.
	wantTotal := int64(seedOwners + behindInserts + aheadInserts + 1)
	if served.Total != wantTotal {
		t.Fatalf("summary total = %d, want %d live rows", served.Total, wantTotal)
	}
	if legacyKey != "aws_s3_bucket" || legacyCount != legacyTotal {
		t.Fatalf("legacy summary group = %q count %d, want all %d rows in aws_s3_bucket", legacyKey, legacyCount, legacyTotal)
	}
}
