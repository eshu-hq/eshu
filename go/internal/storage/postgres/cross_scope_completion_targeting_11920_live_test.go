// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	pgcontainerimage "github.com/eshu-hq/eshu/go/internal/storage/postgres/containerimage"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	containerimage "github.com/eshu-hq/eshu/go/internal/reducer/container/image/identity"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine"
	crossscope "github.com/eshu-hq/eshu/go/internal/reducer/engine/cross/scope"
	completionstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/scope/completion"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func seedActiveScopeGen11920(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string, now time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
) VALUES ($1, 'repository', 'git', $1, 'reducer', $1, $3, $3, 'active', $2)
ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = EXCLUDED.active_generation_id`, scopeID, genID, now); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, is_delta, observed_at, ingested_at, status)
VALUES ($2, $1, 'synthetic', FALSE, $3, $3, 'active')
ON CONFLICT (generation_id) DO NOTHING`, scopeID, genID, now); err != nil {
		t.Fatalf("seed generation %s/%s: %v", scopeID, genID, err)
	}
}

func seedClaimedWorkItem11920(
	t *testing.T, ctx context.Context, db *sql.DB,
	workID, scopeID, genID string, domain reducercontract.Domain, owner string, epoch int64, now time.Time,
) {
	t.Helper()
	v2Req, v3Req, v2St, v3St := false, false, "", ""
	if domain == reducer.DomainContainerImageIdentity {
		v2Req, v3Req, v2St, v3St = true, true, "claimed", "claimed"
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, lease_owner, claim_until, last_attempt_at,
    container_image_identity_claim_epoch,
    container_image_identity_v2_required, container_image_identity_v2_authorized_status,
    container_image_identity_v3_required, container_image_identity_v3_authorized_status,
    payload, created_at, updated_at
) VALUES ($1,$2,$3,'reducer',$4,'claimed',1,$5,$6,$7,$8,$9,$10,$11,$12,'{}'::jsonb,$7,$7)
ON CONFLICT (work_item_id) DO UPDATE SET
    status='claimed', lease_owner=EXCLUDED.lease_owner, claim_until=EXCLUDED.claim_until,
    last_attempt_at=EXCLUDED.last_attempt_at,
    container_image_identity_claim_epoch=EXCLUDED.container_image_identity_claim_epoch,
    container_image_identity_v2_authorized_status=EXCLUDED.container_image_identity_v2_authorized_status,
    container_image_identity_v3_authorized_status=EXCLUDED.container_image_identity_v3_authorized_status,
    updated_at=EXCLUDED.updated_at`,
		workID, scopeID, genID, string(domain), owner, now.Add(time.Hour), now, epoch,
		v2Req, v2St, v3Req, v3St); err != nil {
		t.Fatalf("seed claimed work item %s: %v", workID, err)
	}
}

func unmarshalStringArray11920(t *testing.T, raw []byte) []string {
	t.Helper()
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal text[] json %q: %v", string(raw), err)
	}
	return out
}

func TestCrossScopeCompletionOptionBSemanticHashLive(t *testing.T) {
	db, ctx := openIsolatedLiveDB(t, "cscope_11920_optb", "set ESHU_POSTGRES_DSN to run #11920 Option B live proof")
	now := time.Now().UTC().Truncate(time.Microsecond)
	const (
		scopeID = "oci-registry://ghcr.io/org/optb"
		genID   = "gen-11920-optb"
		workID  = "reducer_11920_optb_identity"
		owner   = "worker-11920-optb"
	)
	seedActiveScopeGen11920(t, ctx, db, scopeID, genID, now)
	if _, err := db.ExecContext(ctx, `
INSERT INTO container_image_identity_storage_cutover (singleton, identity_format, cutover_at)
VALUES (TRUE, 'digest_v3', $1)
ON CONFLICT (singleton) DO UPDATE SET identity_format = 'digest_v3', cutover_at = $1`, now); err != nil {
		t.Fatalf("set digest_v3 cutover: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO container_image_identity_scope_state (scope_id, active_generation_id, activation_epoch, updated_at)
VALUES ($1, $2, 1, $3)
ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = EXCLUDED.active_generation_id, activation_epoch = 1`, scopeID, genID, now); err != nil {
		t.Fatalf("seed identity scope state: %v", err)
	}

	writer := containerimage.PostgresContainerImageIdentitySupportWriter{
		ClaimedExecer: pgcontainerimage.ContainerImageIdentityClaimedExecer{DB: SQLDB{DB: db}},
		Now:           func() time.Time { return now },
	}
	queue := reducerqueue.NewReducerQueue(SQLDB{DB: db}, owner, time.Minute)
	queue.Now = func() time.Time { return now }
	publish := func(epoch int64, ts time.Time, decision containerimage.ContainerImageIdentityDecision) containerimage.ContainerImageIdentityWriteResult {
		t.Helper()
		queue.Now = func() time.Time { return ts }
		seedClaimedWorkItem11920(t, ctx, db, workID, scopeID, genID, reducer.DomainContainerImageIdentity, owner, epoch, ts)
		res, err := writer.WriteContainerImageIdentityDecisions(ctx, containerimage.ContainerImageIdentityWrite{
			IntentID: workID, ClaimEpoch: epoch, ActivationEpoch: 1, ScopeID: scopeID, GenerationID: genID,
			SourceSystem: "oci", Cause: "test", EvidenceAsOf: ts,
			Decisions: []containerimage.ContainerImageIdentityDecision{decision},
		})
		if err != nil {
			t.Fatalf("write epoch %d: %v", epoch, err)
		}
		var keys *reducercontract.CrossScopeChangedKeys
		if res.SupportChanged {
			keys = reducercontract.BuildCrossScopeChangedKeys(res.ChangedDigests, res.ChangedImageRefs, res.ChangedRepositoryIDs, res.ChangedKeysUnbounded)
		}
		if err := queue.Ack(ctx, reducercontract.Intent{
			IntentID: workID, Domain: reducer.DomainContainerImageIdentity, ClaimEpoch: epoch, ClaimedAt: &ts,
		}, reducercontract.Result{
			SubSignals:            containerimage.WithSupportChangedSignal(nil, res.SupportChanged),
			CrossScopeChangedKeys: keys,
		}); err != nil {
			t.Fatalf("ack epoch %d: %v", epoch, err)
		}
		return res
	}

	// 1. First publish: last_semantic_hash IS NULL, last_set_id IS NULL -> exact bounded keys (#11987).
	res1 := publish(1, now, containerimage.ContainerImageIdentityDecision{
		Digest: "sha256:d1", ImageRef: "ghcr.io/org/app:v1", RepositoryID: "github.com/org/app",
		Outcome: reducercontract.ContainerImageIdentityExactDigest, CanonicalWrites: 1, EvidenceFactIDs: []string{"ev-1"},
	})
	if !res1.SupportChanged || res1.ChangedKeysUnbounded {
		t.Fatalf("first publish = %+v, want SupportChanged=true ChangedKeysUnbounded=false", res1)
	}
	var unbounded bool
	var rawFirstD, rawFirstR, rawFirstRepo []byte
	if err := db.QueryRowContext(ctx, `
SELECT array_to_json(changed_digests), array_to_json(changed_image_refs),
       array_to_json(changed_repository_ids), changed_keys_unbounded
FROM cross_scope_completion_events WHERE producer_domain='container_image_identity'`,
	).Scan(&rawFirstD, &rawFirstR, &rawFirstRepo, &unbounded); err != nil {
		t.Fatalf("read first event: %v", err)
	}
	if unbounded ||
		!reflect.DeepEqual(unmarshalStringArray11920(t, rawFirstD), []string{"sha256:d1"}) ||
		!reflect.DeepEqual(unmarshalStringArray11920(t, rawFirstR), []string{"ghcr.io/org/app:v1"}) ||
		!reflect.DeepEqual(unmarshalStringArray11920(t, rawFirstRepo), []string{"github.com/org/app"}) {
		t.Fatalf("first event mismatch: unbounded=%v d=%s r=%s repo=%s", unbounded, rawFirstD, rawFirstR, rawFirstRepo)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM cross_scope_completion_events`); err != nil {
		t.Fatal(err)
	}

	// 2. Semantic no-op with changed EvidenceFactIDs: SupportChanged=false, 0 events emitted.
	res2 := publish(2, now.Add(time.Second), containerimage.ContainerImageIdentityDecision{
		Digest: "sha256:d1", ImageRef: "ghcr.io/org/app:v1", RepositoryID: "github.com/org/app",
		Outcome: reducercontract.ContainerImageIdentityExactDigest, CanonicalWrites: 1, EvidenceFactIDs: []string{"ev-2", "ev-3"},
	})
	if res2.SupportChanged {
		t.Fatal("semantic no-op with changed EvidenceFactIDs must return SupportChanged=false")
	}
	var eventCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cross_scope_completion_events`).Scan(&eventCount); err != nil || eventCount != 0 {
		t.Fatalf("semantic no-op events = %d err=%v, want 0", eventCount, err)
	}

	// 3. Semantic change removing d1 and adding d2: exact symmetric diff stored.
	res3 := publish(3, now.Add(2*time.Second), containerimage.ContainerImageIdentityDecision{
		Digest: "sha256:d2", ImageRef: "ghcr.io/org/app:v2", RepositoryID: "github.com/org/app-v2",
		Outcome: reducercontract.ContainerImageIdentityExactDigest, CanonicalWrites: 1, EvidenceFactIDs: []string{"ev-4"},
	})
	if !res3.SupportChanged || res3.ChangedKeysUnbounded {
		t.Fatalf("third publish = %+v, want bounded SupportChanged=true", res3)
	}
	var rawD, rawR, rawRepo []byte
	if err := db.QueryRowContext(ctx, `
SELECT array_to_json(changed_digests), array_to_json(changed_image_refs),
       array_to_json(changed_repository_ids), changed_keys_unbounded
FROM cross_scope_completion_events WHERE producer_domain='container_image_identity'`,
	).Scan(&rawD, &rawR, &rawRepo, &unbounded); err != nil {
		t.Fatalf("read third event: %v", err)
	}
	if unbounded ||
		!reflect.DeepEqual(unmarshalStringArray11920(t, rawD), []string{"sha256:d1", "sha256:d2"}) ||
		!reflect.DeepEqual(unmarshalStringArray11920(t, rawR), []string{"ghcr.io/org/app:v1", "ghcr.io/org/app:v2"}) ||
		!reflect.DeepEqual(unmarshalStringArray11920(t, rawRepo), []string{"github.com/org/app", "github.com/org/app-v2"}) {
		t.Fatalf("event keys mismatch: unbounded=%v d=%s r=%s repo=%s", unbounded, rawD, rawR, rawRepo)
	}
}

