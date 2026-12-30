// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"reflect"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	containerimage "github.com/eshu-hq/eshu/go/internal/reducer/container/image/identity"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	completionstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/scope/completion"
)

func TestCrossScopeCompletionRollingUpgradeFailOpen11920Live(t *testing.T) {
	db, ctx := openIsolatedLiveDB(t, "cscope_11920_rolling", "set ESHU_POSTGRES_DSN to run #11920 rolling-upgrade proof")
	now := time.Now().UTC().Truncate(time.Microsecond)
	const (
		owner       = "worker-11920-rolling"
		fanoutOwner = "fanout-11920-rolling"
	)

	queue := reducerqueue.NewReducerQueue(SQLDB{DB: db}, owner, time.Minute)
	queue.Now = func() time.Time { return now }
	store := completionstore.NewCrossScopeCompletionStore(SQLDB{DB: db})
	store.Now = func() time.Time { return now }

	readPendingEvent := func() (unbounded bool, digests, refs, repos []string, items, mergeEpoch int64) {
		t.Helper()
		var rawD, rawR, rawRepo []byte
		if err := db.QueryRowContext(ctx, `
SELECT changed_keys_unbounded,
       array_to_json(changed_digests),
       array_to_json(changed_image_refs),
       array_to_json(changed_repository_ids),
       producer_item_count,
       targeting_merge_epoch
FROM cross_scope_completion_events
WHERE producer_domain = 'container_image_identity' AND status = 'pending'`).Scan(
			&unbounded, &rawD, &rawR, &rawRepo, &items, &mergeEpoch,
		); err != nil {
			t.Fatalf("read pending event: %v", err)
		}
		return unbounded, unmarshalStringArray11920(t, rawD), unmarshalStringArray11920(t, rawR), unmarshalStringArray11920(t, rawRepo), items, mergeEpoch
	}

	ackBoundedProducer := func(workID, scopeID, genID string, digests []string) {
		t.Helper()
		seedActiveScopeGen11920(t, ctx, db, scopeID, genID, now)
		seedClaimedWorkItem11920(t, ctx, db, workID, scopeID, genID, reducer.DomainContainerImageIdentity, owner, 1, now)
		err := queue.Ack(ctx, reducercontract.Intent{
			IntentID: workID, ScopeID: scopeID, GenerationID: genID,
			Domain: reducer.DomainContainerImageIdentity, ClaimEpoch: 1, ClaimedAt: &now,
		}, reducercontract.Result{
			SubSignals:            containerimage.WithSupportChangedSignal(nil, true),
			CrossScopeChangedKeys: reducercontract.BuildCrossScopeChangedKeys(digests, nil, nil, false),
		})
		if err != nil {
			t.Fatalf("ack bounded producer %s: %v", workID, err)
		}
	}

	readSCIInterest := func(workID string) (unbounded, relevant bool, digests, refs, repos []string, ackEpoch int64) {
		t.Helper()
		var rawD, rawR, rawRepo []byte
		if err := db.QueryRowContext(ctx, `
SELECT cross_scope_interest_unbounded,
       cross_scope_producer_relevant,
       array_to_json(interested_digests),
       array_to_json(interested_image_refs),
       array_to_json(interested_repository_ids),
       cross_scope_interest_ack_epoch
FROM fact_work_items
WHERE work_item_id = $1`, workID).Scan(
			&unbounded, &relevant, &rawD, &rawR, &rawRepo, &ackEpoch,
		); err != nil {
			t.Fatalf("read sci interest %s: %v", workID, err)
		}
		return unbounded, relevant, unmarshalStringArray11920(t, rawD), unmarshalStringArray11920(t, rawR), unmarshalStringArray11920(t, rawRepo), ackEpoch
	}

	// Seed a disjoint supply_chain_impact consumer interested only in sha256:zzz.
	seedActiveScopeGen11920(t, ctx, db, "scope-sci-disjoint", "gen-sci-disjoint", now)
	seedClaimedWorkItem11920(t, ctx, db, "sci_disjoint", "scope-sci-disjoint", "gen-sci-disjoint", reducer.DomainSupplyChainImpact, owner, 0, now)
	if err := queue.Ack(ctx, reducercontract.Intent{
		IntentID: "sci_disjoint", ScopeID: "scope-sci-disjoint", GenerationID: "gen-sci-disjoint",
		Domain: reducer.DomainSupplyChainImpact, ClaimedAt: &now,
	}, reducercontract.Result{
		CrossScopeInterest: reducercontract.BuildCrossScopeInterest(
			reducercontract.CrossScopeInterestModeReplace, []string{"sha256:zzz"}, nil, nil, false,
		),
	}); err != nil {
		t.Fatalf("ack sci_disjoint: %v", err)
	}

	// (a) Bounded #11920 pending event coalesced by 093 fallback trigger (legacy
	// producer ACK not bumping cross_scope_completion_ack_epoch) -> flips to
	// unbounded with empty arrays and wakes disjoint consumer.
	ackBoundedProducer("prod_a_new", "scope-a-new", "gen-a-new", []string{"sha256:aaa"})
	seedActiveScopeGen11920(t, ctx, db, "scope-a-legacy", "gen-a-legacy", now)
	seedClaimedWorkItem11920(t, ctx, db, "prod_a_legacy", "scope-a-legacy", "gen-a-legacy", reducer.DomainContainerImageIdentity, owner, 1, now)
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'succeeded',
    provenance_edge_identity_upgrade_required = FALSE,
    container_image_identity_v2_authorized_status = 'succeeded',
    container_image_identity_v3_authorized_status = 'succeeded',
    lease_owner = NULL, claim_until = NULL, updated_at = $1
WHERE work_item_id = 'prod_a_legacy'`, now); err != nil {
		t.Fatalf("legacy 093 trigger ack: %v", err)
	}
	unb, digests, refs, repos, items, _ := readPendingEvent()
	if !unb || len(digests) != 0 || len(refs) != 0 || len(repos) != 0 || items != 2 {
		t.Fatalf("(a) 093 fallback coalesce = unb=%v digests=%v refs=%v repos=%v items=%d, want unbounded=true empty arrays items=2",
			unb, digests, refs, repos, items)
	}
	store.Now = func() time.Time { return now.Add(time.Second) }
	leaseA, ok, err := store.Claim(ctx, fanoutOwner, time.Minute)
	if err != nil || !ok {
		t.Fatalf("(a) claim event = %+v ok=%v err=%v", leaseA, ok, err)
	}
	resA, err := store.Fanout(ctx, leaseA, 500)
	if err != nil || resA.IntentsEnqueued != 1 {
		t.Fatalf("(a) fanout = %+v err=%v, want 1 woken disjoint consumer", resA, err)
	}
	var sciStatus string
	if err := db.QueryRowContext(ctx, `SELECT status FROM fact_work_items WHERE work_item_id = 'sci_disjoint'`).Scan(&sciStatus); err != nil {
		t.Fatalf("(a) read sci_disjoint status: %v", err)
	}
	if sciStatus != "pending" {
		t.Fatalf("(a) sci_disjoint status = %q, want pending", sciStatus)
	}

	// (b) Bounded #11920 pending event coalesced by pre-#11920 rolling pod's
	// legacy INSERT ... ON CONFLICT DO UPDATE (without bumping targeting_merge_epoch)
	// -> BEFORE UPDATE trigger flips changed_keys_unbounded = TRUE and clears arrays.
	ackBoundedProducer("prod_b_new", "scope-b-new", "gen-b-new", []string{"sha256:aaa"})
	if _, err := db.ExecContext(ctx, `
INSERT INTO cross_scope_completion_events (
    producer_domain, producer_item_count, status, visible_at, created_at, updated_at
) VALUES ('container_image_identity', 1, 'pending', $1, $1, $1)
ON CONFLICT (producer_domain) WHERE status IN ('pending', 'retrying') DO UPDATE SET
    producer_item_count = cross_scope_completion_events.producer_item_count + EXCLUDED.producer_item_count,
    updated_at = EXCLUDED.updated_at`, now); err != nil {
		t.Fatalf("(b) legacy rolling upsert: %v", err)
	}
	unb, digests, refs, repos, items, _ = readPendingEvent()
	if !unb || len(digests) != 0 || len(refs) != 0 || len(repos) != 0 || items != 2 {
		t.Fatalf("(b) legacy rolling merge = unb=%v digests=%v refs=%v repos=%v items=%d, want unbounded=true empty arrays items=2",
			unb, digests, refs, repos, items)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM cross_scope_completion_events`); err != nil {
		t.Fatalf("(b) cleanup events: %v", err)
	}

	// (c) #11920 ACK sets bounded interest on supply_chain_impact; reopened and
	// claimed; pre-#11920 rolling pod ACKs with legacy UPDATE status='succeeded'
	// (without bumping cross_scope_interest_ack_epoch) -> BEFORE UPDATE trigger
	// flips unbounded=TRUE, relevant=TRUE, arrays empty.
	seedActiveScopeGen11920(t, ctx, db, "scope-c-sci", "gen-c-sci", now)
	seedClaimedWorkItem11920(t, ctx, db, "sci_c", "scope-c-sci", "gen-c-sci", reducer.DomainSupplyChainImpact, owner, 0, now)
	if err := queue.Ack(ctx, reducercontract.Intent{
		IntentID: "sci_c", ScopeID: "scope-c-sci", GenerationID: "gen-c-sci",
		Domain: reducer.DomainSupplyChainImpact, ClaimedAt: &now,
	}, reducercontract.Result{
		CrossScopeInterest: reducercontract.BuildCrossScopeInterest(
			reducercontract.CrossScopeInterestModeReplace, []string{"sha256:aaa"}, []string{"ghcr.io/org/a:v1"}, []string{"repo-a"}, false,
		),
	}); err != nil {
		t.Fatalf("(c) #11920 ack sci_c: %v", err)
	}
	unb, rel, digests, refs, repos, ackEp := readSCIInterest("sci_c")
	if unb || !rel ||
		!reflect.DeepEqual(digests, []string{"sha256:aaa"}) ||
		!reflect.DeepEqual(refs, []string{"ghcr.io/org/a:v1"}) ||
		!reflect.DeepEqual(repos, []string{"repo-a"}) ||
		ackEp != 1 {
		t.Fatalf("(c) post-#11920 ack = unb=%v rel=%v digests=%v refs=%v repos=%v epoch=%d", unb, rel, digests, refs, repos, ackEp)
	}
	seedClaimedWorkItem11920(t, ctx, db, "sci_c", "scope-c-sci", "gen-c-sci", reducer.DomainSupplyChainImpact, owner, 0, now.Add(time.Second))
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'succeeded', lease_owner = NULL, claim_until = NULL, updated_at = $1
WHERE work_item_id = 'sci_c'`, now.Add(2*time.Second)); err != nil {
		t.Fatalf("(c) legacy sci ack: %v", err)
	}
	unb, rel, digests, refs, repos, ackEp = readSCIInterest("sci_c")
	if !unb || !rel || len(digests) != 0 || len(refs) != 0 || len(repos) != 0 || ackEp != 1 {
		t.Fatalf("(c) post-legacy ack = unb=%v rel=%v digests=%v refs=%v repos=%v epoch=%d, want unbounded=true relevant=true empty arrays epoch=1",
			unb, rel, digests, refs, repos, ackEp)
	}

	// (d) Contrast: #11920 producer coalescing bumps targeting_merge_epoch and
	// preserves bounded union; #11920 consumer ACK bumps cross_scope_interest_ack_epoch
	// and preserves exact bounded/unioned keys.
	ackBoundedProducer("prod_d1", "scope-d1", "gen-d1", []string{"sha256:aaa"})
	ackBoundedProducer("prod_d2", "scope-d2", "gen-d2", []string{"sha256:bbb"})
	unb, digests, _, _, items, mergeEp := readPendingEvent()
	if unb || !reflect.DeepEqual(digests, []string{"sha256:aaa", "sha256:bbb"}) || items != 2 || mergeEp != 1 {
		t.Fatalf("(d) #11920 producer coalesce = unb=%v digests=%v items=%d mergeEp=%d, want false [aaa bbb] 2 1",
			unb, digests, items, mergeEp)
	}

	seedActiveScopeGen11920(t, ctx, db, "scope-d-sci", "gen-d-sci", now)
	seedClaimedWorkItem11920(t, ctx, db, "sci_d", "scope-d-sci", "gen-d-sci", reducer.DomainSupplyChainImpact, owner, 0, now)
	if err := queue.Ack(ctx, reducercontract.Intent{
		IntentID: "sci_d", ScopeID: "scope-d-sci", GenerationID: "gen-d-sci",
		Domain: reducer.DomainSupplyChainImpact, ClaimedAt: &now,
	}, reducercontract.Result{
		CrossScopeInterest: reducercontract.BuildCrossScopeInterest(
			reducercontract.CrossScopeInterestModeReplace, []string{"sha256:aaa"}, nil, nil, false,
		),
	}); err != nil {
		t.Fatalf("(d) sci_d replace ack: %v", err)
	}
	t2 := now.Add(time.Second)
	queue.Now = func() time.Time { return t2 }
	seedClaimedWorkItem11920(t, ctx, db, "sci_d", "scope-d-sci", "gen-d-sci", reducer.DomainSupplyChainImpact, owner, 0, t2)
	if err := queue.AckBatch(ctx, []reducercontract.Intent{{
		IntentID: "sci_d", ScopeID: "scope-d-sci", GenerationID: "gen-d-sci",
		Domain: reducer.DomainSupplyChainImpact, ClaimedAt: &t2,
	}}, []reducercontract.Result{{
		CrossScopeInterest: reducercontract.BuildCrossScopeInterest(
			reducercontract.CrossScopeInterestModeUnion, []string{"sha256:bbb"}, nil, nil, false,
		),
	}}); err != nil {
		t.Fatalf("(d) sci_d union batch ack: %v", err)
	}
	unb, rel, digests, _, _, ackEp = readSCIInterest("sci_d")
	if unb || !rel || !reflect.DeepEqual(digests, []string{"sha256:aaa", "sha256:bbb"}) || ackEp != 2 {
		t.Fatalf("(d) sci_d union result = unb=%v rel=%v digests=%v ackEp=%d, want false true [aaa bbb] 2",
			unb, rel, digests, ackEp)
	}

	// (e) #13175: a Stage 2B cutover vuln-intel:// Ack must not mass-reopen on
	// later cross-scope completion events. RED control first: Acking with a nil
	// CrossScopeInterest (the pre-fix handleVulnIntelStage2B result) takes the
	// legacy Ack path, migration 382 flips cross_scope_interest_unbounded=TRUE,
	// and the next fan-out reopens the row. GREEN: Acking with the bounded
	// empty Replace interest the fixed handler returns keeps unbounded=FALSE
	// and producer_relevant=FALSE, and neither a bounded nor an unbounded
	// producer event reopens it, while an interested asset row still reopens.
	if _, err := db.ExecContext(ctx, `DELETE FROM cross_scope_completion_events`); err != nil {
		t.Fatalf("(e) cleanup events: %v", err)
	}
	readRow13175 := func(workID string) (status, reason string) {
		t.Helper()
		if err := db.QueryRowContext(ctx, `
