// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12724 disposable PostgreSQL 18 proof that the same-generation repo_dependency replace is fenced on the reducer claim: a deployment_mapping execution whose claim was taken over (stale last_attempt_at) or expired (claim_until in the past) fails with ErrExecutionClaimRejected and changes no relationship_candidates, resolved_relationships, shared_projection_intents, or claimant row, so it can neither prune a valid successor's edges nor reopen retract:repo:R, nor resurrect a retracted edge; a live claim over the same input writes, so the snapshots can fail; disposable database from ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	crossrepo "github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
)

// replaceClaimWorkItem is the reader's deployment_mapping work item.
const replaceClaimWorkItem = "dm-12724-reader"

// pinnedReplaceEvidence is the evidence one execution read when it started:
// a zombie resolver works from what it loaded before its claim moved on.
type pinnedReplaceEvidence struct{ facts []relationships.EvidenceFact }

func (p pinnedReplaceEvidence) ListEvidenceFacts(context.Context, string) ([]relationships.EvidenceFact, error) {
	return append([]relationships.EvidenceFact(nil), p.facts...), nil
}

// replaceClaimSnapshot is every row a replace of the reader's generation can
// write, plus the claimant row, rendered as JSON text so any column change
// (payload, completed_at, created_at, updated_at) shows.
func replaceClaimSnapshot(t *testing.T, ctx context.Context, db *sql.DB, w replaceLiveWorld) []string {
	t.Helper()
	var out []string
	for _, query := range []string{
		`SELECT 'candidate ' || row_to_json(c)::text FROM relationship_candidates c WHERE generation_id = $1`,
		`SELECT 'resolved ' || row_to_json(r)::text FROM resolved_relationships r WHERE generation_id = $1`,
		`SELECT 'intent ' || row_to_json(i)::text FROM shared_projection_intents i WHERE generation_id = $1`,
		`SELECT 'generation ' || row_to_json(g)::text FROM relationship_generations g WHERE generation_id = $1`,
	} {
		out = append(out, replaceLiveStrings(t, ctx, db, query+` ORDER BY 1`, w.reader.genID)...)
	}
	out = append(out, replaceLiveStrings(t, ctx, db, `
SELECT 'claimant ' || status || ' ' || last_attempt_at::text || ' ' || updated_at::text
FROM fact_work_items WHERE work_item_id = $1`, replaceClaimWorkItem)...)
	return out
}

// resolveReplaceClaimed runs the reader's resolution as the claimed
// deployment_mapping execution (production's ResolveClaimedWithDigest) over
// pinned evidence, through the real writer, persister, and wake.
func resolveReplaceClaimed(
	ctx context.Context, db *sql.DB, w replaceLiveWorld, facts []relationships.EvidenceFact, claimedAt time.Time,
) error {
	handler := crossrepo.CrossRepoRelationshipHandler{
		EvidenceLoader:  pinnedReplaceEvidence{facts: facts},
		IntentWriter:    intentsstore.NewSharedIntentAcceptanceWriter(SQLDB{DB: db}),
		Persister:       w.store,
		CorrelationWake: w.store,
	}
	_, _, err := handler.ResolveClaimedWithDigest(ctx, reducercontract.Intent{
		IntentID:     replaceClaimWorkItem,
		ScopeID:      w.reader.scopeID,
		GenerationID: w.reader.genID,
		Domain:       reducercontract.DomainDeploymentMapping,
		ClaimedAt:    &claimedAt,
	})
	return err
}

func replaceClaimTargets(t *testing.T, ctx context.Context, db *sql.DB, genID, target string) []string {
	t.Helper()
	return replaceLiveStrings(t, ctx, db, `
SELECT 'candidate' FROM relationship_candidates WHERE generation_id = $1 AND target_repo_id = $2
UNION ALL
SELECT 'resolved' FROM resolved_relationships WHERE generation_id = $1 AND target_repo_id = $2
UNION ALL
SELECT 'intent' FROM shared_projection_intents
WHERE generation_id = $1 AND projection_domain = 'repo_dependency' AND payload->>'target_repo_id' = $2
ORDER BY 1`, genID, target)
}