func TestCrossScopeCompletionOptionCTargetedFanoutLive(t *testing.T) {
	db, ctx := openIsolatedLiveDB(t, "cscope_11920_optc", "set ESHU_POSTGRES_DSN to run #11920 Option C live proof")
	now := time.Now().UTC().Truncate(time.Microsecond)
	const (
		owner       = "worker-11920-optc"
		fanoutOwner = "fanout-11920-optc"
	)
	queue := reducerqueue.NewReducerQueue(SQLDB{DB: db}, owner, time.Minute)
	queue.Now = func() time.Time { return now }
	ackSCI := func(id, scopeID string, interest *reducercontract.CrossScopeInterest) {
		t.Helper()
		genID := "gen-" + id
		seedActiveScopeGen11920(t, ctx, db, scopeID, genID, now)
		seedClaimedWorkItem11920(t, ctx, db, id, scopeID, genID, reducer.DomainSupplyChainImpact, owner, 0, now)
		if err := queue.Ack(ctx, reducercontract.Intent{
			IntentID: id, ScopeID: scopeID, GenerationID: genID, Domain: reducer.DomainSupplyChainImpact, ClaimedAt: &now,
		}, reducercontract.Result{CrossScopeInterest: interest}); err != nil {
			t.Fatalf("ack %s: %v", id, err)
		}
	}

	ackSCI("sci_pure_vuln", "vuln:nvd:1", reducercontract.BuildCrossScopeInterest(reducercontract.CrossScopeInterestModeReplace, nil, nil, nil, false))
	ackSCI("sci_disjoint", "repo:disjoint", reducercontract.BuildCrossScopeInterest(reducercontract.CrossScopeInterestModeReplace, []string{"sha256:other"}, nil, nil, false))
	ackSCI("sci_match_digest", "repo:match-d", reducercontract.BuildCrossScopeInterest(reducercontract.CrossScopeInterestModeReplace, []string{"sha256:target"}, nil, nil, false))
	ackSCI("sci_match_ref", "repo:match-r", reducercontract.BuildCrossScopeInterest(reducercontract.CrossScopeInterestModeReplace, nil, []string{"ghcr.io/org/target:v1"}, nil, false))
	ackSCI("sci_match_repo", "repo:match-repo", reducercontract.BuildCrossScopeInterest(reducercontract.CrossScopeInterestModeReplace, nil, nil, []string{"github.com/org/target"}, false))
	ackSCI("sci_unbounded", "repo:unbounded", reducercontract.BuildCrossScopeInterest(reducercontract.CrossScopeInterestModeReplace, nil, nil, nil, true))

	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET container_image_identity_v2_required = TRUE, container_image_identity_v2_authorized_status = 'succeeded',
    container_image_identity_v3_required = TRUE, container_image_identity_v3_authorized_status = 'succeeded'
WHERE work_item_id = 'sci_match_digest'`); err != nil {
		t.Fatal(err)
	}

	// #9779 scoped pass atomically unions sha256:keep-new into sha256:keep-old.
	ackSCI("sci_scoped", "repo:scoped", reducercontract.BuildCrossScopeInterest(reducercontract.CrossScopeInterestModeReplace, []string{"sha256:keep-old"}, nil, nil, false))
	seedClaimedWorkItem11920(t, ctx, db, "sci_scoped", "repo:scoped", "gen-sci_scoped", reducer.DomainSupplyChainImpact, owner, 0, now)
	if err := queue.Ack(ctx, reducercontract.Intent{
		IntentID: "sci_scoped", ScopeID: "repo:scoped", GenerationID: "gen-sci_scoped", Domain: reducer.DomainSupplyChainImpact, ClaimedAt: &now,
	}, reducercontract.Result{
		CrossScopeInterest: reducercontract.BuildCrossScopeInterest(reducercontract.CrossScopeInterestModeUnion, []string{"sha256:keep-new"}, nil, nil, false),
	}); err != nil {
		t.Fatalf("scoped union ack: %v", err)
	}
	var rawScoped []byte
	if err := db.QueryRowContext(ctx, `SELECT array_to_json(interested_digests) FROM fact_work_items WHERE work_item_id='sci_scoped'`).Scan(&rawScoped); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(unmarshalStringArray11920(t, rawScoped), []string{"sha256:keep-new", "sha256:keep-old"}) {
		t.Fatalf("scoped union digests = %s, want both old and new", rawScoped)
	}

	// #12876: In-flight running SCI consumers obey the same targeting predicate:
	// disjoint keys stay un-flagged; matching keys and first-run unbounded rows flag.
	seedActiveScopeGen11920(t, ctx, db, "repo:inflight", "gen-inflight", now)
	seedClaimedWorkItem11920(t, ctx, db, "sci_inflight", "repo:inflight", "gen-inflight", reducer.DomainSupplyChainImpact, owner, 0, now)
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status='running', cross_scope_interest_unbounded=FALSE, cross_scope_producer_relevant=TRUE,
    interested_digests=ARRAY['sha256:unrelated']
WHERE work_item_id='sci_inflight'`); err != nil {
		t.Fatal(err)
	}
	seedActiveScopeGen11920(t, ctx, db, "repo:inflight-match", "gen-inflight-match", now)
	seedClaimedWorkItem11920(t, ctx, db, "sci_inflight_match", "repo:inflight-match", "gen-inflight-match", reducer.DomainSupplyChainImpact, owner, 0, now)
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status='running', cross_scope_interest_unbounded=FALSE, cross_scope_producer_relevant=TRUE,
    interested_digests=ARRAY['sha256:target']
