// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12724 disposable PostgreSQL 18 proof of the same-generation repo_dependency replace for terraform_remote_state: an owner drop prunes the reader's intent, resolved row, and candidate, reopens the retract unit, and wakes the dropped owner, and a repeat is a no-op; an owner move prunes the old owner and writes the new one; ambiguity leaves zero remote-state edges; pruning the reader's only edge wakes the reader's own items, and a re-add of the same identity with new content reopens them again; a crash between the replace and the wake still wakes on retry; disposable database from ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN; about 5.5 s on local PostgreSQL 18.6 on 2026-12-13; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	crossrepo "github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
)

// The #12724 same-generation replace proofs. A reader repository's deferred
// terraform_remote_state evidence shrinks under its already-active
// generation (the owner dropped, moved, or made ambiguous a state key), and
// the cross-repo resolver re-runs that same generation. The replace must
// delete the stale resolved, candidate, and write-intent rows, reopen the
// reader's retract row so the projection runner retracts and rewrites the
// unit, and wake the dropped target's correlation item, while unrelated
// evidence and consumers stay untouched. Gated on
// ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN, on the full
// production bootstrap schema.

const (
	replaceLiveReader = "repo-12724-reader"
	replaceLiveOwnerA = "repo-12724-owner-a"
	replaceLiveOwnerB = "repo-12724-owner-b"
	replaceLiveMoved  = "repo-12724-owner-moved"
	replaceLiveConfig = "repo-12724-config"
)

type replaceLiveWorld struct {
	reader, ownerB, unrelated fingerprintGateScope
	store                     *RelationshipStore
	at                        time.Time
}

func seedReplaceLiveWorld(t *testing.T, ctx context.Context, db *sql.DB) replaceLiveWorld {
	t.Helper()
	w := replaceLiveWorld{
		reader:    fingerprintGateScope{scopeID: "git:12724-reader", genID: "gen-12724-r-1", repoID: replaceLiveReader},
		ownerB:    fingerprintGateScope{scopeID: "git:12724-owner-b", genID: "gen-12724-b-1", repoID: replaceLiveOwnerB},
		unrelated: fingerprintGateScope{scopeID: "git:12724-unrelated", genID: "gen-12724-u-1", repoID: "repo-12724-unrelated"},
		store:     completionWakeStore(db),
		at:        time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour),
	}
	for _, scope := range []fingerprintGateScope{w.reader, w.ownerB, w.unrelated} {
		seedFingerprintGateScope(t, ctx, db, scope)
	}
	return w
}

func replaceLiveRemoteState(target, key string) relationships.EvidenceFact {
	return relationships.EvidenceFact{
		EvidenceKind:     relationships.EvidenceKindTerraformRemoteState,
		RelationshipType: relationships.RelReadsConfigFrom,
		SourceRepoID:     replaceLiveReader,
		TargetRepoID:     target,
		Confidence:       0.95,
		Rationale:        "terraform_remote_state " + key,
		Details:          map[string]any{"state_key": key},
	}
}

// replaceLiveUnrelatedFact is evidence of another kind under the reader's
// generation; no remote-state retraction may touch it.
func replaceLiveUnrelatedFact() relationships.EvidenceFact {
	return relationships.EvidenceFact{
		EvidenceKind:     relationships.EvidenceKindTerraformConfigPath,
		RelationshipType: relationships.RelDeploysFrom,
		SourceRepoID:     replaceLiveReader,
		TargetRepoID:     replaceLiveConfig,
		Confidence:       0.95,
		Rationale:        "unrelated config path",
	}
}

// resolveReplaceLive re-runs the reader's resolution over the evidence stored
// for its active generation through the production writer, persister, and
// completion wake.
func resolveReplaceLive(t *testing.T, ctx context.Context, db *sql.DB, w replaceLiveWorld, wake crossrepo.DeployableUnitCorrelationWaker) error {
	t.Helper()
	handler := crossrepo.CrossRepoRelationshipHandler{
		EvidenceLoader:  w.store,
		IntentWriter:    intents.NewSharedIntentAcceptanceWriter(SQLDB{DB: db}),
		Persister:       w.store,
		CorrelationWake: wake,
	}
	_, err := handler.Resolve(ctx, w.reader.scopeID, w.reader.genID)
	return err
}

