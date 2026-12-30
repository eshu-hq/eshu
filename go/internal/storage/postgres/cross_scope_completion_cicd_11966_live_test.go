// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"reflect"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	cicdrun "github.com/eshu-hq/eshu/go/internal/reducer/cicd/run"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	completionstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/scope/completion"
)

func readCICDCompletionEvent11966(
	t *testing.T, ctx context.Context, db *sql.DB,
) (unbounded bool, digests, refs, repos []string) {
	t.Helper()
	var rawD, rawR, rawRepo []byte
	if err := db.QueryRowContext(ctx, `
SELECT changed_keys_unbounded,
       array_to_json(changed_digests),
       array_to_json(changed_image_refs),
       array_to_json(changed_repository_ids)
FROM cross_scope_completion_events
WHERE producer_domain = 'ci_cd_run_correlation' AND status = 'pending'`).Scan(
		&unbounded, &rawD, &rawR, &rawRepo,
	); err != nil {
		t.Fatalf("read pending ci_cd completion event: %v", err)
	}
	return unbounded, unmarshalStringArray11920(t, rawD), unmarshalStringArray11920(t, rawR), unmarshalStringArray11920(t, rawRepo)
}

func assertCICDCompletionOwedCleared11966(t *testing.T, ctx context.Context, db *sql.DB, workID string) {
	t.Helper()
	var hasOwed, hasAttempt bool
	if err := db.QueryRowContext(ctx, `
SELECT payload ? 'cicd_completion_owed', payload ? 'cicd_completion_owed_attempt'
FROM fact_work_items WHERE work_item_id = $1`, workID).Scan(&hasOwed, &hasAttempt); err != nil {
		t.Fatalf("check owed keys on %s: %v", workID, err)
	}
	if hasOwed || hasAttempt {
		t.Fatalf("%s still carries owed keys after ack: owed=%v attempt=%v", workID, hasOwed, hasAttempt)
	}
}

func writeCICDDecision11966(
	t *testing.T, ctx context.Context, db *sql.DB, owner string,
	intent reducercontract.Intent, decision cicdrun.CICDRunCorrelationDecision,
) reducercontract.Result {
	t.Helper()
	writer := cicdrun.PostgresCICDRunCorrelationWriter{
		DB:             SQLDB{DB: db},
		Beginner:       SQLDB{DB: db},
		CompletionOwed: reducerqueue.CICDCompletionOwedMarker{LeaseOwner: owner},
	}
	written, err := writer.WriteCICDRunCorrelations(ctx, cicdrun.CICDRunCorrelationWrite{
		IntentID:     intent.IntentID,
		ScopeID:      intent.ScopeID,
		GenerationID: intent.GenerationID,
		SourceSystem: "github_actions",
		Cause:        "pass-" + intent.ClaimedAt.Format(time.RFC3339Nano),
		Decisions:    []cicdrun.CICDRunCorrelationDecision{decision},
		ClaimedAt:    *intent.ClaimedAt,
	})
	if err != nil {
		t.Fatalf("write ci_cd decision %s: %v", intent.IntentID, err)
	}
	if written.CompletionChanged == nil {
		t.Fatalf("write %s returned nil CompletionChanged", intent.IntentID)
	}
	changedVal := 0.0
	if *written.CompletionChanged {
		changedVal = 1
	}
	return reducercontract.Result{
		IntentID:              intent.IntentID,
		Domain:                reducer.DomainCICDRunCorrelation,
		Status:                reducercontract.ResultStatusSucceeded,
		CanonicalWrites:       written.CanonicalWrites,
		SubSignals:            map[string]float64{cicdrun.CompletionChangedSignal: changedVal},
		CrossScopeChangedKeys: written.ChangedKeys,
	}
}