WHERE work_item_id='sci_inflight_match'`); err != nil {
		t.Fatal(err)
	}

	emitIdentity := func(id string, keys *reducercontract.CrossScopeChangedKeys) {
		t.Helper()
		seedActiveScopeGen11920(t, ctx, db, "oci:"+id, "gen-"+id, now)
		seedClaimedWorkItem11920(t, ctx, db, id, "oci:"+id, "gen-"+id, reducer.DomainContainerImageIdentity, owner, 1, now)
		if err := queue.Ack(ctx, reducercontract.Intent{
			IntentID: id, Domain: reducer.DomainContainerImageIdentity, ClaimEpoch: 1, ClaimedAt: &now,
		}, reducercontract.Result{
			SubSignals:            containerimage.WithSupportChangedSignal(nil, true),
			CrossScopeChangedKeys: keys,
		}); err != nil {
			t.Fatalf("emit %s: %v", id, err)
		}
	}

	emitIdentity("prod_target", reducercontract.BuildCrossScopeChangedKeys(
		[]string{"sha256:target"}, []string{"ghcr.io/org/target:v1"}, []string{"github.com/org/target"}, false,
	))
	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	store := completionstore.NewCrossScopeCompletionStore(SQLDB{DB: db})
	store.Now = func() time.Time { return now.Add(time.Second) }
	runner := engine.CrossScopeCompletionRunner{Queue: store, LeaseOwner: fanoutOwner, Instruments: instruments, Now: store.Now}
	processed, fanoutRes, err := runner.RunOnce(ctx)
	if err != nil || !processed || fanoutRes.IntentsEnqueued != 5 {
		t.Fatalf("RunOnce() = processed=%v res=%+v err=%v, want 5 wakes", processed, fanoutRes, err)
	}

	checkRow := func(id, wantStatus string, wantReplay bool, wantReason string) {
		t.Helper()
		var status, v2, v3 string
		var replay bool
		var reason sql.NullString
		if err := db.QueryRowContext(ctx, `
