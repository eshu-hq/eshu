// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import (
	"context"
	"slices"
	"testing"
	"time"

	sharedintent "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	crossrepo "github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

type noopRetractionIntentWriter struct{ store *RelationshipStore }

func (noopRetractionIntentWriter) UpsertIntents(context.Context, []sharedintent.Row) error {
	return nil
}

type retractionTestEvidenceLoader struct {
	facts []relationships.EvidenceFact
}

func (l retractionTestEvidenceLoader) ListEvidenceFacts(context.Context, string) ([]relationships.EvidenceFact, error) {
	return l.facts, nil
}

func TestCompletionWakePriorActiveAndRetractedReposLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run #11942 completion wake retraction proof")
	}
	ctx := context.Background()

	t.Run("empty_evidence_retraction_wakes_prior_target_repo", func(t *testing.T) {
		db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
		w := seedFingerprintGateWorld(t, ctx, db)
		store := completionWakeStore(db)

		// Verify target item duc-a starts succeeded against gen-b-1 (repo-b -> repo-a).
		if got := workItemStatus(t, ctx, db, "duc-a"); got != "succeeded" {
			t.Fatalf("initial duc-a status = %q, want succeeded", got)
		}

		// Advance scope B to gen-b-2 which has zero cross-repo evidence (full retraction).
		advanceFingerprintGateScopeGeneration(t, ctx, db, w.b.scopeID, "gen-b-2")
		handler := crossrepo.CrossRepoRelationshipHandler{
			EvidenceLoader:  retractionTestEvidenceLoader{facts: nil},
			IntentWriter:    noopRetractionIntentWriter{store: store},
			Persister:       store,
			CorrelationWake: store,
		}
		if _, err := handler.Resolve(ctx, w.b.scopeID, "gen-b-2"); err != nil {
			t.Fatalf("Resolve(gen-b-2 empty retraction) error = %v", err)
		}

		// Prior resolved repos must list repo-a and repo-b even after gen-b-1 became superseded.
		priorRepos, err := store.ListPriorActiveResolvedReposForScope(ctx, w.b.scopeID, "gen-b-2")
		if err != nil {
			t.Fatalf("ListPriorActiveResolvedReposForScope() error = %v", err)
		}
		wantPrior := []string{"repo-a", "repo-b"}
		if !slices.Equal(priorRepos, wantPrior) {
			t.Fatalf("priorRepos = %v, want %v", priorRepos, wantPrior)
		}

		// Post-activation completion wake must have reopened target repo consumer duc-a.
		if got := workItemStatus(t, ctx, db, "duc-a"); got != "pending" {
			t.Fatalf("duc-a status after retraction wake = %q, want pending", got)
		}
		// Unrelated repo-c must remain untouched.
		if got := workItemStatus(t, ctx, db, "duc-c"); got != "succeeded" {
			t.Fatalf("duc-c status after scope B retraction = %q, want succeeded", got)
		}
	})

	t.Run("partial_replacement_wakes_dropped_target_repo", func(t *testing.T) {
		db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
		w := seedFingerprintGateWorld(t, ctx, db)
		store := completionWakeStore(db)
		// Add an unrelated fourth repo d whose consumer stays untouched.
		unrelated := fingerprintGateScope{scopeID: "git:8283-d", genID: "gen-d-1", repoID: "repo-d"}
		seedFingerprintGateScope(t, ctx, db, unrelated)
		succeedFingerprintGateItem(t, ctx, db, "duc-d", unrelated, []string{"repo-d"}, w.at)

		// Add repo-b -> repo-c under gen-b-1 and re-succeed duc-c so duc-c recorded
		// its fingerprint including repo-b -> repo-c.
		upsertFingerprintGateDeploysFrom(t, ctx, db, w.b.genID, "repo-b", "repo-c")
		succeedFingerprintGateItem(t, ctx, db, "duc-c", w.c, []string{"repo-c"}, w.at.Add(time.Minute))

		// Now gen-b-2 keeps ONLY repo-b -> repo-a and drops repo-b -> repo-c.
		advanceFingerprintGateScopeGeneration(t, ctx, db, w.b.scopeID, "gen-b-2")
		handler := crossrepo.CrossRepoRelationshipHandler{
			EvidenceLoader: retractionTestEvidenceLoader{
				facts: []relationships.EvidenceFact{{
					EvidenceKind:     relationships.EvidenceKindTerraformConfigPath,
					RelationshipType: relationships.RelDeploysFrom,
					SourceRepoID:     "repo-b",
					TargetRepoID:     "repo-a",
					Confidence:       0.95,
					Rationale:        "kept edge",
				}},
			},
			IntentWriter:    noopRetractionIntentWriter{store: store},
			Persister:       store,
			CorrelationWake: store,
		}
		if _, err := handler.Resolve(ctx, w.b.scopeID, "gen-b-2"); err != nil {
			t.Fatalf("Resolve(gen-b-2 partial replacement) error = %v", err)
		}

		// Dropped target duc-c's resolved input changed, so it must reopen to pending.
		if got := workItemStatus(t, ctx, db, "duc-c"); got != "pending" {
			t.Fatalf("duc-c (dropped target) status = %q, want pending", got)
		}
		// Unrelated consumer duc-d must remain succeeded.
		if got := workItemStatus(t, ctx, db, "duc-d"); got != "succeeded" {
			t.Fatalf("duc-d (unrelated) status = %q, want succeeded", got)
		}
	})
}

// ReplaceRepoDependencyGenerationIntents persists the replace's candidates
// and resolved rows through the real store, as the production writer does
// inside its transaction, and forwards its rows to UpsertIntents; this double
// does not model same-generation pruning.
func (w noopRetractionIntentWriter) ReplaceRepoDependencyGenerationIntents(
	ctx context.Context,
	req crossrepo.RepoDependencyGenerationReplace,
) (crossrepo.RepoDependencyGenerationReplaceResult, error) {
	resolved, err := persistReplaceResolutionLive(ctx, w.store, req)
	if err != nil {
		return crossrepo.RepoDependencyGenerationReplaceResult{}, err
	}
	result := crossrepo.RepoDependencyGenerationReplaceResult{Resolved: resolved}
	rows := append(append([]sharedintent.Row(nil), req.RetractRows...), req.Rows...)
	if len(rows) == 0 {
		return result, nil
	}
	return result, w.UpsertIntents(ctx, rows)
}