func TestCrossScopeCompletionCICDBoundedAndRecovery11966Live(t *testing.T) {
	db, ctx := openIsolatedLiveDB(t, "cscope_11966_cicd", "set ESHU_POSTGRES_DSN to run #11966 CI/CD live proof")
	base := time.Now().UTC().Truncate(time.Microsecond)
	const owner = "worker-11966-cicd"

	clearEvents := func() {
		t.Helper()
		if _, err := db.ExecContext(ctx, `DELETE FROM cross_scope_completion_events`); err != nil {
			t.Fatalf("clear completion events: %v", err)
		}
	}

	decision := func(runID, repoID, digest, ref, env string) cicdrun.CICDRunCorrelationDecision {
		return cicdrun.CICDRunCorrelationDecision{
			Provider: "github_actions", RunID: runID, RunAttempt: "1",
			RepositoryID: repoID, CommitSHA: "abc123", Environment: env,
			ArtifactDigest: digest, ImageRef: ref,
			Outcome: cicdrun.CICDRunCorrelationExact, CanonicalWrites: 1,
			EvidenceFactIDs: []string{"ev:" + runID + ":" + env},
		}
	}

	for _, batch := range []bool{false, true} {
		mode := "single"
		if batch {
			mode = "batch"
		}
		t.Run(mode, func(t *testing.T) {
			ackOne := func(now time.Time, intent reducercontract.Intent, res reducercontract.Result) {
				t.Helper()
				q := reducerqueue.NewReducerQueue(SQLDB{DB: db}, owner, time.Minute)
				q.Now = func() time.Time { return now }
				var err error
				if batch {
					err = q.AckBatch(ctx, []reducercontract.Intent{intent}, []reducercontract.Result{res})
				} else {
					err = q.Ack(ctx, intent, res)
				}
				if err != nil {
					t.Fatalf("%s ack %s: %v", mode, intent.IntentID, err)
				}
			}

			// (a) Normal changed pass: writer calls RecordCompletionOwed in its tx,
			// then Ack preserves bounded changed keys and clears both payload keys.
			clearEvents()
			t1 := base.Add(time.Second)
			scopeA, genA, workA := "repository:r_target_"+mode, "gen_a_"+mode, "cicd_11966_a_"+mode
			seedActiveScopeGen11920(t, ctx, db, scopeA, genA, t1)
			seedClaimedWorkItem11920(t, ctx, db, workA, scopeA, genA, reducer.DomainCICDRunCorrelation, owner, 0, t1)
			intentA := reducercontract.Intent{
				IntentID: workA, ScopeID: scopeA, GenerationID: genA,
				Domain: reducer.DomainCICDRunCorrelation, ClaimedAt: &t1,
			}
			resA := writeCICDDecision11966(t, ctx, db, owner, intentA, decision("run-a-"+mode, "repository:r_target", "sha256:t1", "ghcr.io/org/target:v1", "prod"))
			ackOne(t1, intentA, resA)
			assertCICDCompletionOwedCleared11966(t, ctx, db, workA)
			unb, digests, refs, repos := readCICDCompletionEvent11966(t, ctx, db)
			if unb || !reflect.DeepEqual(digests, []string{"sha256:t1"}) ||
				!reflect.DeepEqual(refs, []string{"ghcr.io/org/target:v1"}) ||
				!reflect.DeepEqual(repos, []string{"r_target"}) {
				t.Fatalf("(a) normal changed pass = unb=%v d=%v r=%v repo=%v, want bounded [sha256:t1] [ghcr.io/org/target:v1] [r_target]",
					unb, digests, refs, repos)
			}
			// End-to-end bounded ci_cd_run_correlation -> supply_chain_impact fanout:
			// only the matching consumer wakes; disjoint and non-relevant stay succeeded.
			qSCI := reducerqueue.NewReducerQueue(SQLDB{DB: db}, owner, time.Minute)
			qSCI.Now = func() time.Time { return t1 }
			ackConsumer := func(id, scopeID string, interest *reducercontract.CrossScopeInterest) {
				t.Helper()
				g := "gen-" + id
				seedActiveScopeGen11920(t, ctx, db, scopeID, g, t1)
				seedClaimedWorkItem11920(t, ctx, db, id, scopeID, g, reducer.DomainSupplyChainImpact, owner, 0, t1)
				if err := qSCI.Ack(ctx, reducercontract.Intent{
					IntentID: id, ScopeID: scopeID, GenerationID: g, Domain: reducer.DomainSupplyChainImpact, ClaimedAt: &t1,
				}, reducercontract.Result{CrossScopeInterest: interest}); err != nil {
					t.Fatalf("(a) ack sci consumer %s: %v", id, err)
				}
			}
			mID, dID, nID := "sci_match_"+mode, "sci_disjoint_"+mode, "sci_nonrel_"+mode
			ackConsumer(mID, "repo:sci-match-"+mode, reducercontract.BuildCrossScopeInterest(reducercontract.CrossScopeInterestModeReplace, nil, nil, []string{"r_target"}, false))
			ackConsumer(dID, "repo:sci-disjoint-"+mode, reducercontract.BuildCrossScopeInterest(reducercontract.CrossScopeInterestModeReplace, nil, nil, []string{"r_other"}, false))
			ackConsumer(nID, "vuln:nvd:nonrel-"+mode, reducercontract.BuildCrossScopeInterest(reducercontract.CrossScopeInterestModeReplace, nil, nil, nil, false))
			cStore := completionstore.NewCrossScopeCompletionStore(SQLDB{DB: db})
			cStore.Now = func() time.Time { return t1.Add(time.Second) }
			cLease, ok, err := cStore.Claim(ctx, "fanout-11966-a-"+mode, time.Minute)
			if err != nil || !ok {
				t.Fatalf("(a) claim bounded ci_cd event = %+v ok=%v err=%v", cLease, ok, err)
			}
			fRes, err := cStore.Fanout(ctx, cLease, 500)
			if err != nil || fRes.IntentsEnqueued != 1 {
				t.Fatalf("(a) bounded ci_cd fanout = %+v err=%v, want 1 wake (matching consumer only)", fRes, err)
			}
			for _, tc := range []struct{ id, want string }{{mID, "pending"}, {dID, "succeeded"}, {nID, "succeeded"}} {
				var st string
				if err := db.QueryRowContext(ctx, `SELECT status FROM fact_work_items WHERE work_item_id = $1`, tc.id).Scan(&st); err != nil {
					t.Fatalf("(a) read %s status: %v", tc.id, err)
				}
				if st != tc.want {
					t.Fatalf("(a) %s status = %s, want %s", tc.id, st, tc.want)
				}
			}
			if _, err := db.ExecContext(ctx, `DELETE FROM fact_work_items WHERE work_item_id IN ($1,$2,$3)`, mID, dID, nID); err != nil {
				t.Fatalf("(a) cleanup sci consumers: %v", err)
			}

			// (b) Crash-recovered unchanged retry: attempt 1 writes + sets owed, dies;
			// attempt 2 rewrites identically (changed=0) -> emits unbounded.
			clearEvents()
			t2a, t2b := base.Add(2*time.Second), base.Add(3*time.Second)
			scopeB, genB, workB := "repository:r_crash_unch_"+mode, "gen_b_"+mode, "cicd_11966_b_"+mode
			seedActiveScopeGen11920(t, ctx, db, scopeB, genB, t2a)
			seedClaimedWorkItem11920(t, ctx, db, workB, scopeB, genB, reducer.DomainCICDRunCorrelation, owner, 0, t2a)
			dB := decision("run-b-"+mode, "repository:r_b", "sha256:b1", "ghcr.io/org/b:v1", "prod")
			_ = writeCICDDecision11966(t, ctx, db, owner, reducercontract.Intent{
				IntentID: workB, ScopeID: scopeB, GenerationID: genB,
				Domain: reducer.DomainCICDRunCorrelation, ClaimedAt: &t2a,
			}, dB)
			// Crash before Ack; attempt 2 reclaims at t2b.
			seedClaimedWorkItem11920(t, ctx, db, workB, scopeB, genB, reducer.DomainCICDRunCorrelation, owner, 0, t2b)
			intentB2 := reducercontract.Intent{
				IntentID: workB, ScopeID: scopeB, GenerationID: genB,
				Domain: reducer.DomainCICDRunCorrelation, ClaimedAt: &t2b,
			}
			resB2 := writeCICDDecision11966(t, ctx, db, owner, intentB2, dB)
			if resB2.SubSignals[cicdrun.CompletionChangedSignal] != 0 {
				t.Fatalf("(b) retry verdict = %v, want 0 (unchanged)", resB2.SubSignals)
			}
			ackOne(t2b, intentB2, resB2)
			assertCICDCompletionOwedCleared11966(t, ctx, db, workB)
			unb, digests, refs, repos = readCICDCompletionEvent11966(t, ctx, db)
			if !unb || len(digests) != 0 || len(refs) != 0 || len(repos) != 0 {
				t.Fatalf("(b) crash unchanged retry = unb=%v d=%v r=%v repo=%v, want unbounded empty arrays", unb, digests, refs, repos)
			}

			// (c) Crash-recovered changed retry: attempt 1 writes + sets owed(t3a), dies;
			// attempt 2 writes a different change -> RecordCompletionOwed preserves t3a;
			// Ack sees owed_prior and fails open to unbounded.
			clearEvents()
			t3a, t3b := base.Add(4*time.Second), base.Add(5*time.Second)
			scopeC, genC, workC := "repository:r_crash_chg_"+mode, "gen_c_"+mode, "cicd_11966_c_"+mode
			seedActiveScopeGen11920(t, ctx, db, scopeC, genC, t3a)
			seedClaimedWorkItem11920(t, ctx, db, workC, scopeC, genC, reducer.DomainCICDRunCorrelation, owner, 0, t3a)
			_ = writeCICDDecision11966(t, ctx, db, owner, reducercontract.Intent{
				IntentID: workC, ScopeID: scopeC, GenerationID: genC,
				Domain: reducer.DomainCICDRunCorrelation, ClaimedAt: &t3a,
			}, decision("run-c-"+mode, "repository:r_c1", "sha256:c1", "ghcr.io/org/c1:v1", "prod"))
			seedClaimedWorkItem11920(t, ctx, db, workC, scopeC, genC, reducer.DomainCICDRunCorrelation, owner, 0, t3b)
			intentC2 := reducercontract.Intent{
				IntentID: workC, ScopeID: scopeC, GenerationID: genC,
				Domain: reducer.DomainCICDRunCorrelation, ClaimedAt: &t3b,
			}
			resC2 := writeCICDDecision11966(t, ctx, db, owner, intentC2, decision("run-c2-"+mode, "repository:r_c2", "sha256:c2", "ghcr.io/org/c2:v1", "staging"))
			if resC2.SubSignals[cicdrun.CompletionChangedSignal] != 1 {
				t.Fatalf("(c) second attempt verdict = %v, want 1", resC2.SubSignals)
			}
			var recordedAttempt string
			if err := db.QueryRowContext(ctx, `SELECT COALESCE(payload->>$2, '') FROM fact_work_items WHERE work_item_id = $1`,
				workC, cicdrun.PayloadKeyCompletionOwedAttempt).Scan(&recordedAttempt); err != nil {
				t.Fatalf("(c) read recorded attempt: %v", err)
			}
			wantFirstAttempt := t3a.UTC().Format("2006-01-02T15:04:05.000000Z")
			if recordedAttempt != wantFirstAttempt {
				t.Fatalf("(c) preserved attempt = %q, want attempt 1 %q", recordedAttempt, wantFirstAttempt)
			}
			ackOne(t3b, intentC2, resC2)
			assertCICDCompletionOwedCleared11966(t, ctx, db, workC)
			unb, digests, refs, repos = readCICDCompletionEvent11966(t, ctx, db)
			if !unb || len(digests) != 0 || len(refs) != 0 || len(repos) != 0 {
				t.Fatalf("(c) crash changed retry = unb=%v d=%v r=%v repo=%v, want unbounded empty arrays", unb, digests, refs, repos)
			}

			// (d) Legacy rolling-upgrade owed marker (cicd_completion_owed='true' without
			// cicd_completion_owed_attempt): Ack with bounded keys must fail open to unbounded.
			clearEvents()
			t4 := base.Add(6 * time.Second)
			scopeD, genD, workD := "repository:r_legacy_"+mode, "gen_d_"+mode, "cicd_11966_d_"+mode
			seedActiveScopeGen11920(t, ctx, db, scopeD, genD, t4)
			seedClaimedWorkItem11920(t, ctx, db, workD, scopeD, genD, reducer.DomainCICDRunCorrelation, owner, 0, t4)
			if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET payload = jsonb_set(payload, '{cicd_completion_owed}', 'true'::jsonb, TRUE)
WHERE work_item_id = $1`, workD); err != nil {
				t.Fatalf("(d) seed legacy owed marker: %v", err)
			}
			intentD := reducercontract.Intent{
				IntentID: workD, ScopeID: scopeD, GenerationID: genD,
				Domain: reducer.DomainCICDRunCorrelation, ClaimedAt: &t4,
			}
			resD := reducercontract.Result{
				IntentID:              workD,
				Domain:                reducer.DomainCICDRunCorrelation,
				Status:                reducercontract.ResultStatusSucceeded,
				SubSignals:            map[string]float64{cicdrun.CompletionChangedSignal: 1},
				CrossScopeChangedKeys: reducercontract.BuildCrossScopeChangedKeys([]string{"sha256:d1"}, nil, []string{"r_d1"}, false),
			}
			ackOne(t4, intentD, resD)
			assertCICDCompletionOwedCleared11966(t, ctx, db, workD)
			unb, digests, refs, repos = readCICDCompletionEvent11966(t, ctx, db)
			if !unb || len(digests) != 0 || len(refs) != 0 || len(repos) != 0 {
				t.Fatalf("(d) legacy owed marker = unb=%v d=%v r=%v repo=%v, want unbounded empty arrays", unb, digests, refs, repos)
			}

			// (e) Concurrent cross_scope_replay_required race: attempt 1 writes + sets owed(t5a),
			// concurrent fanout flags cross_scope_replay_required=TRUE before Ack -> BEFORE UPDATE
			// trigger rewrites status to pending, emits 0 events, and Ack preserves both owed markers
			// so attempt 2 (unchanged) still emits unbounded and clears both markers.
			clearEvents()
			t5a, t5b := base.Add(6500*time.Millisecond), base.Add(6750*time.Millisecond)
			scopeE, genE, workE := "repository:r_replay_"+mode, "gen_e_"+mode, "cicd_11966_e_"+mode
			seedActiveScopeGen11920(t, ctx, db, scopeE, genE, t5a)
			seedClaimedWorkItem11920(t, ctx, db, workE, scopeE, genE, reducer.DomainCICDRunCorrelation, owner, 0, t5a)
			dE := decision("run-e-"+mode, "repository:r_e", "sha256:e1", "ghcr.io/org/e:v1", "prod")
			intentE1 := reducercontract.Intent{IntentID: workE, ScopeID: scopeE, GenerationID: genE, Domain: reducer.DomainCICDRunCorrelation, ClaimedAt: &t5a}
			resE1 := writeCICDDecision11966(t, ctx, db, owner, intentE1, dE)
			if _, err := db.ExecContext(ctx, `UPDATE fact_work_items SET cross_scope_replay_required = TRUE WHERE work_item_id = $1`, workE); err != nil {
				t.Fatalf("(e) flag cross_scope_replay_required: %v", err)
			}
			ackOne(t5a, intentE1, resE1)
			var stE string
			var hasOwedE, hasAttE bool
			if err := db.QueryRowContext(ctx, `
SELECT status, payload ? 'cicd_completion_owed', payload ? 'cicd_completion_owed_attempt'
FROM fact_work_items WHERE work_item_id = $1`, workE).Scan(&stE, &hasOwedE, &hasAttE); err != nil {
				t.Fatalf("(e) read post-replay-ack state: %v", err)
			}
			if stE != "pending" || !hasOwedE || !hasAttE {
				t.Fatalf("(e) post-replay-ack = status=%s owed=%v attempt=%v, want pending/true/true", stE, hasOwedE, hasAttE)
			}
			var evCntE int
			if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cross_scope_completion_events WHERE producer_domain = 'ci_cd_run_correlation'`).Scan(&evCntE); err != nil {
				t.Fatalf("(e) count events after replay-ack: %v", err)
			}
			if evCntE != 0 {
				t.Fatalf("(e) events after replay-ack = %d, want 0", evCntE)
			}
			seedClaimedWorkItem11920(t, ctx, db, workE, scopeE, genE, reducer.DomainCICDRunCorrelation, owner, 0, t5b)
			intentE2 := reducercontract.Intent{IntentID: workE, ScopeID: scopeE, GenerationID: genE, Domain: reducer.DomainCICDRunCorrelation, ClaimedAt: &t5b}
			resE2 := writeCICDDecision11966(t, ctx, db, owner, intentE2, dE)
			if resE2.SubSignals[cicdrun.CompletionChangedSignal] != 0 {
				t.Fatalf("(e) attempt 2 verdict = %v, want 0 (unchanged)", resE2.SubSignals)
			}
			ackOne(t5b, intentE2, resE2)
			assertCICDCompletionOwedCleared11966(t, ctx, db, workE)
			unb, digests, refs, repos = readCICDCompletionEvent11966(t, ctx, db)
			if !unb || len(digests) != 0 || len(refs) != 0 || len(repos) != 0 {
				t.Fatalf("(e) attempt 2 after replay-ack = unb=%v d=%v r=%v repo=%v, want unbounded empty arrays", unb, digests, refs, repos)
			}
		})
	}

	// (e) Mixed batch: one normal changed item + one unchanged sibling stays bounded;
	// one normal changed item + one prior-attempt owed item fails open to unbounded.
	t.Run("mixed_batch", func(t *testing.T) {
		t5 := base.Add(7 * time.Second)
		q := reducerqueue.NewReducerQueue(SQLDB{DB: db}, owner, time.Minute)
		q.Now = func() time.Time { return t5 }

		clearEvents()
		seedActiveScopeGen11920(t, ctx, db, "repository:r_mix1", "gen_mix1", t5)
		seedClaimedWorkItem11920(t, ctx, db, "cicd_11966_mix_chg", "repository:r_mix1", "gen_mix1", reducer.DomainCICDRunCorrelation, owner, 0, t5)
		seedActiveScopeGen11920(t, ctx, db, "repository:r_mix2", "gen_mix2", t5)
		seedClaimedWorkItem11920(t, ctx, db, "cicd_11966_mix_unch", "repository:r_mix2", "gen_mix2", reducer.DomainCICDRunCorrelation, owner, 0, t5)
		iChg := reducercontract.Intent{IntentID: "cicd_11966_mix_chg", ScopeID: "repository:r_mix1", GenerationID: "gen_mix1", Domain: reducer.DomainCICDRunCorrelation, ClaimedAt: &t5}
		iUnch := reducercontract.Intent{IntentID: "cicd_11966_mix_unch", ScopeID: "repository:r_mix2", GenerationID: "gen_mix2", Domain: reducer.DomainCICDRunCorrelation, ClaimedAt: &t5}
		rChg := writeCICDDecision11966(t, ctx, db, owner, iChg, decision("run-mix1", "repository:r_mix1", "sha256:m1", "ghcr.io/org/m1:v1", "prod"))
		rUnch := reducercontract.Result{IntentID: iUnch.IntentID, Domain: iUnch.Domain, Status: reducercontract.ResultStatusSucceeded, SubSignals: map[string]float64{cicdrun.CompletionChangedSignal: 0}}
		if err := q.AckBatch(ctx, []reducercontract.Intent{iChg, iUnch}, []reducercontract.Result{rChg, rUnch}); err != nil {
			t.Fatalf("mixed batch changed+unchanged ack: %v", err)
		}
		assertCICDCompletionOwedCleared11966(t, ctx, db, iChg.IntentID)
		unb, digests, refs, repos := readCICDCompletionEvent11966(t, ctx, db)
		if unb || !reflect.DeepEqual(digests, []string{"sha256:m1"}) || !reflect.DeepEqual(refs, []string{"ghcr.io/org/m1:v1"}) || !reflect.DeepEqual(repos, []string{"r_mix1"}) {
			t.Fatalf("mixed batch changed+unchanged = unb=%v d=%v r=%v repo=%v, want bounded m1", unb, digests, refs, repos)
		}

		clearEvents()
		t6a, t6b := base.Add(8*time.Second), base.Add(9*time.Second)
		q.Now = func() time.Time { return t6b }
		seedActiveScopeGen11920(t, ctx, db, "repository:r_mix3", "gen_mix3", t6b)
		seedClaimedWorkItem11920(t, ctx, db, "cicd_11966_mix_ok", "repository:r_mix3", "gen_mix3", reducer.DomainCICDRunCorrelation, owner, 0, t6b)
		seedActiveScopeGen11920(t, ctx, db, "repository:r_mix4", "gen_mix4", t6a)
		seedClaimedWorkItem11920(t, ctx, db, "cicd_11966_mix_prior", "repository:r_mix4", "gen_mix4", reducer.DomainCICDRunCorrelation, owner, 0, t6a)
		dPrior := decision("run-mix4", "repository:r_mix4", "sha256:m4", "ghcr.io/org/m4:v1", "prod")
		_ = writeCICDDecision11966(t, ctx, db, owner, reducercontract.Intent{IntentID: "cicd_11966_mix_prior", ScopeID: "repository:r_mix4", GenerationID: "gen_mix4", Domain: reducer.DomainCICDRunCorrelation, ClaimedAt: &t6a}, dPrior)
		seedClaimedWorkItem11920(t, ctx, db, "cicd_11966_mix_prior", "repository:r_mix4", "gen_mix4", reducer.DomainCICDRunCorrelation, owner, 0, t6b)
		iOK := reducercontract.Intent{IntentID: "cicd_11966_mix_ok", ScopeID: "repository:r_mix3", GenerationID: "gen_mix3", Domain: reducer.DomainCICDRunCorrelation, ClaimedAt: &t6b}
		iPrior := reducercontract.Intent{IntentID: "cicd_11966_mix_prior", ScopeID: "repository:r_mix4", GenerationID: "gen_mix4", Domain: reducer.DomainCICDRunCorrelation, ClaimedAt: &t6b}
		rOK := writeCICDDecision11966(t, ctx, db, owner, iOK, decision("run-mix3", "repository:r_mix3", "sha256:m3", "ghcr.io/org/m3:v1", "prod"))
		rPrior := writeCICDDecision11966(t, ctx, db, owner, iPrior, dPrior)
		if err := q.AckBatch(ctx, []reducercontract.Intent{iOK, iPrior}, []reducercontract.Result{rOK, rPrior}); err != nil {
			t.Fatalf("mixed batch changed+prior ack: %v", err)
		}
		assertCICDCompletionOwedCleared11966(t, ctx, db, iOK.IntentID)
		assertCICDCompletionOwedCleared11966(t, ctx, db, iPrior.IntentID)
		unb, digests, refs, repos = readCICDCompletionEvent11966(t, ctx, db)
		if !unb || len(digests) != 0 || len(refs) != 0 || len(repos) != 0 {
			t.Fatalf("mixed batch changed+prior = unb=%v d=%v r=%v repo=%v, want unbounded empty arrays", unb, digests, refs, repos)
		}
	})
}