SELECT status, cross_scope_replay_required, last_requeue_reason,
       container_image_identity_v2_authorized_status, container_image_identity_v3_authorized_status
FROM fact_work_items WHERE work_item_id=$1`, id).Scan(&status, &replay, &reason, &v2, &v3); err != nil {
			t.Fatalf("read %s: %v", id, err)
		}
		if status != wantStatus || replay != wantReplay || reason.String != wantReason {
			t.Fatalf("%s = status=%s replay=%v reason=%q, want %s/%v/%q", id, status, replay, reason.String, wantStatus, wantReplay, wantReason)
		}
		if id == "sci_match_digest" && (v2 != "pending" || v3 != "pending") {
			t.Fatalf("sci_match_digest v2/v3 = %q/%q, want pending/pending", v2, v3)
		}
	}
	checkRow("sci_pure_vuln", "succeeded", false, "")
	checkRow("sci_disjoint", "succeeded", false, "")
	checkRow("sci_scoped", "succeeded", false, "")
	checkRow("sci_match_digest", "pending", false, "completion_wake")
	checkRow("sci_match_ref", "pending", false, "completion_wake")
	checkRow("sci_match_repo", "pending", false, "completion_wake")
	checkRow("sci_unbounded", "pending", false, "completion_wake")
	checkRow("sci_inflight", "running", false, "")
	checkRow("sci_inflight_match", "running", true, "completion_wake")

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatal(err)
	}
	var wakeMetric int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "eshu_dp_reducer_requeue_total" {
				for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
					if r, _ := dp.Attributes.Value(telemetry.MetricDimensionReason); r.AsString() == "completion_wake" {
						wakeMetric += dp.Value
					}
				}
			}
		}
	}
	if wakeMetric != 5 {
		t.Fatalf("completion_wake counter = %d, want 5", wakeMetric)
	}

	// Single-lease delete + ON CONFLICT key union across concurrent producer ACKs.
	emitIdentity("prod_k1", reducercontract.BuildCrossScopeChangedKeys([]string{"sha256:keep-old"}, nil, nil, false))
	lease1, ok, err := store.Claim(ctx, fanoutOwner, time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim k1 = %+v ok=%v err=%v", lease1, ok, err)
	}
	emitIdentity("prod_k2", reducercontract.BuildCrossScopeChangedKeys([]string{"sha256:k2"}, nil, nil, false))
	emitIdentity("prod_k3", reducercontract.BuildCrossScopeChangedKeys([]string{"sha256:other"}, nil, nil, false))
	if resK1, err := store.Fanout(ctx, lease1, 500); err != nil || resK1.EventsProcessed != 1 || resK1.IntentsEnqueued != 1 {
		t.Fatalf("fanout k1 = %+v err=%v, want events=1 intents=1", resK1, err)
	}
	checkRow("sci_scoped", "pending", false, "completion_wake")
	checkRow("sci_disjoint", "succeeded", false, "")

	var rawRem []byte
	var remItems int64
	if err := db.QueryRowContext(ctx, `