func mustResolveReplaceLive(t *testing.T, ctx context.Context, db *sql.DB, w replaceLiveWorld) {
	t.Helper()
	if err := resolveReplaceLive(t, ctx, db, w, w.store); err != nil {
		t.Fatalf("Resolve(%s) error = %v", w.reader.genID, err)
	}
}

func replaceLiveStrings(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			t.Fatalf("scan %q: %v", query, err)
		}
		got = append(got, value)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate %q: %v", query, err)
	}
	return got
}

// persistReplaceResolutionLive is the candidate and resolved write of a
// replace for a test double that forwards to a real store: production
// persists both inside the claim-fenced replace transaction (#12724). A nil
// store persists nothing.
func persistReplaceResolutionLive(
	ctx context.Context,
	store *RelationshipStore,
	req crossrepo.RepoDependencyGenerationReplace,
) (crossrepo.ResolvedUpsertResult, error) {
	if store == nil {
		return crossrepo.ResolvedUpsertResult{}, nil
	}
	if err := store.UpsertCandidates(ctx, req.GenerationID, req.Candidates); err != nil {
		return crossrepo.ResolvedUpsertResult{}, err
	}
	return store.UpsertResolved(ctx, req.GenerationID, req.Resolved)
}

func replaceLiveResolvedTargets(t *testing.T, ctx context.Context, db *sql.DB, genID string) []string {
	t.Helper()
	return replaceLiveStrings(t, ctx, db, `
SELECT target_repo_id || '|' || relationship_type FROM resolved_relationships
WHERE generation_id = $1 ORDER BY 1`, genID)
}

func replaceLiveIntentKeys(t *testing.T, ctx context.Context, db *sql.DB, genID string) []string {
	t.Helper()
	return replaceLiveStrings(t, ctx, db, `
SELECT partition_key || CASE WHEN completed_at IS NULL THEN ' pending' ELSE ' done' END
FROM shared_projection_intents
WHERE generation_id = $1 AND projection_domain = 'repo_dependency' ORDER BY 1`, genID)
}

func replaceLiveEvidenceTargets(t *testing.T, ctx context.Context, db *sql.DB, genID string) []string {
	t.Helper()
	return replaceLiveStrings(t, ctx, db, `
SELECT evidence_kind || '>' || target_repo_id FROM relationship_evidence_facts
WHERE generation_id = $1 ORDER BY 1`, genID)
}

