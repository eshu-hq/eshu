// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"reflect"
	"testing"
	"time"

	pgcontainerimage "github.com/eshu-hq/eshu/go/internal/storage/postgres/containerimage"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	cicdrun "github.com/eshu-hq/eshu/go/internal/reducer/cicd/run"
	containerimage "github.com/eshu-hq/eshu/go/internal/reducer/container/image/identity"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine"
	completionstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/scope/completion"
)

func assertCompletionEventCount11987(
	t *testing.T, ctx context.Context, db *sql.DB, domain reducercontract.Domain, want int,
) {
	t.Helper()
	var got int
	if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM cross_scope_completion_events WHERE producer_domain = $1`, string(domain),
	).Scan(&got); err != nil {
		t.Fatalf("count completion events for %s: %v", domain, err)
	}
	if got != want {
		t.Fatalf("completion events for %s = %d, want %d", domain, got, want)
	}
}

func assertConsumerStatus11987(t *testing.T, ctx context.Context, db *sql.DB, id, wantStatus string) {
	t.Helper()
	var status string
	if err := db.QueryRowContext(ctx, `SELECT status FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&status); err != nil {
		t.Fatalf("read status for %s: %v", id, err)
	}
	if status != wantStatus {
		t.Fatalf("%s status = %s, want %s", id, status, wantStatus)
	}
}