SELECT status, COALESCE(last_requeue_reason, '')
FROM fact_work_items WHERE work_item_id = $1`, workID).Scan(&status, &reason); err != nil {
			t.Fatalf("(e) read row %s: %v", workID, err)
		}
		return status, reason
	}
	fanoutOnce13175 := func(at time.Time) {
		t.Helper()
		store.Now = func() time.Time { return at }
		lease, ok, err := store.Claim(ctx, fanoutOwner, time.Minute)
		if err != nil || !ok {
			t.Fatalf("(e) claim event = %+v ok=%v err=%v", lease, ok, err)
		}
		if _, err := store.Fanout(ctx, lease, 500); err != nil {
			t.Fatalf("(e) fanout: %v", err)
		}
	}
	ackSCI13175 := func(workID, scopeID, genID string, at time.Time, interest *reducercontract.CrossScopeInterest) {
		t.Helper()
		queue.Now = func() time.Time { return at }
		seedActiveScopeGen11920(t, ctx, db, scopeID, genID, at)
		seedClaimedWorkItem11920(t, ctx, db, workID, scopeID, genID, reducer.DomainSupplyChainImpact, owner, 0, at)
		if err := queue.Ack(ctx, reducercontract.Intent{
			IntentID: workID, ScopeID: scopeID, GenerationID: genID,
			Domain: reducer.DomainSupplyChainImpact, ClaimedAt: &at,
		}, reducercontract.Result{CrossScopeInterest: interest}); err != nil {
			t.Fatalf("(e) ack %s: %v", workID, err)
		}
	}

	redNow := now.Add(20 * time.Second)
	ackSCI13175("sci_13175_red", "vuln-intel://nvd/cve-13175-red", "gen-13175-red", redNow, nil)
	unb, rel, digests, refs, repos, _ = readSCIInterest("sci_13175_red")
	if !unb || !rel || len(digests) != 0 || len(refs) != 0 || len(repos) != 0 {
		t.Fatalf("(e) RED nil-interest ack = unb=%v rel=%v digests=%v refs=%v repos=%v, want unbounded=true relevant=true empty arrays (migration 382 trigger)",
			unb, rel, digests, refs, repos)
	}
	ackBoundedProducer("prod_13175_red", "scope-13175-red-prod", "gen-13175-red-prod", []string{"sha256:13175-target"})
	fanoutOnce13175(redNow.Add(time.Second))
	if status, reason := readRow13175("sci_13175_red"); status != "pending" || reason != "completion_wake" {
		t.Fatalf("(e) RED fanout row = status=%q reason=%q, want pending/completion_wake", status, reason)
	}

	greenNow := now.Add(30 * time.Second)
	cutoverInterest := reducercontract.BuildCrossScopeInterest(
		reducercontract.CrossScopeInterestModeReplace, nil, nil, nil, false,
	)
	ackSCI13175("sci_13175_green", "vuln-intel://nvd/cve-13175-green", "gen-13175-green", greenNow, cutoverInterest)
	unb, rel, digests, refs, repos, _ = readSCIInterest("sci_13175_green")
	if unb || rel || len(digests) != 0 || len(refs) != 0 || len(repos) != 0 {
		t.Fatalf("(e) GREEN cutover ack = unb=%v rel=%v digests=%v refs=%v repos=%v, want unbounded=false relevant=false empty arrays",
			unb, rel, digests, refs, repos)
	}
	assetInterest := reducercontract.BuildCrossScopeInterest(
		reducercontract.CrossScopeInterestModeReplace, []string{"sha256:13175-target"}, nil, nil, false,
	)
	ackSCI13175("sci_13175_asset", "repo:asset-13175", "gen-13175-asset", greenNow, assetInterest)
	ackBoundedProducer("prod_13175_green_bounded", "scope-13175-green-prod", "gen-13175-green-prod", []string{"sha256:13175-target"})
	fanoutOnce13175(greenNow.Add(time.Second))
	if status, reason := readRow13175("sci_13175_green"); status != "succeeded" || reason != "" {
		t.Fatalf("(e) GREEN bounded fanout cutover row = status=%q reason=%q, want succeeded with no requeue reason (0 cutover rows reopened)", status, reason)
	}
	if status, reason := readRow13175("sci_13175_asset"); status != "pending" || reason != "completion_wake" {
		t.Fatalf("(e) GREEN bounded fanout asset row = status=%q reason=%q, want pending/completion_wake", status, reason)
	}

	unbNow := now.Add(40 * time.Second)
	ackSCI13175("sci_13175_asset", "repo:asset-13175", "gen-13175-asset", unbNow, assetInterest)
	queue.Now = func() time.Time { return unbNow }
	seedActiveScopeGen11920(t, ctx, db, "scope-13175-unb-prod", "gen-13175-unb-prod", unbNow)
	seedClaimedWorkItem11920(t, ctx, db, "prod_13175_unb", "scope-13175-unb-prod", "gen-13175-unb-prod", reducer.DomainContainerImageIdentity, owner, 1, unbNow)
	if err := queue.Ack(ctx, reducercontract.Intent{
		IntentID: "prod_13175_unb", ScopeID: "scope-13175-unb-prod", GenerationID: "gen-13175-unb-prod",
		Domain: reducer.DomainContainerImageIdentity, ClaimEpoch: 1, ClaimedAt: &unbNow,
	}, reducercontract.Result{
		SubSignals: containerimage.WithSupportChangedSignal(nil, true),
	}); err != nil {
		t.Fatalf("(e) ack unbounded producer: %v", err)
	}
	fanoutOnce13175(unbNow.Add(time.Second))
	if status, reason := readRow13175("sci_13175_green"); status != "succeeded" || reason != "" {
		t.Fatalf("(e) GREEN unbounded fanout cutover row = status=%q reason=%q, want succeeded with no requeue reason (0 cutover rows reopened)", status, reason)
	}
	if status, reason := readRow13175("sci_13175_asset"); status != "pending" || reason != "completion_wake" {
		t.Fatalf("(e) GREEN unbounded fanout asset row = status=%q reason=%q, want pending/completion_wake", status, reason)
	}
}