// completeReplaceLiveIntents stands in for the projection runner's mark.
func completeReplaceLiveIntents(t *testing.T, ctx context.Context, db *sql.DB, genID string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
UPDATE shared_projection_intents SET completed_at = clock_timestamp()
WHERE generation_id = $1 AND completed_at IS NULL`, genID); err != nil {
		t.Fatalf("complete intents of %s: %v", genID, err)
	}
}

func retractReplaceLive(t *testing.T, ctx context.Context, w replaceLiveWorld, keep ...relationships.EvidenceFact) int64 {
	t.Helper()
	deleted, err := w.store.RetractTerraformRemoteStateEvidence(ctx, w.reader.genID, replaceLiveReader, keep)
	if err != nil {
		t.Fatalf("RetractTerraformRemoteStateEvidence() error = %v", err)
	}
	return deleted
}

func assertReplaceLiveStrings(t *testing.T, label string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
}

// seedReplaceLiveBaseline stores remote-state reads of owner-a (key a) and
// owner-b (key b) plus one unrelated fact, resolves, projects, and succeeds
// owner-b's and the unrelated scope's correlation items.
func seedReplaceLiveBaseline(t *testing.T, ctx context.Context, db *sql.DB, w replaceLiveWorld) {
	t.Helper()
	if err := w.store.UpsertEvidenceFacts(ctx, w.reader.genID, []relationships.EvidenceFact{
		replaceLiveRemoteState(replaceLiveOwnerA, "a"),
		replaceLiveRemoteState(replaceLiveOwnerB, "b"),
		replaceLiveUnrelatedFact(),
	}); err != nil {
		t.Fatalf("UpsertEvidenceFacts() error = %v", err)
	}
	mustResolveReplaceLive(t, ctx, db, w)
	assertReplaceLiveStrings(t, "baseline resolved", replaceLiveResolvedTargets(t, ctx, db, w.reader.genID), []string{
		replaceLiveConfig + "|DEPLOYS_FROM", replaceLiveOwnerA + "|READS_CONFIG_FROM", replaceLiveOwnerB + "|READS_CONFIG_FROM",
	})
	completeReplaceLiveIntents(t, ctx, db, w.reader.genID)
	succeedFingerprintGateItem(t, ctx, db, "duc-12724-b", w.ownerB, []string{replaceLiveOwnerB}, w.at)
	succeedFingerprintGateItem(t, ctx, db, "duc-12724-u", w.unrelated, []string{w.unrelated.repoID}, w.at)
}

func TestSharedIntentGenerationReplaceRemoteStateLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #12724 same-generation replace proof")
	}
	ctx := context.Background()

	t.Run("drop_prunes_reader_edge_reopens_retract_and_wakes_owner", func(t *testing.T) {
		db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
		w := seedReplaceLiveWorld(t, ctx, db)
		seedReplaceLiveBaseline(t, ctx, db, w)

		// owner-b dropped key b: the backfill keeps only the key-a read.
		if deleted := retractReplaceLive(t, ctx, w, replaceLiveRemoteState(replaceLiveOwnerA, "a")); deleted != 1 {
			t.Fatalf("retracted evidence rows = %d, want 1", deleted)
		}
		assertReplaceLiveStrings(t, "evidence after drop", replaceLiveEvidenceTargets(t, ctx, db, w.reader.genID), []string{
			"TERRAFORM_CONFIG_PATH>" + replaceLiveConfig, "TERRAFORM_REMOTE_STATE>" + replaceLiveOwnerA,
		})
		mustResolveReplaceLive(t, ctx, db, w)

		assertReplaceLiveStrings(t, "resolved after drop", replaceLiveResolvedTargets(t, ctx, db, w.reader.genID), []string{
			replaceLiveConfig + "|DEPLOYS_FROM", replaceLiveOwnerA + "|READS_CONFIG_FROM",
		})
		assertReplaceLiveStrings(t, "intents after drop", replaceLiveIntentKeys(t, ctx, db, w.reader.genID), []string{
			"repo:" + replaceLiveReader + "->" + replaceLiveConfig + "|DEPLOYS_FROM done",
			"repo:" + replaceLiveReader + "->" + replaceLiveOwnerA + "|READS_CONFIG_FROM done",
			"retract:repo:" + replaceLiveReader + " pending",
		})
		assertReplaceLiveStrings(t, "durable pruned repositories", replaceLiveStrings(t, ctx, db,
			intents.ListRepoDependencyPrunedReposSQL, w.reader.scopeID, "repo_dependency:"+w.reader.scopeID, "repo_dependency", w.reader.genID),
			[]string{replaceLiveOwnerB, replaceLiveReader})
		if got := workItemStatus(t, ctx, db, "duc-12724-b"); got != "pending" {
			t.Fatalf("dropped owner duc-12724-b = %q, want pending", got)
		}
		if got := workItemStatus(t, ctx, db, "duc-12724-u"); got != "succeeded" {
			t.Fatalf("unrelated duc-12724-u = %q, want succeeded", got)
		}

		// Idempotent repeat: the same pass again deletes and reopens nothing.
		completeReplaceLiveIntents(t, ctx, db, w.reader.genID)
		succeedFingerprintGateItem(t, ctx, db, "duc-12724-b", w.ownerB, []string{replaceLiveOwnerB}, w.at.Add(time.Minute))
		if deleted := retractReplaceLive(t, ctx, w, replaceLiveRemoteState(replaceLiveOwnerA, "a")); deleted != 0 {
			t.Fatalf("repeat retracted evidence rows = %d, want 0", deleted)
		}
		mustResolveReplaceLive(t, ctx, db, w)
		assertReplaceLiveStrings(t, "intents after repeat", replaceLiveIntentKeys(t, ctx, db, w.reader.genID), []string{
			"repo:" + replaceLiveReader + "->" + replaceLiveConfig + "|DEPLOYS_FROM done",
			"repo:" + replaceLiveReader + "->" + replaceLiveOwnerA + "|READS_CONFIG_FROM done",
			"retract:repo:" + replaceLiveReader + " done",
		})
		if got := workItemStatus(t, ctx, db, "duc-12724-b"); got != "succeeded" {
			t.Fatalf("repeat duc-12724-b = %q, want succeeded (input unchanged)", got)
		}
	})

	t.Run("move_prunes_old_owner_and_writes_new_owner", func(t *testing.T) {
		db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
		w := seedReplaceLiveWorld(t, ctx, db)
		seedReplaceLiveBaseline(t, ctx, db, w)

		// Key b moved from owner-b to owner-moved.
		moved := replaceLiveRemoteState(replaceLiveMoved, "b")
		if err := w.store.UpsertEvidenceFacts(ctx, w.reader.genID, []relationships.EvidenceFact{moved}); err != nil {
			t.Fatalf("UpsertEvidenceFacts(moved) error = %v", err)
		}
		if deleted := retractReplaceLive(t, ctx, w, replaceLiveRemoteState(replaceLiveOwnerA, "a"), moved); deleted != 1 {
			t.Fatalf("retracted evidence rows = %d, want 1", deleted)
		}
		mustResolveReplaceLive(t, ctx, db, w)
		assertReplaceLiveStrings(t, "resolved after move", replaceLiveResolvedTargets(t, ctx, db, w.reader.genID), []string{
			replaceLiveConfig + "|DEPLOYS_FROM", replaceLiveOwnerA + "|READS_CONFIG_FROM", replaceLiveMoved + "|READS_CONFIG_FROM",
		})
		assertReplaceLiveStrings(t, "intents after move", replaceLiveIntentKeys(t, ctx, db, w.reader.genID), []string{
			"repo:" + replaceLiveReader + "->" + replaceLiveConfig + "|DEPLOYS_FROM done",
			"repo:" + replaceLiveReader + "->" + replaceLiveOwnerA + "|READS_CONFIG_FROM done",
			"repo:" + replaceLiveReader + "->" + replaceLiveMoved + "|READS_CONFIG_FROM pending",
			"retract:repo:" + replaceLiveReader + " pending",
		})
		if got := workItemStatus(t, ctx, db, "duc-12724-b"); got != "pending" {
			t.Fatalf("old owner duc-12724-b = %q, want pending", got)
		}
	})

	t.Run("ambiguity_leaves_zero_remote_state_edges", func(t *testing.T) {
		db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
		w := seedReplaceLiveWorld(t, ctx, db)
		seedReplaceLiveBaseline(t, ctx, db, w)

		// A second owner claimed key a and key b: the backfill emits no
		// remote-state read for an ambiguous key, so it keeps none.
		if deleted := retractReplaceLive(t, ctx, w); deleted != 2 {
			t.Fatalf("retracted evidence rows = %d, want 2", deleted)
		}
		mustResolveReplaceLive(t, ctx, db, w)
		assertReplaceLiveStrings(t, "resolved after ambiguity", replaceLiveResolvedTargets(t, ctx, db, w.reader.genID),
			[]string{replaceLiveConfig + "|DEPLOYS_FROM"})
		assertReplaceLiveStrings(t, "candidates after ambiguity", replaceLiveStrings(t, ctx, db, `
SELECT target_entity_id FROM relationship_candidates WHERE generation_id = $1 AND relationship_type = $2 ORDER BY 1`,
			w.reader.genID, string(relationships.RelReadsConfigFrom)), nil)
		assertReplaceLiveStrings(t, "intents after ambiguity", replaceLiveIntentKeys(t, ctx, db, w.reader.genID), []string{
			"repo:" + replaceLiveReader + "->" + replaceLiveConfig + "|DEPLOYS_FROM done",
			"retract:repo:" + replaceLiveReader + " pending",
		})
	})

	// The reader's only edge is pruned, so no kept row names the reader. The
	// wake must still reach the reader's own items: they read the pruned row.
	// A later re-add of the same identity (same resolved_id, new content) must
	// reopen them again, because the prune's wake made them record a
	// fingerprint without the row (the append-only guard's ABA case).
	t.Run("prune_of_the_readers_only_edge_wakes_the_reader_and_a_readd_reopens_it", func(t *testing.T) {
		db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
		w := seedReplaceLiveWorld(t, ctx, db)
		if err := w.store.UpsertEvidenceFacts(ctx, w.reader.genID, []relationships.EvidenceFact{
			replaceLiveRemoteState(replaceLiveOwnerB, "b"),
		}); err != nil {
			t.Fatalf("UpsertEvidenceFacts() error = %v", err)
		}
		mustResolveReplaceLive(t, ctx, db, w)
		completeReplaceLiveIntents(t, ctx, db, w.reader.genID)
		succeedFingerprintGateItem(t, ctx, db, "duc-12724-r", w.reader, []string{replaceLiveReader}, w.at)

		if deleted := retractReplaceLive(t, ctx, w); deleted != 1 {
			t.Fatalf("retracted evidence rows = %d, want 1", deleted)
		}
		mustResolveReplaceLive(t, ctx, db, w)
		assertReplaceLiveStrings(t, "resolved after drop", replaceLiveResolvedTargets(t, ctx, db, w.reader.genID), nil)
		if got := workItemStatus(t, ctx, db, "duc-12724-r"); got != "pending" {
			t.Fatalf("reader duc-12724-r after prune = %q, want pending (it read the pruned row)", got)
		}

		succeedFingerprintGateItem(t, ctx, db, "duc-12724-r", w.reader, []string{replaceLiveReader}, w.at)
		readded := replaceLiveRemoteState(replaceLiveOwnerB, "b")
		readded.Confidence = 0.9
		readded.Rationale = "terraform_remote_state b re-added"
		if err := w.store.UpsertEvidenceFacts(ctx, w.reader.genID, []relationships.EvidenceFact{readded}); err != nil {
			t.Fatalf("UpsertEvidenceFacts(re-add) error = %v", err)
		}
		mustResolveReplaceLive(t, ctx, db, w)
		assertReplaceLiveStrings(t, "resolved after re-add", replaceLiveResolvedTargets(t, ctx, db, w.reader.genID),
			[]string{replaceLiveOwnerB + "|READS_CONFIG_FROM"})
		if got := workItemStatus(t, ctx, db, "duc-12724-r"); got != "pending" {
			t.Fatalf("reader duc-12724-r after re-add = %q, want pending (same resolved_id, new content)", got)
		}
	})

	t.Run("crash_between_replace_and_wake_still_wakes_on_retry", func(t *testing.T) {
		db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
		w := seedReplaceLiveWorld(t, ctx, db)
		seedReplaceLiveBaseline(t, ctx, db, w)

		retractReplaceLive(t, ctx, w, replaceLiveRemoteState(replaceLiveOwnerA, "a"))
		if err := resolveReplaceLive(t, ctx, db, w, crashingReplaceLiveWake{}); err == nil {
			t.Fatal("Resolve with crashing wake error = nil, want the injected crash")
		}
		if got := workItemStatus(t, ctx, db, "duc-12724-b"); got != "succeeded" {
			t.Fatalf("duc-12724-b after crash = %q, want succeeded (wake never ran)", got)
		}
		// The retry prunes nothing new; the durable pruned set still wakes owner-b.
		mustResolveReplaceLive(t, ctx, db, w)
		if got := workItemStatus(t, ctx, db, "duc-12724-b"); got != "pending" {
			t.Fatalf("duc-12724-b after retry = %q, want pending", got)
		}
	})
}

type crashingReplaceLiveWake struct{}

func (crashingReplaceLiveWake) ReopenDeployableUnitCorrelationsForRepos(context.Context, []string) (crossrepo.CompletionWakeResult, error) {
	return crossrepo.CompletionWakeResult{}, errors.New("injected crash before completion wake")
}