func TestCrossScopeCompletionSupersededSuppressesWake11987Live(t *testing.T) {
	db := openReducerAckFanoutProofDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	now := time.Now().UTC().Truncate(time.Microsecond)
	const (
		owner       = "worker-11987-sup"
		fanoutOwner = "fanout-11987-sup"
	)
	queue := reducerqueue.NewReducerQueue(SQLDB{DB: db}, owner, time.Minute)
	queue.Now = func() time.Time { return now }
	ackSCI := func(id, scopeID string, digests []string) {
		t.Helper()
		genID := "gen-" + id
		seedActiveScopeGen11920(t, ctx, db, scopeID, genID, now)
		seedClaimedWorkItem11920(t, ctx, db, id, scopeID, genID, reducer.DomainSupplyChainImpact, owner, 0, now)
		if err := queue.Ack(ctx, reducercontract.Intent{
			IntentID: id, ScopeID: scopeID, GenerationID: genID, Domain: reducer.DomainSupplyChainImpact, ClaimedAt: &now,
		}, reducercontract.Result{
			CrossScopeInterest: reducercontract.BuildCrossScopeInterest(
				reducercontract.CrossScopeInterestModeReplace, digests, nil, nil, false,
			),
		}); err != nil {
			t.Fatalf("ack sci %s: %v", id, err)
		}
	}

	ackSCI("sci_hit_11987", "repo:hit-11987", []string{"sha256:hit11987"})
	ackSCI("sci_other_11987", "repo:other-11987", []string{"sha256:other11987"})

	// 1. Single superseded container_image_identity ACK emits 0 events and wakes 0 SCI items.
	seedActiveScopeGen11920(t, ctx, db, "oci:sup-single", "gen-sup-single", now)
	seedClaimedWorkItem11920(t, ctx, db, "id_sup_single", "oci:sup-single", "gen-sup-single", reducer.DomainContainerImageIdentity, owner, 1, now)
	if err := queue.Ack(ctx, reducercontract.Intent{
		IntentID: "id_sup_single", Domain: reducer.DomainContainerImageIdentity, ClaimEpoch: 1, ClaimedAt: &now,
	}, reducercontract.Result{
		IntentID: "id_sup_single", Domain: reducer.DomainContainerImageIdentity, Status: reducercontract.ResultStatusSuperseded,
	}); err != nil {
		t.Fatalf("ack superseded identity single: %v", err)
	}
	assertCompletionEventCount11987(t, ctx, db, reducer.DomainContainerImageIdentity, 0)
	assertConsumerStatus11987(t, ctx, db, "sci_hit_11987", "succeeded")
	assertConsumerStatus11987(t, ctx, db, "sci_other_11987", "succeeded")

	// 2. Batch superseded-only container_image_identity ACK emits 0 events.
	seedActiveScopeGen11920(t, ctx, db, "oci:sup-batch", "gen-sup-batch", now)
	seedClaimedWorkItem11920(t, ctx, db, "id_sup_batch", "oci:sup-batch", "gen-sup-batch", reducer.DomainContainerImageIdentity, owner, 1, now)
	if err := queue.AckBatch(ctx,
		[]reducercontract.Intent{{
			IntentID: "id_sup_batch", Domain: reducer.DomainContainerImageIdentity, ClaimEpoch: 1, ClaimedAt: &now,
		}},
		[]reducercontract.Result{{
			IntentID: "id_sup_batch", Domain: reducer.DomainContainerImageIdentity, Status: reducercontract.ResultStatusSuperseded,
		}},
	); err != nil {
		t.Fatalf("ackBatch superseded-only identity: %v", err)
	}
	assertCompletionEventCount11987(t, ctx, db, reducer.DomainContainerImageIdentity, 0)

	// 3. Mixed batch (1 superseded + 1 bounded emitting) preserves bounded keys and wakes ONLY matching SCI item.
	seedActiveScopeGen11920(t, ctx, db, "oci:mix-sup", "gen-mix-sup", now)
	seedActiveScopeGen11920(t, ctx, db, "oci:mix-emit", "gen-mix-emit", now)
	seedClaimedWorkItem11920(t, ctx, db, "id_mix_sup", "oci:mix-sup", "gen-mix-sup", reducer.DomainContainerImageIdentity, owner, 1, now)
	seedClaimedWorkItem11920(t, ctx, db, "id_mix_emit", "oci:mix-emit", "gen-mix-emit", reducer.DomainContainerImageIdentity, owner, 1, now)
	if err := queue.AckBatch(ctx,
		[]reducercontract.Intent{
			{IntentID: "id_mix_sup", Domain: reducer.DomainContainerImageIdentity, ClaimEpoch: 1, ClaimedAt: &now},
			{IntentID: "id_mix_emit", Domain: reducer.DomainContainerImageIdentity, ClaimEpoch: 1, ClaimedAt: &now},
		},
		[]reducercontract.Result{
			{IntentID: "id_mix_sup", Domain: reducer.DomainContainerImageIdentity, Status: reducercontract.ResultStatusSuperseded},
			{
				IntentID:              "id_mix_emit",
				Domain:                reducer.DomainContainerImageIdentity,
				Status:                reducercontract.ResultStatusSucceeded,
				SubSignals:            containerimage.WithSupportChangedSignal(nil, true),
				CrossScopeChangedKeys: reducercontract.BuildCrossScopeChangedKeys([]string{"sha256:hit11987"}, nil, nil, false),
			},
		},
	); err != nil {
		t.Fatalf("ackBatch mixed identity: %v", err)
	}
	var unbounded bool
	var rawDigests []byte
	if err := db.QueryRowContext(ctx, `
SELECT changed_keys_unbounded, array_to_json(changed_digests)
FROM cross_scope_completion_events WHERE producer_domain = 'container_image_identity'`,
	).Scan(&unbounded, &rawDigests); err != nil {
		t.Fatalf("read mixed batch event: %v", err)
	}
	if unbounded || !reflect.DeepEqual(unmarshalStringArray11920(t, rawDigests), []string{"sha256:hit11987"}) {
		t.Fatalf("mixed batch event = unbounded=%v digests=%s, want bounded [sha256:hit11987]", unbounded, rawDigests)
	}
	store := completionstore.NewCrossScopeCompletionStore(SQLDB{DB: db})
	store.Now = func() time.Time { return now.Add(time.Second) }
	runner := engine.CrossScopeCompletionRunner{Queue: store, LeaseOwner: fanoutOwner, Now: store.Now}
	processed, fanoutRes, err := runner.RunOnce(ctx)
	if err != nil || !processed || fanoutRes.IntentsEnqueued != 1 {
		t.Fatalf("mixed fanout = processed=%v res=%+v err=%v, want 1 wake", processed, fanoutRes, err)
	}
	assertConsumerStatus11987(t, ctx, db, "sci_hit_11987", "pending")
	assertConsumerStatus11987(t, ctx, db, "sci_other_11987", "succeeded")

	// 4. CI/CD superseded ACK without owed marker emits 0 events; with prior owed marker still emits unbounded.
	seedActiveScopeGen11920(t, ctx, db, "repo:cicd-sup", "gen-cicd-sup", now)
	seedClaimedWorkItem11920(t, ctx, db, "cicd_sup_clean", "repo:cicd-sup", "gen-cicd-sup", reducer.DomainCICDRunCorrelation, owner, 0, now)
	if err := queue.Ack(ctx, reducercontract.Intent{
		IntentID: "cicd_sup_clean", Domain: reducer.DomainCICDRunCorrelation, ClaimedAt: &now,
	}, reducercontract.Result{
		IntentID: "cicd_sup_clean", Domain: reducer.DomainCICDRunCorrelation, Status: reducercontract.ResultStatusSuperseded,
	}); err != nil {
		t.Fatalf("ack superseded cicd clean: %v", err)
	}
	assertCompletionEventCount11987(t, ctx, db, reducer.DomainCICDRunCorrelation, 0)

	seedActiveScopeGen11920(t, ctx, db, "repo:cicd-owed", "gen-cicd-owed", now)
	seedClaimedWorkItem11920(t, ctx, db, "cicd_sup_owed", "repo:cicd-owed", "gen-cicd-owed", reducer.DomainCICDRunCorrelation, owner, 0, now)
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET payload = jsonb_build_object($2::text, TRUE)
WHERE work_item_id = $1`, "cicd_sup_owed", cicdrun.PayloadKeyCompletionOwed); err != nil {
		t.Fatalf("seed cicd owed marker: %v", err)
	}
	if err := queue.Ack(ctx, reducercontract.Intent{
		IntentID: "cicd_sup_owed", Domain: reducer.DomainCICDRunCorrelation, ClaimedAt: &now,
	}, reducercontract.Result{
		IntentID: "cicd_sup_owed", Domain: reducer.DomainCICDRunCorrelation, Status: reducercontract.ResultStatusSuperseded,
	}); err != nil {
		t.Fatalf("ack superseded cicd owed: %v", err)
	}
	if err := db.QueryRowContext(ctx, `
SELECT changed_keys_unbounded FROM cross_scope_completion_events WHERE producer_domain = 'ci_cd_run_correlation'`,
	).Scan(&unbounded); err != nil || !unbounded {
		t.Fatalf("owed superseded cicd event unbounded = %v err=%v, want true", unbounded, err)
	}
}

func TestCrossScopeCompletionNullSemanticHashFirstPublish11987Live(t *testing.T) {
	db := openReducerAckFanoutProofDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	now := time.Now().UTC().Truncate(time.Microsecond)
	const (
		owner       = "worker-11987-nullhash"
		fanoutOwner = "fanout-11987-nullhash"
	)
	if _, err := db.ExecContext(ctx, `
INSERT INTO container_image_identity_storage_cutover (singleton, identity_format, cutover_at)
VALUES (TRUE, 'digest_v3', $1)
ON CONFLICT (singleton) DO UPDATE SET identity_format = 'digest_v3', cutover_at = $1`, now); err != nil {
		t.Fatalf("set digest_v3 cutover: %v", err)
	}
	writer := containerimage.PostgresContainerImageIdentitySupportWriter{
		ClaimedExecer: pgcontainerimage.ContainerImageIdentityClaimedExecer{DB: SQLDB{DB: db}},
		Now:           func() time.Time { return now },
	}
	queue := reducerqueue.NewReducerQueue(SQLDB{DB: db}, owner, time.Minute)
	queue.Now = func() time.Time { return now }

	seedScopeState := func(scopeID, genID string) {
		t.Helper()
		seedActiveScopeGen11920(t, ctx, db, scopeID, genID, now)
		if _, err := db.ExecContext(ctx, `
INSERT INTO container_image_identity_scope_state (scope_id, active_generation_id, activation_epoch, updated_at)
VALUES ($1, $2, 1, $3)
ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = EXCLUDED.active_generation_id, activation_epoch = 1`, scopeID, genID, now); err != nil {
			t.Fatalf("seed scope state %s: %v", scopeID, err)
		}
	}

	publishAndAck := func(
		workID, scopeID, genID string, epoch int64, ts time.Time, decisions []containerimage.ContainerImageIdentityDecision,
	) containerimage.ContainerImageIdentityWriteResult {
		t.Helper()
		queue.Now = func() time.Time { return ts }
		seedClaimedWorkItem11920(t, ctx, db, workID, scopeID, genID, reducer.DomainContainerImageIdentity, owner, epoch, ts)
		res, err := writer.WriteContainerImageIdentityDecisions(ctx, containerimage.ContainerImageIdentityWrite{
			IntentID: workID, ClaimEpoch: epoch, ActivationEpoch: 1, ScopeID: scopeID, GenerationID: genID,
			SourceSystem: "oci", Cause: "test", EvidenceAsOf: ts, Decisions: decisions,
		})
		if err != nil {
			t.Fatalf("write %s epoch %d: %v", workID, epoch, err)
		}
		var keys *reducercontract.CrossScopeChangedKeys
		if res.SupportChanged {
			keys = reducercontract.BuildCrossScopeChangedKeys(res.ChangedDigests, res.ChangedImageRefs, res.ChangedRepositoryIDs, res.ChangedKeysUnbounded)
		}
		if err := queue.Ack(ctx, reducercontract.Intent{
			IntentID: workID, Domain: reducer.DomainContainerImageIdentity, ClaimEpoch: epoch, ClaimedAt: &ts,
		}, reducercontract.Result{
			Status:                reducercontract.ResultStatusSucceeded,
			SubSignals:            containerimage.WithSupportChangedSignal(nil, res.SupportChanged),
			CrossScopeChangedKeys: keys,
		}); err != nil {
			t.Fatalf("ack %s epoch %d: %v", workID, epoch, err)
		}
		return res
	}

	assertHashNonNull := func(scopeID string) {
		t.Helper()
		var hashLen int
		if err := db.QueryRowContext(ctx, `
SELECT COALESCE(octet_length(last_semantic_hash), 0)
FROM container_image_identity_scope_state WHERE scope_id = $1`, scopeID).Scan(&hashLen); err != nil {
			t.Fatalf("read last_semantic_hash for %s: %v", scopeID, err)
		}
		if hashLen != 32 {
			t.Fatalf("last_semantic_hash len for %s = %d, want 32", scopeID, hashLen)
		}
	}

	// Case 1: Brand-new scope (last_set_id IS NULL, last_semantic_hash IS NULL) publishing [] -> SupportChanged=false, 0 events, hash persisted.
	seedScopeState("oci:empty-new", "gen-empty-new")
	resEmptyNew := publishAndAck("work_empty_new", "oci:empty-new", "gen-empty-new", 1, now, nil)
	if resEmptyNew.SupportChanged || resEmptyNew.ChangedKeysUnbounded {
		t.Fatalf("empty new scope = %+v, want SupportChanged=false ChangedKeysUnbounded=false", resEmptyNew)
	}
	assertCompletionEventCount11987(t, ctx, db, reducer.DomainContainerImageIdentity, 0)
	assertHashNonNull("oci:empty-new")

	// Case 2: Pre-migration empty scope (last_set_id pointing to empty set, last_semantic_hash IS NULL) publishing [] -> 0 events, hash persisted.
	if _, err := db.ExecContext(ctx, `
UPDATE container_image_identity_scope_state SET last_semantic_hash = NULL WHERE scope_id = 'oci:empty-new'`); err != nil {
		t.Fatal(err)
	}
	resEmptyPremig := publishAndAck("work_empty_new", "oci:empty-new", "gen-empty-new", 2, now.Add(time.Second), nil)
	if resEmptyPremig.SupportChanged || resEmptyPremig.ChangedKeysUnbounded {
		t.Fatalf("empty pre-migration scope = %+v, want SupportChanged=false ChangedKeysUnbounded=false", resEmptyPremig)
	}
	assertCompletionEventCount11987(t, ctx, db, reducer.DomainContainerImageIdentity, 0)
	assertHashNonNull("oci:empty-new")

	// Case 3: Brand-new scope (last_semantic_hash IS NULL) publishing non-empty supports -> exact bounded keys, reopens ONLY matching SCI item.
	ackSCI := func(id, scopeID string, digests []string) {
		t.Helper()
		genID := "gen-" + id
		seedActiveScopeGen11920(t, ctx, db, scopeID, genID, now)
		seedClaimedWorkItem11920(t, ctx, db, id, scopeID, genID, reducer.DomainSupplyChainImpact, owner, 0, now)
		if err := queue.Ack(ctx, reducercontract.Intent{
			IntentID: id, ScopeID: scopeID, GenerationID: genID, Domain: reducer.DomainSupplyChainImpact, ClaimedAt: &now,
		}, reducercontract.Result{
			CrossScopeInterest: reducercontract.BuildCrossScopeInterest(
				reducercontract.CrossScopeInterestModeReplace, digests, nil, nil, false,
			),
		}); err != nil {
			t.Fatalf("ack sci %s: %v", id, err)
		}
	}
	ackSCI("sci_match_first", "repo:match-first", []string{"sha256:first11987"})
	ackSCI("sci_disjoint_first", "repo:disjoint-first", []string{"sha256:other11987"})

	seedScopeState("oci:first-nonempty", "gen-first-nonempty")
	dec1 := containerimage.ContainerImageIdentityDecision{
		Digest: "sha256:first11987", ImageRef: "ghcr.io/org/first:v1", RepositoryID: "github.com/org/first",
		Outcome: reducercontract.ContainerImageIdentityExactDigest, CanonicalWrites: 1, EvidenceFactIDs: []string{"ev-1"},
	}
	resFirst := publishAndAck("work_first_nonempty", "oci:first-nonempty", "gen-first-nonempty", 1, now.Add(2*time.Second), []containerimage.ContainerImageIdentityDecision{dec1})
	if !resFirst.SupportChanged || resFirst.ChangedKeysUnbounded || !reflect.DeepEqual(resFirst.ChangedDigests, []string{"sha256:first11987"}) {
		t.Fatalf("first non-empty publish = %+v, want bounded [sha256:first11987]", resFirst)
	}
	assertHashNonNull("oci:first-nonempty")

	store := completionstore.NewCrossScopeCompletionStore(SQLDB{DB: db})
	store.Now = func() time.Time { return now.Add(5 * time.Second) }
	runner := engine.CrossScopeCompletionRunner{Queue: store, LeaseOwner: fanoutOwner, Now: store.Now}
	processed, fanoutRes, err := runner.RunOnce(ctx)
	if err != nil || !processed || fanoutRes.IntentsEnqueued != 1 {
		t.Fatalf("first non-empty fanout = processed=%v res=%+v err=%v, want 1 wake", processed, fanoutRes, err)
	}
	assertConsumerStatus11987(t, ctx, db, "sci_match_first", "pending")
	assertConsumerStatus11987(t, ctx, db, "sci_disjoint_first", "succeeded")

	// Case 4: Pre-migration non-empty scope (last_set_id -> [dec1], last_semantic_hash IS NULL) republishing identical semantic support -> 0 events!
	if _, err := db.ExecContext(ctx, `
UPDATE container_image_identity_scope_state SET last_semantic_hash = NULL WHERE scope_id = 'oci:first-nonempty'`); err != nil {
		t.Fatal(err)
	}
	dec1Replay := dec1
	dec1Replay.EvidenceFactIDs = []string{"ev-2"}
	resIdenticalPremig := publishAndAck("work_first_nonempty", "oci:first-nonempty", "gen-first-nonempty", 2, now.Add(6*time.Second), []containerimage.ContainerImageIdentityDecision{dec1Replay})
	if resIdenticalPremig.SupportChanged || resIdenticalPremig.ChangedKeysUnbounded {
		t.Fatalf("pre-migration identical replay = %+v, want SupportChanged=false ChangedKeysUnbounded=false", resIdenticalPremig)
	}
	assertCompletionEventCount11987(t, ctx, db, reducer.DomainContainerImageIdentity, 0)
	assertHashNonNull("oci:first-nonempty")

	// Case 5: Pre-migration non-empty scope (last_set_id -> [dec1], last_semantic_hash IS NULL) publishing changed [dec2] -> exact symmetric diff!
	if _, err := db.ExecContext(ctx, `
UPDATE container_image_identity_scope_state SET last_semantic_hash = NULL WHERE scope_id = 'oci:first-nonempty'`); err != nil {
		t.Fatal(err)
	}
	dec2 := containerimage.ContainerImageIdentityDecision{
		Digest: "sha256:second11987", ImageRef: "ghcr.io/org/second:v2", RepositoryID: "github.com/org/second",
		Outcome: reducercontract.ContainerImageIdentityExactDigest, CanonicalWrites: 1, EvidenceFactIDs: []string{"ev-3"},
	}
	resChangedPremig := publishAndAck("work_first_nonempty", "oci:first-nonempty", "gen-first-nonempty", 3, now.Add(7*time.Second), []containerimage.ContainerImageIdentityDecision{dec2})
	if !resChangedPremig.SupportChanged || resChangedPremig.ChangedKeysUnbounded ||
		!reflect.DeepEqual(resChangedPremig.ChangedDigests, []string{"sha256:first11987", "sha256:second11987"}) {
		t.Fatalf("pre-migration changed publish = %+v, want bounded symmetric diff [sha256:first11987 sha256:second11987]", resChangedPremig)
	}
	assertHashNonNull("oci:first-nonempty")
}