// seedReplaceClaimRetractDone drives one valid drop of owner-b (so the
// retract:repo:R row exists and is done) and then a re-add of owner-b: the
// successor's current truth holds owner-a, owner-b, and the retract row done.
func seedReplaceClaimRetractDone(t *testing.T, ctx context.Context, db *sql.DB, w replaceLiveWorld) {
	t.Helper()
	retractReplaceLive(t, ctx, w, replaceLiveRemoteState(replaceLiveOwnerA, "a"))
	mustResolveReplaceLive(t, ctx, db, w)
	completeReplaceLiveIntents(t, ctx, db, w.reader.genID)
	if err := w.store.UpsertEvidenceFacts(ctx, w.reader.genID, []relationships.EvidenceFact{
		replaceLiveRemoteState(replaceLiveOwnerB, "b"),
	}); err != nil {
		t.Fatalf("UpsertEvidenceFacts(re-add) error = %v", err)
	}
	mustResolveReplaceLive(t, ctx, db, w)
	completeReplaceLiveIntents(t, ctx, db, w.reader.genID)
}

func TestSharedIntentGenerationReplaceClaimFenceLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #12724 replace claim-fence proof")
	}
	ctx := context.Background()
	// The zombie read evidence without the owner-b key: replayed under a dead
	// claim it would prune the successor's owner-b edge and reopen the retract.
	shrunk := []relationships.EvidenceFact{replaceLiveRemoteState(replaceLiveOwnerA, "a"), replaceLiveUnrelatedFact()}

	for _, tc := range []struct {
		name string
		// kill turns the zombie's claim dead and returns the claimed_at the
		// zombie still holds.
		kill func(t *testing.T, ctx context.Context, db *sql.DB, w replaceLiveWorld, zombieAt time.Time) time.Time
	}{
		{"taken_over_claim", func(t *testing.T, ctx context.Context, db *sql.DB, w replaceLiveWorld, zombieAt time.Time) time.Time {
			// A successor reclaimed the item: last_attempt_at moved on.
			claimFingerprintGateItem(t, ctx, db, replaceClaimWorkItem, w.reader.scopeID, w.reader.genID,
				reducercontract.DomainDeploymentMapping, zombieAt.Add(time.Minute))
			return zombieAt
		}},
		{"expired_claim", func(t *testing.T, ctx context.Context, db *sql.DB, w replaceLiveWorld, zombieAt time.Time) time.Time {
			if _, err := db.ExecContext(ctx, `UPDATE fact_work_items SET claim_until = clock_timestamp() - interval '1 second'
WHERE work_item_id = $1`, replaceClaimWorkItem); err != nil {
				t.Fatalf("expire claim: %v", err)
			}
			return zombieAt
		}},
	} {
		t.Run(tc.name+"_cannot_prune_successor_edges_or_reopen_retract", func(t *testing.T) {
			db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
			w := seedReplaceLiveWorld(t, ctx, db)
			seedReplaceLiveBaseline(t, ctx, db, w)
			seedReplaceClaimRetractDone(t, ctx, db, w)
			zombieAt := w.at.Add(10 * time.Minute)
			claimFingerprintGateItem(t, ctx, db, replaceClaimWorkItem, w.reader.scopeID, w.reader.genID,
				reducercontract.DomainDeploymentMapping, zombieAt)
			held := tc.kill(t, ctx, db, w, zombieAt)

			before := replaceClaimSnapshot(t, ctx, db, w)
			err := resolveReplaceClaimed(ctx, db, w, shrunk, held)
			if !errors.Is(err, reducercontract.ErrExecutionClaimRejected) {
				t.Fatalf("zombie resolve error = %v, want ErrExecutionClaimRejected", err)
			}
			if after := replaceClaimSnapshot(t, ctx, db, w); !slices.Equal(before, after) {
				t.Fatalf("zombie replace changed rows:\nbefore=%v\nafter=%v", before, after)
			}
			assertReplaceLiveStrings(t, "retract row after zombie", replaceLiveIntentKeys(t, ctx, db, w.reader.genID), []string{
				"repo:" + replaceLiveReader + "->" + replaceLiveConfig + "|DEPLOYS_FROM done",
				"repo:" + replaceLiveReader + "->" + replaceLiveOwnerA + "|READS_CONFIG_FROM done",
				"repo:" + replaceLiveReader + "->" + replaceLiveOwnerB + "|READS_CONFIG_FROM done",
				"retract:repo:" + replaceLiveReader + " done",
			})

			// Positive control: the live claim over the same input does
			// prune and reopen the retract row, so the checks above can fail.
			live := zombieAt.Add(time.Minute) // the successor's claim
			if tc.name == "expired_claim" {
				live = zombieAt.Add(2 * time.Minute)
				claimFingerprintGateItem(t, ctx, db, replaceClaimWorkItem, w.reader.scopeID, w.reader.genID,
					reducercontract.DomainDeploymentMapping, live)
			}
			if err := resolveReplaceClaimed(ctx, db, w, shrunk, live); err != nil {
				t.Fatalf("live claim resolve error = %v", err)
			}
			if got := replaceClaimTargets(t, ctx, db, w.reader.genID, replaceLiveOwnerB); len(got) != 0 {
				t.Fatalf("owner-b rows after the live claim's replace = %v, want none", got)
			}
			assertReplaceLiveStrings(t, "intents after the live claim", replaceLiveIntentKeys(t, ctx, db, w.reader.genID), []string{
				"repo:" + replaceLiveReader + "->" + replaceLiveConfig + "|DEPLOYS_FROM done",
				"repo:" + replaceLiveReader + "->" + replaceLiveOwnerA + "|READS_CONFIG_FROM done",
				"retract:repo:" + replaceLiveReader + " pending",
			})
		})
	}

	t.Run("dead_claim_cannot_resurrect_a_retracted_edge", func(t *testing.T) {
		db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
		w := seedReplaceLiveWorld(t, ctx, db)
		seedReplaceLiveBaseline(t, ctx, db, w)
		// The zombie loaded the pre-retract evidence (owner-a and owner-b).
		preRetract, err := w.store.ListEvidenceFacts(ctx, w.reader.genID)
		if err != nil {
			t.Fatalf("ListEvidenceFacts() error = %v", err)
		}
		zombieAt := w.at.Add(10 * time.Minute)
		claimFingerprintGateItem(t, ctx, db, replaceClaimWorkItem, w.reader.scopeID, w.reader.genID,
			reducercontract.DomainDeploymentMapping, zombieAt)

		// Owner-b dropped key b; the successor resolves the retraction.
		retractReplaceLive(t, ctx, w, replaceLiveRemoteState(replaceLiveOwnerA, "a"))
		successorAt := zombieAt.Add(time.Minute)
		claimFingerprintGateItem(t, ctx, db, replaceClaimWorkItem, w.reader.scopeID, w.reader.genID,
			reducercontract.DomainDeploymentMapping, successorAt)
		current, err := w.store.ListEvidenceFacts(ctx, w.reader.genID)
		if err != nil {
			t.Fatalf("ListEvidenceFacts() error = %v", err)
		}
		if err := resolveReplaceClaimed(ctx, db, w, current, successorAt); err != nil {
			t.Fatalf("successor resolve error = %v", err)
		}
		if got := replaceClaimTargets(t, ctx, db, w.reader.genID, replaceLiveOwnerB); len(got) != 0 {
			t.Fatalf("owner-b rows after the retraction = %v, want none", got)
		}

		before := replaceClaimSnapshot(t, ctx, db, w)
		err = resolveReplaceClaimed(ctx, db, w, preRetract, zombieAt)
		if !errors.Is(err, reducercontract.ErrExecutionClaimRejected) {
			t.Fatalf("zombie resolve error = %v, want ErrExecutionClaimRejected", err)
		}
		if got := replaceClaimTargets(t, ctx, db, w.reader.genID, replaceLiveOwnerB); len(got) != 0 {
			t.Fatalf("zombie resurrected owner-b rows %v, want none", got)
		}
		if after := replaceClaimSnapshot(t, ctx, db, w); !slices.Equal(before, after) {
			t.Fatalf("zombie replace changed rows:\nbefore=%v\nafter=%v", before, after)
		}
	})
}
