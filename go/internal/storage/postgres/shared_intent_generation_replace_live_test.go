// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12724 and #13678 disposable PostgreSQL 18 proof of same-generation repo_dependency replace for terraform_remote_state (drop/move/ambiguity/empty/crash-retry), TERRAFORM_MODULE_SOURCE stale-row retraction, and orphaned superseded-generation cross-repo retraction (positive + negative controls + idempotent repeat); disposable database from ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN; about 25 s on local PostgreSQL 18 on 2026-12-31; enrolled in the live-postgres-readiness runner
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
	pgrel "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship"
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
	store                     *pgrel.RelationshipStore
	at                        time.Time
}

func seedReplaceLiveWorld(t *testing.T, ctx context.Context, db *sql.DB) replaceLiveWorld {
	t.Helper()
	w := replaceLiveWorld{
		reader:    fingerprintGateScope{scopeID: "git:12724-reader", genID: "gen-12724-r-1", repoID: replaceLiveReader},
		ownerB:    fingerprintGateScope{scopeID: "git:12724-owner-b", genID: "gen-12724-b-1", repoID: replaceLiveOwnerB},
		unrelated: fingerprintGateScope{scopeID: "git:12724-unrelated", genID: "gen-12724-u-1", repoID: "repo-12724-unrelated"},
		store:     pgrel.NewRelationshipStore(SQLDB{DB: db}),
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

	t.Run("retract_terraform_module_source_and_orphaned_superseded_13678", func(t *testing.T) {
		db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
		w := seedReplaceLiveWorld(t, ctx, db)

		// Part A: RetractTerraformModuleSourceEvidence removes only stale
		// TERRAFORM_MODULE_SOURCE USES_MODULE rows while preserving kept
		// module-source rows and unrelated evidence kinds.
		staleMod := relationships.EvidenceFact{
			EvidenceKind:     relationships.EvidenceKindTerraformModuleSource,
			RelationshipType: relationships.RelUsesModule,
			SourceRepoID:     replaceLiveReader,
			TargetRepoID:     replaceLiveOwnerA,
			Confidence:       0.98,
			Rationale:        "stale short-token module match",
			Details:          map[string]any{"source_ref": "../../modules/s3/bucket"},
		}
		keptMod := relationships.EvidenceFact{
			EvidenceKind:     relationships.EvidenceKindTerraformModuleSource,
			RelationshipType: relationships.RelUsesModule,
			SourceRepoID:     replaceLiveReader,
			TargetRepoID:     replaceLiveOwnerB,
			Confidence:       0.98,
			Rationale:        "explicit git module match",
			Details:          map[string]any{"source_ref": "git::https://github.com/org/owner-b.git"},
		}
		if err := w.store.UpsertEvidenceFacts(ctx, w.reader.genID, []relationships.EvidenceFact{
			staleMod, keptMod, replaceLiveUnrelatedFact(),
		}); err != nil {
			t.Fatalf("UpsertEvidenceFacts error = %v", err)
		}
		deleted, err := w.store.RetractTerraformModuleSourceEvidence(ctx, w.reader.genID, replaceLiveReader, []relationships.EvidenceFact{keptMod})
		if err != nil {
			t.Fatalf("RetractTerraformModuleSourceEvidence() error = %v", err)
		}
		if deleted != 1 {
			t.Fatalf("RetractTerraformModuleSourceEvidence deleted = %d, want 1", deleted)
		}
		// Repeat with same keep set is idempotent (0 deleted).
		if deleted2, err := w.store.RetractTerraformModuleSourceEvidence(ctx, w.reader.genID, replaceLiveReader, []relationships.EvidenceFact{keptMod}); err != nil || deleted2 != 0 {
			t.Fatalf("repeat RetractTerraformModuleSourceEvidence = (%d, %v), want (0, nil)", deleted2, err)
		}
		remaining, err := w.store.ListEvidenceFacts(ctx, w.reader.genID)
		if err != nil {
			t.Fatalf("ListEvidenceFacts error = %v", err)
		}
		if len(remaining) != 2 {
			t.Fatalf("remaining evidence count = %d, want 2 (kept module + unrelated)", len(remaining))
		}

		// Advance scope_generations + ingestion_scopes.active_generation_id
		// without activating relationship_generations (matches production when
		// source_local succeeds without enqueuing deployment_mapping).
		advanceOrphanScopeGeneration := func(sc, ag string) {
			if _, err := db.ExecContext(ctx, `
UPDATE scope_generations SET status = 'superseded', superseded_at = clock_timestamp()
WHERE scope_id = $1 AND status = 'active'`, sc); err != nil {
				t.Fatalf("supersede active scope generation of %s: %v", sc, err)
			}
			seedContainerImageIdentityAckGeneration(t, ctx, db, sc, ag)
			if _, err := db.ExecContext(ctx,
				`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, sc, ag); err != nil {
				t.Fatalf("point scope %s at generation %s: %v", sc, ag, err)
			}
		}

		// Part B: RetractOrphanedSupersededCrossRepoDependencies retracts a
		// superseded generation's orphaned repo_dependency acceptance when the
		// active generation completed source_local with no deployment_mapping
		// work item, while leaving scopes with deployment_mapping untouched.
		orphanScope := "git:13678-orphan"
		orphanRepo := "repo-13678-orphan"
		oldGen := "gen-13678-old"
		activeGen := "gen-13678-active"
		seedFingerprintGateScope(t, ctx, db, fingerprintGateScope{scopeID: orphanScope, genID: oldGen, repoID: orphanRepo})
		if _, err := db.ExecContext(ctx, `
INSERT INTO shared_projection_acceptance (scope_id, acceptance_unit_id, source_run_id, generation_id, accepted_at, updated_at)
VALUES ($1, $2, 'repo_dependency:' || $1, $3, $4, $4)`,
			orphanScope, orphanRepo, oldGen, w.at.Add(-time.Hour)); err != nil {
			t.Fatalf("seed orphan acceptance: %v", err)
		}
		advanceOrphanScopeGeneration(orphanScope, activeGen)
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, created_at, updated_at)
VALUES ('wi-13678-proj', $1, $2, 'projector', 'source_local', 'succeeded', $3, $3)`,
			orphanScope, activeGen, w.at); err != nil {
			t.Fatalf("seed orphan projector work item: %v", err)
		}

		// Recovery case: acceptance already advanced and retract:repo intent is
		// pending under active generation, but relationship_generations still
		// holds the old generation active (crash window between replace and
		// activate). Must activate without rewriting the intent.
		recoverScope := "git:13678-recover"
		recoverRepo := "repo-13678-recover"
		recoverOldGen := "gen-13678-rec-old"
		recoverActiveGen := "gen-13678-rec-active"
		seedFingerprintGateScope(t, ctx, db, fingerprintGateScope{scopeID: recoverScope, genID: recoverOldGen, repoID: recoverRepo})
		advanceOrphanScopeGeneration(recoverScope, recoverActiveGen)
		if _, err := db.ExecContext(ctx, `
INSERT INTO shared_projection_acceptance (scope_id, acceptance_unit_id, source_run_id, generation_id, accepted_at, updated_at)
VALUES ($1, $2, 'repo_dependency:' || $1, $3, $4, $4)`,
			recoverScope, recoverRepo, recoverActiveGen, w.at); err != nil {
			t.Fatalf("seed recover acceptance: %v", err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO shared_projection_intents (intent_id, projection_domain, partition_key, scope_id, acceptance_unit_id, repository_id, source_run_id, generation_id, partition_hash, payload, created_at)
VALUES ('int-13678-recover', 'repo_dependency', $1, $2, $3, $3, 'repo_dependency:' || $2, $4, '1', '{}'::jsonb, $5)`,
			"retract:repo:"+recoverRepo, recoverScope, recoverRepo, recoverActiveGen, w.at); err != nil {
			t.Fatalf("seed recover pending retract intent: %v", err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, created_at, updated_at)
VALUES ('wi-13678-rec-proj', $1, $2, 'projector', 'source_local', 'succeeded', $3, $3)`,
			recoverScope, recoverActiveGen, w.at); err != nil {
			t.Fatalf("seed recover projector work item: %v", err)
		}

		// Negative controls: scopes with (a) a deployment_mapping work item on
		// the active generation, (b) source_local still pending (ingesting), or
		// (c) an active-generation repo_dependency intent must stay untouched.
		seedNegativeOrphan := func(suffix string) (string, string, string, string) {
			sc := "git:13678-neg-" + suffix
			rp := "repo-13678-neg-" + suffix
			og := "gen-13678-neg-old-" + suffix
			ag := "gen-13678-neg-act-" + suffix
			seedFingerprintGateScope(t, ctx, db, fingerprintGateScope{scopeID: sc, genID: og, repoID: rp})
			if _, err := db.ExecContext(ctx, `
INSERT INTO shared_projection_acceptance (scope_id, acceptance_unit_id, source_run_id, generation_id, accepted_at, updated_at)
VALUES ($1, $2, 'repo_dependency:' || $1, $3, $4, $4)`, sc, rp, og, w.at.Add(-time.Hour)); err != nil {
				t.Fatalf("seed neg acceptance %s: %v", suffix, err)
			}
			advanceOrphanScopeGeneration(sc, ag)
			return sc, rp, og, ag
		}
		// (a) Has deployment_mapping on active generation.
		negDMScope, _, _, negDMAct := seedNegativeOrphan("dm")
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, created_at, updated_at)
VALUES ('wi-13678-neg-dm-p', $1, $2, 'projector', 'source_local', 'succeeded', $3, $3),
       ('wi-13678-neg-dm-r', $1, $2, 'reducer', 'deployment_mapping', 'succeeded', $3, $3)`,
			negDMScope, negDMAct, w.at); err != nil {
			t.Fatalf("seed neg dm items: %v", err)
		}
		// (b) source_local still pending (live ingesting).
		negIngestScope, _, _, negIngestAct := seedNegativeOrphan("ingest")
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, created_at, updated_at)
VALUES ('wi-13678-neg-ing-p', $1, $2, 'projector', 'source_local', 'pending', $3, $3)`,
			negIngestScope, negIngestAct, w.at); err != nil {
			t.Fatalf("seed neg ingest item: %v", err)
		}
		// (c) Active generation already has a repo_dependency intent.
		negIntentScope, negIntentRepo, _, negIntentAct := seedNegativeOrphan("intent")
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, created_at, updated_at)
VALUES ('wi-13678-neg-int-p', $1, $2, 'projector', 'source_local', 'succeeded', $3, $3)`,
			negIntentScope, negIntentAct, w.at); err != nil {
			t.Fatalf("seed neg intent proj: %v", err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO shared_projection_intents (intent_id, projection_domain, partition_key, scope_id, acceptance_unit_id, repository_id, source_run_id, generation_id, partition_hash, payload, created_at)
VALUES ('int-13678-neg', 'repo_dependency', $1, $2, $3, $3, 'repo_dependency:' || $2, $4, '1', '{}'::jsonb, $5)`,
			"retract:repo:"+negIntentRepo, negIntentScope, negIntentRepo, negIntentAct, w.at); err != nil {
			t.Fatalf("seed neg active intent: %v", err)
		}

		retracted, err := pgrel.RetractOrphanedSupersededCrossRepoDependencies(
			ctx, SQLDB{DB: db},
			[]string{orphanScope, recoverScope, negDMScope, negIngestScope, negIntentScope, w.reader.scopeID},
			nil, w.at,
		)
		if err != nil {
			t.Fatalf("RetractOrphanedSupersededCrossRepoDependencies() error = %v", err)
		}
		if retracted != 2 {
			t.Fatalf("retracted = %d, want 2 (orphanScope + recoverScope; negatives must stay untouched)", retracted)
		}
		var acceptedGen string
		if err := db.QueryRowContext(ctx, `
SELECT generation_id FROM shared_projection_acceptance
WHERE scope_id = $1 AND acceptance_unit_id = $2 AND source_run_id = 'repo_dependency:' || $1`,
			orphanScope, orphanRepo).Scan(&acceptedGen); err != nil {
			t.Fatalf("read advanced acceptance: %v", err)
		}
		if acceptedGen != activeGen {
			t.Fatalf("accepted generation = %q, want %q", acceptedGen, activeGen)
		}
		var retractCount int
		if err := db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM shared_projection_intents
WHERE scope_id = $1 AND generation_id = $2 AND partition_key = $3 AND completed_at IS NULL`,
			orphanScope, activeGen, "retract:repo:"+orphanRepo).Scan(&retractCount); err != nil {
			t.Fatalf("read retract intent: %v", err)
		}
		if retractCount != 1 {
			t.Fatalf("pending retract intent count = %d, want 1", retractCount)
		}
		// Both orphanScope and recoverScope must activate their active
		// generation in relationship_generations (and supersede the old one) so
		// GateOnActive admits repo_dependency_projection instead of parking as
		// a torn write.
		relStore := pgrel.NewRelationshipStore(SQLDB{DB: db})
		for _, tc := range []struct {
			name, scope, oldGen, activeGen string
		}{
			{"orphan", orphanScope, oldGen, activeGen},
			{"recover", recoverScope, recoverOldGen, recoverActiveGen},
		} {
			active, err := relStore.IsGenerationActive(ctx, tc.activeGen)
			if err != nil || !active {
				t.Fatalf("%s active generation %q IsGenerationActive = (%v, %v), want (true, nil)", tc.name, tc.activeGen, active, err)
			}
			oldActive, err := relStore.IsGenerationActive(ctx, tc.oldGen)
			if err != nil || oldActive {
				t.Fatalf("%s old generation %q IsGenerationActive = (%v, %v), want (false, nil)", tc.name, tc.oldGen, oldActive, err)
			}
		}
		// Second pass is an idempotent 0-row no-op for both scopes.
		if retracted2, err := pgrel.RetractOrphanedSupersededCrossRepoDependencies(ctx, SQLDB{DB: db}, []string{orphanScope, recoverScope}, nil, w.at); err != nil || retracted2 != 0 {
			t.Fatalf("repeat RetractOrphanedSupersededCrossRepoDependencies = (%d, %v), want (0, nil)", retracted2, err)
		}
		// Fenced activation proof: a stale call for oldGen after the scope
		// advanced to activeGen must return (false, nil) and MUST NOT supersede
		// activeGen; likewise a scope with a deployment_mapping item must not
		// activate through the orphan path.
		if activated, err := relStore.ActivateOrphanedRetractionGeneration(ctx, oldGen, orphanScope); err != nil || activated {
			t.Fatalf("ActivateOrphanedRetractionGeneration(stale oldGen) = (%v, %v), want (false, nil)", activated, err)
		}
		if stillActive, err := relStore.IsGenerationActive(ctx, activeGen); err != nil || !stillActive {
			t.Fatalf("activeGen after stale ActivateOrphanedRetractionGeneration = (%v, %v), want (true, nil)", stillActive, err)
		}
		if activatedDM, err := relStore.ActivateOrphanedRetractionGeneration(ctx, negDMAct, negDMScope); err != nil || activatedDM {
			t.Fatalf("ActivateOrphanedRetractionGeneration(scope with deployment_mapping) = (%v, %v), want (false, nil)", activatedDM, err)
		}
	})
}

type crashingReplaceLiveWake struct{}

func (crashingReplaceLiveWake) ReopenDeployableUnitCorrelationsForRepos(context.Context, []string) (crossrepo.CompletionWakeResult, error) {
	return crossrepo.CompletionWakeResult{}, errors.New("injected crash before completion wake")
}
