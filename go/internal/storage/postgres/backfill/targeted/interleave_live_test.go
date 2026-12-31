// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #7584 disposable PostgreSQL 18 differential of the partition-scoped pass against the whole pass under a generation advance before the evidence commit and before the phase, successor activation, a failed sibling batch and its retry, promotion of an unprocessed source, and the catalog-change refusal; enrolled in the live-postgres-readiness runner; local run passed in 11.84s of test time on the pinned postgres:18 image (2 CPUs, 1 GiB) on 2026-10-05; wall time is logged, not gated
//eshu:readiness:env ESHU_TARGETED_MAINTENANCE_PROOF_DISPOSABLE ESHU_TARGETED_MAINTENANCE_PROOF_DSN

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
)

// TestTargetedMaintenanceInterleavingsMatchWholePass extends the #7584
// write-side differential to the fixtures where state moves under the pass or a
// write fails: each acts at the same semantic point in both arms through a
// hookBeginner, so the arms stay comparable.
func TestTargetedMaintenanceInterleavingsMatchWholePass(t *testing.T) {
	t.Run("generation_advances_between_read_and_evidence_commit", func(t *testing.T) {
		p := newTargetedDiffPair(t)
		seedTargetedCorpus(p)
		p.Prepass()
		p.QuietGeneration("git:tgt", "tgt-2", "repo-tgt", "payments-service", "orders-api")
		outcome := runTargetedDiff(p, "generation_advances_between_read_and_evidence_commit", targetedDiffCase{
			owed:     owedPartitions("git:tgt", "tgt-2"),
			compared: partitionSet("git:tgt", "tgt-2"),
			// tgt-3 activates before the first batch: the batch guard skips
			// tgt, so no evidence and no phase; tgt-2's relationship and
			// correlation items are all below the replay floor in both
			// arms (#7637 extended the floor to the relationship
			// listings), so nothing reopens.
			outcomes: map[string]pgingestion.TargetedMaintenanceOutcomeKind{"git:tgt/tgt-2": pgingestion.TargetedMaintenanceRetry},
			hooks: func(_ string, database *sql.DB) *hookBeginner {
				return &hookBeginner{OnBegin: func(n int) error {
					if n == 1 {
						return activateSuccessor(database, "tgt-3")
					}
					return nil
				}}
			},
		})
		assertNoBackwardPhase(t, outcome, "git:tgt", "tgt-2", "tgt-3")
	})

	t.Run("generation_advances_between_evidence_commit_and_phase", func(t *testing.T) {
		p := newTargetedDiffPair(t)
		seedTargetedCorpus(p)
		p.Prepass()
		p.QuietGeneration("git:tgt", "tgt-2", "repo-tgt", "payments-service", "orders-api")
		outcome := runTargetedDiff(p, "generation_advances_between_evidence_commit_and_phase", targetedDiffCase{
			owed:        owedPartitions("git:tgt", "tgt-2"),
			compared:    partitionSet("git:tgt", "tgt-2"),
			newEvidence: []string{"repo-tgt->repo-dep"},
			// tgt-2 is superseded mid-pass: its relationship items stay
			// succeeded under the #7637 replay floor, so nothing reopens.
			outcomes: map[string]pgingestion.TargetedMaintenanceOutcomeKind{"git:tgt/tgt-2": pgingestion.TargetedMaintenanceRetry},
			hooks: func(_ string, database *sql.DB) *hookBeginner {
				fired := false
				return &hookBeginner{OnQuery: func(query string, args []any) error {
					if fired || query != backfill.ActiveScopeGenerationStateQuery || len(args) == 0 || args[0] != "git:tgt" {
						return nil
					}
					fired = true
					return activateSuccessor(database, "tgt-3")
				}}
			},
		})
		assertNoBackwardPhase(t, outcome, "git:tgt", "tgt-2", "tgt-3")
	})

	t.Run("successor_activation", func(t *testing.T) {
		p := newTargetedDiffPair(t)
		seedTargetedCorpus(p)
		p.Prepass()
		p.QuietGeneration("git:tgt", "tgt-2", "repo-tgt", "payments-service", "orders-api")
		p.Exec(`UPDATE scope_generations SET ingested_at = ingested_at - interval '30 minutes' WHERE generation_id = 'tgt-2'`)
		p.QuietGeneration("git:tgt", "tgt-3", "repo-tgt", "payments-service", "orders-api")
		// The obligation for the superseded tgt-2 must do nothing at all.
		outcome := runTargetedDiff(p, "successor_activation_superseded_owed", targetedDiffCase{
			owed:     owedPartitions("git:tgt", "tgt-2"),
			compared: map[backfill.ScopeGenerationPartition]struct{}{},
			outcomes: map[string]pgingestion.TargetedMaintenanceOutcomeKind{"git:tgt/tgt-2": pgingestion.TargetedMaintenanceNotActive},
		})
		if _, ok := outcome.whole[phaseKey("git:tgt", "tgt-3")]; !ok {
			t.Fatal("whole arm did not publish the successor tgt-3")
		}
	})

	t.Run("successor_activation_owed", func(t *testing.T) {
		p := newTargetedDiffPair(t)
		seedTargetedCorpus(p)
		p.Prepass()
		p.QuietGeneration("git:tgt", "tgt-2", "repo-tgt", "payments-service", "orders-api")
		p.Exec(`UPDATE scope_generations SET ingested_at = ingested_at - interval '30 minutes' WHERE generation_id = 'tgt-2'`)
		p.QuietGeneration("git:tgt", "tgt-3", "repo-tgt", "payments-service", "orders-api")
		runTargetedDiff(p, "successor_activation_owed", targetedDiffCase{
			owed:        owedPartitions("git:tgt", "tgt-3"),
			compared:    partitionSet("git:tgt", "tgt-3"),
			newEvidence: []string{"repo-tgt->repo-dep"},
			published:   partitionSet("git:tgt", "tgt-3"),
			reopened:    workIDs("tgt-3"),
		})
	})

	t.Run("failed_sibling_batch_then_retry", func(t *testing.T) {
		p := newTargetedDiffPair(t)
		seedTargetedCorpus(p)
		p.GitRepo("git:mono", "mono-1", "repo-m1", "mono-alpha")
		p.Repo("git:mono", "mono-1", "repo-m2", "mono-beta")
		p.WorkItems("git:mono", "mono-1")
		p.Prepass()
		seedTargetedMonoGeneration(p)
		// repo-m2's batch fails after repo-m1's batch committed: no phase may
		// be published for the shared partition and nothing is reopened.
		runTargetedDiff(p, "failed_sibling_batch", targetedDiffCase{
			owed:        owedPartitions("git:mono", "mono-2"),
			compared:    partitionSet("git:mono", "mono-2"),
			newEvidence: []string{"repo-m1->repo-dep"},
			batchSize:   1,
			wantErr:     true,
			outcomes:    map[string]pgingestion.TargetedMaintenanceOutcomeKind{"git:mono/mono-2": pgingestion.TargetedMaintenanceRetry},
			hooks: func(_ string, _ *sql.DB) *hookBeginner {
				return &hookBeginner{OnExec: func(query string, args []any) error {
					if strings.HasPrefix(strings.TrimSpace(query), "INSERT INTO relationship_evidence_facts") &&
						argsContain(args, "repo-m2") {
						return errors.New("injected sibling batch failure")
					}
					return nil
				}}
			},
		})
		// The retry is a clean pass: the phase lands only now, after both
		// sibling evidence commits.
		runTargetedDiff(p, "failed_sibling_batch_retry", targetedDiffCase{
			owed:        owedPartitions("git:mono", "mono-2"),
			compared:    partitionSet("git:mono", "mono-2"),
			newEvidence: []string{"repo-m2->repo-dep"},
			published:   partitionSet("git:mono", "mono-2"),
			reopened:    workIDs("mono-2"),
			batchSize:   1,
		})
	})

	t.Run("unprocessed_inbound_source_is_promoted", func(t *testing.T) {
		p := newTargetedDiffPair(t)
		seedTargetedCorpus(p)
		p.GitRepo("git:in", "in-1", "repo-in", "billing-ui")
		p.TerraformRef("in-1-ref", "git:in", "in-1", "repo-in", "in.tf", "payments-service")
		p.WorkItems("git:in", "in-1")
		p.Prepass()
		p.QuietGeneration("git:in", "in-2", "repo-in", "billing-ui", "payments-service")
		p.QuietGeneration("git:tgt", "tgt-2", "repo-tgt", "payments-service", "orders-api")
		outcome := runTargetedDiff(p, "unprocessed_inbound_source_is_promoted", targetedDiffCase{
			owed:        owedPartitions("git:tgt", "tgt-2"),
			compared:    partitionSet("git:tgt", "tgt-2", "git:in", "in-2"),
			newEvidence: []string{"repo-in->repo-tgt", "repo-tgt->repo-dep"},
			published:   partitionSet("git:tgt", "tgt-2", "git:in", "in-2"),
			reopened:    concatIDs(workIDs("tgt-2"), workIDs("in-2")),
		})
		if want := owedPartitions("git:in", "in-2"); !reflect.DeepEqual(outcome.result.Promoted, want) {
			t.Fatalf("promoted = %v, want %v", outcome.result.Promoted, want)
		}
	})

	t.Run("catalog_change_onboards_new_partition_and_preserves_stale_siblings", func(t *testing.T) {
		p := newTargetedDiffPair(t)
		seedTargetedCorpus(p)
		p.Prepass()
		var oldDepFP string
		if err := p.Targeted.QueryRowContext(p.Ctx, `SELECT catalog_fingerprint FROM deferred_backfill_partition_memo WHERE scope_id = 'git:dep' AND generation_id = 'dep-1'`).Scan(&oldDepFP); err != nil {
			t.Fatalf("read pre-onboarding dep memo: %v", err)
		}
		p.GitRepo("git:new", "new-1", "repo-new", "inventory-svc")
		p.TerraformRef("new-1-ref", "git:new", "new-1", "repo-new", "main.tf", "orders-api")
		p.WorkItems("git:new", "new-1")
		store := targetedDiffStore(p.Targeted, targetedDiffArmsAt)
		result, err := store.RunDeferredRelationshipMaintenanceForPartitions(p.Ctx, nil, nil, owedPartitions("git:new", "new-1"))
		if err != nil {
			t.Fatalf("partition-scoped pass after onboarding error = %v, want nil (Option 2A)", err)
		}
		if want := []pgingestion.TargetedMaintenanceOutcome{{Partition: pgingestion.OwedPartition{ScopeID: "git:new", GenerationID: "new-1"}, Kind: pgingestion.TargetedMaintenancePublished}}; !reflect.DeepEqual(result.Outcomes, want) {
			t.Fatalf("onboarding outcomes = %v, want %v", result.Outcomes, want)
		}
		var newFP, depFP string
		if err := p.Targeted.QueryRowContext(p.Ctx, `SELECT catalog_fingerprint FROM deferred_backfill_partition_memo WHERE scope_id = 'git:new' AND generation_id = 'new-1'`).Scan(&newFP); err != nil {
			t.Fatalf("read onboarded memo: %v", err)
		}
		if err := p.Targeted.QueryRowContext(p.Ctx, `SELECT catalog_fingerprint FROM deferred_backfill_partition_memo WHERE scope_id = 'git:dep' AND generation_id = 'dep-1'`).Scan(&depFP); err != nil {
			t.Fatalf("read untouched dep memo: %v", err)
		}
		if depFP != oldDepFP || newFP == oldDepFP {
			t.Fatalf("depFP=%q oldDepFP=%q newFP=%q, want dep memo untouched and new memo updated", depFP, oldDepFP, newFP)
		}
	})
}