SELECT array_to_json(changed_digests), producer_item_count
FROM cross_scope_completion_events WHERE status='pending' AND producer_domain='container_image_identity'`,
	).Scan(&rawRem, &remItems); err != nil {
		t.Fatalf("read surviving pending sibling: %v", err)
	}
	if remItems != 2 || !reflect.DeepEqual(unmarshalStringArray11920(t, rawRem), []string{"sha256:k2", "sha256:other"}) {
		t.Fatalf("surviving sibling = items=%d digests=%s", remItems, rawRem)
	}

	// Second fanout wakes sci_disjoint via coalesced sha256:other; sci_pure_vuln still untouched.
	store.Now = func() time.Time { return now.Add(5 * time.Second) }
	lease2, ok, err := store.Claim(ctx, fanoutOwner, time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim sibling = %+v ok=%v err=%v", lease2, ok, err)
	}
	if resK2, err := store.Fanout(ctx, lease2, 500); err != nil || resK2.ProducerItemsProcessed != 2 || resK2.IntentsEnqueued != 1 {
		t.Fatalf("fanout sibling = %+v err=%v, want items=2 intents=1", resK2, err)
	}
	checkRow("sci_disjoint", "pending", false, "completion_wake")
	checkRow("sci_pure_vuln", "succeeded", false, "")

	// Unbounded event wakes both relevant consumers (sci_rel_for_unb and disjoint
	// in-flight sci_inflight, un-flagged earlier per #12876), skipping sci_pure_vuln.
	ackSCI("sci_rel_for_unb", "repo:rel-for-unb", reducercontract.BuildCrossScopeInterest(reducercontract.CrossScopeInterestModeReplace, []string{"sha256:never-hit"}, nil, nil, false))
	emitIdentity("prod_unb", nil)
	store.Now = func() time.Time { return now.Add(10 * time.Second) }
	leaseU, ok, err := store.Claim(ctx, fanoutOwner, time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim unbounded = %+v ok=%v err=%v", leaseU, ok, err)
	}
	if resU, err := store.Fanout(ctx, leaseU, 500); err != nil || resU.IntentsEnqueued != 2 {
		t.Fatalf("unbounded fanout = %+v err=%v, want 2 (sci_rel_for_unb + sci_inflight)", resU, err)
	}
	checkRow("sci_rel_for_unb", "pending", false, "completion_wake")
	checkRow("sci_inflight", "running", true, "completion_wake")
	checkRow("sci_pure_vuln", "succeeded", false, "")
}

func TestCrossScopeCompletionTargetingExplain2000ConsumersLive(t *testing.T) {
	db, ctx := openIsolatedLiveDB(t, "cscope_11920_explain", "set ESHU_POSTGRES_DSN to run #11920 EXPLAIN proof")
	now := time.Now().UTC().Truncate(time.Microsecond)

	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
)
SELECT 'scope_11920_' || g, 'repository', 'git', 'scope_11920_' || g, 'reducer',
       'scope_11920_' || g, $1, $1, 'active', 'gen_11920_' || g
FROM generate_series(1, 2000) AS g`, now); err != nil {
		t.Fatalf("seed 2000 scopes: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, is_delta, observed_at, ingested_at, status)
SELECT 'gen_11920_' || g, 'scope_11920_' || g, 'synthetic', FALSE, $1, $1, 'active' FROM generate_series(1, 2000) AS g`, now); err != nil {
		t.Fatalf("seed 2000 gens: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, payload, created_at, updated_at,
    cross_scope_interest_unbounded, cross_scope_producer_relevant,
    interested_digests, interested_image_refs, interested_repository_ids
)
SELECT 'sci_11920_' || g, 'scope_11920_' || g, 'gen_11920_' || g,
       'reducer', 'supply_chain_impact', 'succeeded', 1, '{}'::jsonb, $1, $1,
       FALSE, (g > 1800),
       CASE WHEN g <= 1800 THEN '{}'::text[] WHEN g <= 1995 THEN ARRAY['sha256:disjoint-' || g] ELSE ARRAY['sha256:hit-11920'] END,
       '{}'::text[], '{}'::text[]
FROM generate_series(1, 2000) AS g`, now); err != nil {
		t.Fatalf("seed 2000 consumers: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE ingestion_scopes; ANALYZE scope_generations; ANALYZE fact_work_items;`); err != nil {
		t.Fatalf("analyze: %v", err)
	}

	edges := crossscope.CompletionEdges()
	producers, consumers := make([]string, 0, len(edges)), make([]string, 0, len(edges))
	for _, edge := range edges {
		producers = append(producers, string(edge.Producer))
		consumers = append(consumers, string(edge.Consumer))
	}

	runExplain := func(label string, digests []string, unbounded bool) int {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		var eventID int64
		if err := tx.QueryRowContext(ctx, `
INSERT INTO cross_scope_completion_events (
    producer_domain, producer_item_count, status, lease_owner, claim_until, claim_epoch,
    created_at, updated_at, changed_digests, changed_image_refs, changed_repository_ids, changed_keys_unbounded
) VALUES ('container_image_identity', 1, 'claimed', 'explain-owner', $1, 1, $2, $2, $3, '{}'::text[], '{}'::text[], $4)
RETURNING event_id`, now.Add(time.Hour), now, digests, unbounded).Scan(&eventID); err != nil {
			t.Fatalf("insert explain event %s: %v", label, err)
		}
		rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+completionstore.FanoutCrossScopeCompletionQuery,
			now, eventID, "container_image_identity", "explain-owner", int64(1), 500, producers, consumers)
		if err != nil {
			t.Fatalf("explain %s: %v", label, err)
		}
		var planLines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			planLines = append(planLines, line)
		}
		_ = rows.Close()
		t.Logf("=== EXPLAIN (%s) ===\n%s", label, strings.Join(planLines, "\n"))
		var woken int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM fact_work_items WHERE status='pending' AND last_requeue_reason='completion_wake'`).Scan(&woken); err != nil {
			t.Fatal(err)
		}
		return woken
	}

	unboundedWoken := runExplain("UNBOUNDED_200_RELEVANT_OF_2000", []string{}, true)
	afterWoken := runExplain("AFTER_TARGETED_5_OF_2000", []string{"sha256:hit-11920"}, false)
	t.Logf("11920/11966 fanout woken rows: UNBOUNDED(relevant)=%d AFTER(targeted)=%d", unboundedWoken, afterWoken)
	if unboundedWoken != 200 || afterWoken != 5 {
		t.Fatalf("woken unbounded=%d after=%d, want 200 and 5", unboundedWoken, afterWoken)
	}
}