func TestCrossScopeCompletionUnboundedSkipsNonRelevant11966Live(t *testing.T) {
	db, ctx := openIsolatedLiveDB(t, "cscope_11966_unb", "set ESHU_POSTGRES_DSN to run #11966 unbounded fanout proof")
	now := time.Now().UTC().Truncate(time.Microsecond)
	const (
		owner       = "worker-11966-unb"
		fanoutOwner = "fanout-11966-unb"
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

	ackSCI("sci_non_relevant", "vuln:nvd:nonrel", reducercontract.BuildCrossScopeInterest(reducercontract.CrossScopeInterestModeReplace, nil, nil, nil, false))
	ackSCI("sci_relevant_bounded", "repo:rel-bounded", reducercontract.BuildCrossScopeInterest(reducercontract.CrossScopeInterestModeReplace, []string{"sha256:other"}, nil, nil, false))
	ackSCI("sci_unbounded_interest", "repo:unb-interest", reducercontract.BuildCrossScopeInterest(reducercontract.CrossScopeInterestModeReplace, nil, nil, nil, true))

	// #12876: In-flight running SCI item with cross_scope_producer_relevant = FALSE
	// is skipped just like a succeeded non-relevant item; an in-flight unbounded
	// (first-run) SCI item IS still flagged.
	seedActiveScopeGen11920(t, ctx, db, "repo:inflight-nonrel", "gen-inflight-nonrel", now)
	seedClaimedWorkItem11920(t, ctx, db, "sci_inflight_nonrel", "repo:inflight-nonrel", "gen-inflight-nonrel", reducer.DomainSupplyChainImpact, owner, 0, now)
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'running', cross_scope_interest_unbounded = FALSE, cross_scope_producer_relevant = FALSE
WHERE work_item_id = 'sci_inflight_nonrel'`); err != nil {
		t.Fatal(err)
	}
	seedActiveScopeGen11920(t, ctx, db, "repo:inflight-unb", "gen-inflight-unb", now)
	seedClaimedWorkItem11920(t, ctx, db, "sci_inflight_unb", "repo:inflight-unb", "gen-inflight-unb", reducer.DomainSupplyChainImpact, owner, 0, now)
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'running', cross_scope_interest_unbounded = TRUE, cross_scope_producer_relevant = TRUE
WHERE work_item_id = 'sci_inflight_unb'`); err != nil {
		t.Fatal(err)
	}

	// Emit an unbounded ci_cd_run_correlation completion event.
	seedActiveScopeGen11920(t, ctx, db, "repository:ci-unb", "gen-ci-unb", now)
	seedClaimedWorkItem11920(t, ctx, db, "prod_ci_unb", "repository:ci-unb", "gen-ci-unb", reducer.DomainCICDRunCorrelation, owner, 0, now)
	if err := queue.Ack(ctx, reducercontract.Intent{
		IntentID: "prod_ci_unb", ScopeID: "repository:ci-unb", GenerationID: "gen-ci-unb",
		Domain: reducer.DomainCICDRunCorrelation, ClaimedAt: &now,
	}, reducercontract.Result{
		SubSignals: map[string]float64{cicdrun.CompletionChangedSignal: 1},
	}); err != nil {
		t.Fatalf("ack unbounded ci_cd producer: %v", err)
	}

	store := completionstore.NewCrossScopeCompletionStore(SQLDB{DB: db})
	store.Now = func() time.Time { return now.Add(time.Second) }
	lease, ok, err := store.Claim(ctx, fanoutOwner, time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim unbounded event = %+v ok=%v err=%v", lease, ok, err)
	}
	res, err := store.Fanout(ctx, lease, 500)
	if err != nil || res.IntentsEnqueued != 3 {
		t.Fatalf("unbounded fanout = %+v err=%v, want 3 wakes (relevant_bounded, unbounded_interest, inflight)", res, err)
	}

	check := func(id, wantStatus string, wantReplay bool, wantReason string) {
		t.Helper()
		var status string
		var replay bool
		var reason sql.NullString
		if err := db.QueryRowContext(ctx, `
SELECT status, cross_scope_replay_required, last_requeue_reason
FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&status, &replay, &reason); err != nil {
			t.Fatalf("read %s: %v", id, err)
		}
		if status != wantStatus || replay != wantReplay || reason.String != wantReason {
			t.Fatalf("%s = status=%s replay=%v reason=%q, want %s/%v/%q", id, status, replay, reason.String, wantStatus, wantReplay, wantReason)
		}
	}
	check("sci_non_relevant", "succeeded", false, "")
	check("sci_relevant_bounded", "pending", false, "completion_wake")
	check("sci_unbounded_interest", "pending", false, "completion_wake")
	check("sci_inflight_nonrel", "running", false, "")
	check("sci_inflight_unb", "running", true, "completion_wake")
}