// activateSuccessor commits a successor generation of git:tgt directly on
// database, as an ingestion commit racing the pass would.
func activateSuccessor(database *sql.DB, generationID string) error {
	at := targetedDiffBase.Add(100 * time.Minute)
	statements := []struct {
		query string
		args  []any
	}{
		{`UPDATE scope_generations SET status = 'superseded', superseded_at = $1 WHERE scope_id = 'git:tgt' AND status = 'active'`, []any{at}},
		{`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
VALUES ($1, 'git:tgt', 'poll', $2, $2, 'active', $2)`, []any{generationID, at}},
		{
			`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, 'git:tgt', $2, 'repository', fact_domain_family('repository'), $1, 'git', $1, $3, $3, '{"repo_id":"repo-tgt","name":"payments-service"}'::jsonb)`,
			[]any{"repo-" + generationID + "-repo-tgt", generationID, targetedDiffBase},
		},
		{`UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = 'git:tgt'`, []any{generationID}},
	}
	for _, statement := range statements {
		if _, err := database.Exec(statement.query, statement.args...); err != nil {
			return fmt.Errorf("activate successor %s: %w", generationID, err)
		}
	}
	return nil
}

// assertNoBackwardPhase fails when either arm holds a backward_evidence phase
// for any of the given generations of scopeID.
func assertNoBackwardPhase(t *testing.T, outcome targetedDiffOutcome, scopeID string, generationIDs ...string) {
	t.Helper()
	for _, generationID := range generationIDs {
		for arm, state := range map[string]targetedDiffState{"whole": outcome.whole, "targeted": outcome.targeted} {
			if _, ok := state[phaseKey(scopeID, generationID)]; ok {
				t.Fatalf("%s arm published a phase for superseded or skipped generation %s", arm, generationID)
			}
		}
	}
}

// argsContain reports whether any argument equals value.
func argsContain(args []any, value string) bool {
	for _, arg := range args {
		if text, ok := arg.(string); ok && text == value {
			return true
		}
	}
	return false
}
