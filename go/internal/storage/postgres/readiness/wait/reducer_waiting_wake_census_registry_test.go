// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package wait_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// waitingWakeCensusRegistry is the complete #11228/#11250 census of every
// waiting-wake call site across all seven reducerqueue.WaitingWakeKind values. Every in-tx
// provider site re-wakes after its commit; every other site states why the
// park/provider window cannot occur there. A new site, or a site moved onto an
// open transaction, fails TestWaitingWakeCensus.
var waitingWakeCensusRegistry = map[string]wakeCensusEntry{
	// --- generation_active & producer_domain_terminal (#11228) ---
	"queue/projector/ack.go:Ack": {class: wakeCensusInTxRewoken, rewake: "wakeAckWaitsAfterCommit"},
	"queue/projector/generation_wake.go:wakeAckWaitsAfterCommitWithin": {
		class:  wakeCensusPostCommit,
		reason: "the Ack's post-commit re-wake itself: it runs on q.database after tx.Commit returned nil",
	},
	"queue/projector/queue.go:Fail": {
		class: wakeCensusPostCommit,
		reason: "the terminal Fail marks the generation failed inside projectorqueue.FailProjectorWorkQuery, one autocommit " +
			"statement on q.database; the wake starts after that statement returned, so a park re-check that " +
			"starts later sees the failed generation and a wait row committed earlier is visible to the wake",
	},
	"queue/projector/scan.go:claimOnce": {
		class: wakeCensusPostCommit,
		reason: "the claim sweep supersedes generations inside projectorqueue.ClaimProjectorWorkQuery, one autocommit statement " +
			"on q.database; the claimed probe starts after rows.Close, and the empty probe after rows.Next " +
			"returned false, which in pgx v5 closes the result through ReadyForQuery, sent only after the " +
			"server committed the implicit transaction",
	},
	"queue/projector/scan.go:SupersedeRunningWork": {
		class: wakeCensusPostCommit,
		reason: "the heartbeat supersede turns the generation terminal inside projectorqueue.SupersedeRunningProjectorWorkQuery, " +
			"one autocommit statement on q.database; the wake starts after rows.Close completed it",
	},
	"queue/reducer/queue.go:Ack": {
		class: wakeCensusPostCommit,
		reason: "the reducer Ack is one autocommit statement on q.database; the producer-terminal wake starts " +
			"after it returned",
	},
	"queue/reducer/batch.go:AckBatch": {
		class: wakeCensusPostCommit,
		reason: "the batch Ack statements are autocommit on q.database; the producer-terminal wake starts after " +
			"the last one returned",
	},

	// --- winners_watermark (#11250) ---
	"supply/winners/keyed.go:ResweepWinnersKeyed": {
		class:  wakeCensusInTxRewoken,
		rewake: "wakeWinnersWaitsAfterCommit",
	},
	"supply/winners/keyed_sharded.go:ResweepWinnersKeyedShard": {
		class:  wakeCensusInTxRewoken,
		rewake: "wakeWinnersWaitsAfterCommit",
	},
	"supply/winners/canonical_rebuild.go:resweepFull": {
		class:  wakeCensusInTxRewoken,
		rewake: "wakeWinnersWaitsAfterCommit",
	},
	"supply/winners/keyed.go:wakeWinnersWaitsAfterCommitWithin": {
		class:  wakeCensusPostCommit,
		reason: "the winners post-commit re-wake itself: runs on s.DB pool after tx.Commit returned nil",
	},
	"supply/winners/full_sweep_driver.go:wakeWinnersFullSweepAfterCommit": {
		class: wakeCensusPostCommitHelper,
		reason: "called by finishWinnersFullSweepStep after its final stamp transaction committed; " +
			"opens its own short transaction solely to pin SET LOCAL lock_timeout",
	},

	// --- relationship_generation_active (coarse + narrowed, #11250) ---
	"relationship_store_resolved.go:activateWithConsumerWake": {
		class:  wakeCensusInTxRewoken,
		rewake: "wakeRelationshipActivationWaitsAfterCommit",
	},
	"relationship_store_resolved.go:wakeRelationshipActivationWaitsAfterCommitWithin": {
		class:  wakeCensusPostCommit,
		reason: "the relationship-activation post-commit re-wake itself: runs on s.database pool after tx.Commit returned nil",
	},

	// --- phase_committed (coarse + exact, #11104/#11250) ---
	"graph_projection_phase_state.go:Upsert": {
		class: wakeCensusCallerOwnedTx,
		reason: "runs on s.database: pool-backed callers commit upsertGraphProjectionPhaseStateBatch before the " +
			"wake statements run; the sole tx-backed caller (ingestion_backfill_seam.go -> backfill/fanin.go) " +
			"re-wakes both coarse and exact waits via reducerqueue.WakePhaseWaitsAfterCommit after tx.Commit " +
			"(enforced by TestWaitingWakeCallerOwnedTxPhaseStoreAudit)",
	},
	"queue/reducer/phase_exact.go:wakeExactPhaseWaitsAfterCommitWithin": {
		class:  wakeCensusPostCommit,
		reason: "the exact-phase post-commit re-wake itself: runs on the pool after tx.Commit returned nil",
	},
	"queue/reducer/phase_exact.go:wakeCoarsePhaseWaitsAfterCommitWithin": {
		class:  wakeCensusPostCommit,
		reason: "the coarse phase post-commit re-wake itself: runs on the pool after tx.Commit returned nil",
	},

	// --- Forwarders (each is in waitingWakeHelpers, so every caller is censused above) ---
	"queue/reducer/store.go:WakeGenerationActiveWaits":                             {class: wakeCensusForwarder},
	"queue/reducer/generation_wake.go:WakeTerminalGenerationActiveWaits":           {class: wakeCensusForwarder},
	"queue/reducer/generation_wake.go:WakeTerminalGenerationActiveWaitsBestEffort": {class: wakeCensusForwarder},
	"queue/reducer/generation_wake.go:WakeGenerationActiveWaitsBestEffort":         {class: wakeCensusForwarder},
	"queue/reducer/generation_wake.go:WakeAckActivationWaits":                      {class: wakeCensusForwarder},
	"queue/reducer/producer_terminal.go:WakeProducerTerminalAfterAck":              {class: wakeCensusForwarder},
	"queue/reducer/producer_terminal.go:wakeProducerTerminalAfterAckWithPlan":      {class: wakeCensusForwarder},
	"supply/winners/keyed_apply.go:wakeWinnersWaits":                               {class: wakeCensusForwarder},
	"relationship_store_resolved.go:lockAndWake":                                   {class: wakeCensusForwarder},
	"queue/reducer/phase_exact.go:WakeExactPhaseWaits":                             {class: wakeCensusForwarder},

	// --- Non-provider sites (parker re-check & slow audit) ---
	"queue/reducer/narrow.go:RecheckParkedWaitingKey": {
		class: wakeCensusParker,
		reason: "the parker reopens its own key on the pool after the park transaction committed and its " +
			"post-commit re-check saw the provider: the re-check is the parker's read half, not a provider wake",
	},
	"queue/reducer/audit.go:AuditWaitingItems": {
		class:  wakeCensusAudit,
		reason: "the slow audit reads committed provider state on the pool and is itself the fallback",
	},
}

// TestWaitingWakeCensus fails when any waiting-wake site (across all seven
// reducerqueue.WaitingWakeKind values) is added, moved onto an open transaction, or loses
// its post-commit re-wake without a registered reason (#11228, #11250).
func TestWaitingWakeCensus(t *testing.T) {
	t.Parallel()
	// The census scans the postgres root package and its queue/supply leaves;
	// from this readiness/wait package the root is two directories up, so
	// strip that prefix back off the parsed keys to keep the registry keys
	// (paths relative to the postgres root) unchanged.
	pgRoot := filepath.Join("..", "..")
	raw := wakeCensusParseSources(t, pgRoot, filepath.Join(pgRoot, "queue", "projector"), filepath.Join(pgRoot, "queue", "reducer"), filepath.Join(pgRoot, "supply", "winners"))
	files := make(map[string]*ast.File, len(raw))
	for path, file := range raw {
		files[strings.TrimPrefix(path, "../../")] = file
	}
	for _, violation := range auditWakeCensus(files, waitingWakeCensusRegistry) {
		t.Error(violation)
	}
}

// TestWaitingWakeCallerOwnedTxPhaseStoreAudit enforces the caller-owned-tx
// contract for postgres.GraphProjectionPhaseStateStore (#11250):
//  1. ingestion_backfill_seam.go is the sole non-test caller of
//     postgres.NewTxGraphProjectionPhaseStateStore across go/;
//  2. ingestion_backfill_seam.go wires reducerqueue.WakePhaseWaitsAfterCommit to
//     reducerqueue.WakePhaseWaitsAfterCommit (covering both coarse and exact phase waits);
//  3. backfill/fanin.go:publishDeferredBackfillPartition invokes
//     reducerqueue.WakePhaseWaitsAfterCommit after tx.Commit().
func TestWaitingWakeCallerOwnedTxPhaseStoreAudit(t *testing.T) {
	t.Parallel()
	goRoot := filepath.Join("..", "..", "..", "..", "..")
	var txCallers []string
	err := filepath.WalkDir(goRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		body, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if !strings.Contains(string(body), "NewTxGraphProjectionPhaseStateStore(") {
			return nil
		}
		rel, relErr := filepath.Rel(goRoot, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		if rel == "internal/storage/postgres/graph_projection_phase_state.go" {
			return nil
		}
		txCallers = append(txCallers, rel)
		return nil
	})
	if err != nil {
		t.Fatalf("walk go/: %v", err)
	}
	wantCaller := "internal/storage/postgres/ingestion_backfill_seam.go"
	if len(txCallers) != 1 || txCallers[0] != wantCaller {
		t.Fatalf("NewTxGraphProjectionPhaseStateStore callers = %q, want only [%s]; register any new tx-backed phase publisher with a post-commit coarse+exact re-wake (#11250)",
			txCallers, wantCaller)
	}
	seamBody, err := os.ReadFile(filepath.Join("..", "..", "ingestion_backfill_seam.go"))
	if err != nil {
		t.Fatalf("read ingestion_backfill_seam.go: %v", err)
	}
	if !strings.Contains(string(seamBody), "reducerqueue.WakePhaseWaitsAfterCommit(ctx, s.database, s.Instruments, rows)") {
		t.Fatal("ingestion_backfill_seam.go must wire reducerqueue.WakePhaseWaitsAfterCommit to reducerqueue.WakePhaseWaitsAfterCommit (coarse + exact, #11250)")
	}
	faninFile, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "..", "backfill", "fanin.go"), nil, 0)
	if err != nil {
		t.Fatalf("parse backfill/fanin.go: %v", err)
	}
	foundFanin := false
	for _, decl := range faninFile.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "publishDeferredBackfillPartition" {
			continue
		}
		foundFanin = true
		if !callsAfterCommit(fn, "WakePhaseWaitsAfterCommit") {
			t.Fatal("backfill/fanin.go:publishDeferredBackfillPartition must call WakePhaseWaitsAfterCommit after Commit (#11250)")
		}
	}
	if !foundFanin {
		t.Fatal("backfill/fanin.go:publishDeferredBackfillPartition not found")
	}
}

// wakeCensusSeededSource is a fixture package planting unguarded in-tx wake
// sites across generation_active, relationship_generation_active (coarse and
// narrowed), phase_committed, winners_watermark, and an unsafe
// post_commit_helper caller (#11228, #11250).
const wakeCensusSeededSource = `package postgres

func (q projectorqueue.ProjectorQueue) SeededActivate(ctx context.Context) error {
	tx, err := q.beginner.Begin(ctx)
	if err != nil {
		return err
	}
	if err := reducerqueue.WakeGenerationActiveWaits(ctx, tx, nil, "in_tx", "scope", "gen", now); err != nil {
		return err
	}
	return tx.Commit()
}

func (q projectorqueue.ProjectorQueue) SeededRewoken(ctx context.Context) error {
	tx, err := q.beginner.Begin(ctx)
	if err != nil {
		return err
	}
	if err := reducerqueue.WakeGenerationActiveWaits(ctx, tx, nil, "in_tx", "scope", "gen", now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	q.seededRewake(ctx)
	return nil
}

func (q projectorqueue.ProjectorQueue) SeededPoolBeforeCommit(ctx context.Context) error {
	tx, err := q.beginner.Begin(ctx)
	if err != nil {
		return err
	}
	reducerqueue.WakeGenerationActiveWaitsBestEffort(ctx, q.database, nil, "op", "scope", "gen", now)
	return tx.Commit()
}

func (q projectorqueue.ProjectorQueue) SeededPhase(ctx context.Context, tx db.Transaction) error {
	_, _, err := reducerqueue.WakeWaitingByKey(ctx, tx, nil, "in_tx", reducerqueue.WaitingKindPhaseCommitted, "{}", now)
	return err
}

func (s *postgres.RelationshipStore) SeededRelationship(ctx context.Context) error {
	tx, err := s.beginner.Begin(ctx)
	if err != nil {
		return err
	}
	if err := reducerqueue.WakeNarrowedCorpusWaitsForScope(ctx, tx, nil, "in_tx", "scope", now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s SupplyChainImpactWinnersStore) SeededWinners(ctx context.Context) error {
	tx, err := s.beginner.Begin(ctx)
	if err != nil {
		return err
	}
	if _, err := reducerqueue.WakeWinnersWatermark(ctx, tx, nil, "in_tx", now, now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s SupplyChainImpactWinnersStore) SeededHelper(ctx context.Context) error {
	tx, err := s.beginner.Begin(ctx)
	if err != nil {
		return err
	}
	_, _ = reducerqueue.WakeWinnersWatermark(ctx, tx, nil, "in_tx", now, now)
	return tx.Commit()
}

func (s SupplyChainImpactWinnersStore) SeededBadHelperCaller(ctx context.Context) error {
	tx, err := s.beginner.Begin(ctx)
	if err != nil {
		return err
	}
	_ = s.SeededHelper(ctx)
	return tx.Commit()
}
`

// TestWaitingWakeCensusFlagsSeededSites is the census's planted-site RED/GREEN
// proof across all wake kinds (#11228, #11250): unregistered in-tx sites for
// generation_active, phase_committed, relationship_generation_active, and
// winners_watermark are all flagged; misclassified post_commit sites, missing
// post-commit re-wakes, and a post_commit_helper invoked before Commit are
// all flagged.
func TestWaitingWakeCensusFlagsSeededSites(t *testing.T) {
	t.Parallel()
	file, err := parser.ParseFile(token.NewFileSet(), "seeded.go", wakeCensusSeededSource, 0)
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	files := map[string]*ast.File{"seeded.go": file}
	tests := []struct {
		name     string
		registry map[string]wakeCensusEntry
		want     []string
	}{
		{
			name:     "unregistered_all_kinds",
			registry: map[string]wakeCensusEntry{},
			want: []string{
				"seeded.go:SeededActivate: unregistered",
				"seeded.go:SeededHelper: unregistered",
				"seeded.go:SeededPhase: unregistered",
				"seeded.go:SeededPoolBeforeCommit: unregistered",
				"seeded.go:SeededRelationship: unregistered",
				"seeded.go:SeededRewoken: unregistered",
				"seeded.go:SeededWinners: unregistered",
			},
		},
		{
			name: "misclassified_missing_rewake_and_bad_helper_caller",
			registry: map[string]wakeCensusEntry{
				"seeded.go:SeededActivate":         {class: wakeCensusPostCommit, reason: "wrong"},
				"seeded.go:SeededRewoken":          {class: wakeCensusInTxRewoken, rewake: "seededMissing"},
				"seeded.go:SeededPoolBeforeCommit": {class: wakeCensusPostCommit, reason: "wrong"},
				"seeded.go:SeededPhase":            {class: wakeCensusPostCommit, reason: "wrong"},
				"seeded.go:SeededRelationship":     {class: wakeCensusInTxRewoken, rewake: "wakeRelationshipMissing"},
				"seeded.go:SeededWinners":          {class: wakeCensusInTxRewoken, rewake: "wakeWinnersMissing"},
				"seeded.go:SeededHelper":           {class: wakeCensusPostCommitHelper, reason: "fixture"},
			},
			want: []string{
				"seeded.go:SeededActivate: WakeGenerationActiveWaits wakes on open transaction tx",
				"seeded.go:SeededHelper: post_commit_helper called before Commit by seeded.go:SeededBadHelperCaller",
				"seeded.go:SeededPhase: WakeWaitingByKey wakes on open transaction tx",
				"seeded.go:SeededPoolBeforeCommit: registered post_commit but",
				"seeded.go:SeededRelationship: in-tx wake without a call to wakeRelationshipMissing",
				"seeded.go:SeededRewoken: in-tx wake without a call to seededMissing",
				"seeded.go:SeededWinners: in-tx wake without a call to wakeWinnersMissing",
			},
		},
		{
			name: "rewoken_site_passes",
			registry: map[string]wakeCensusEntry{
				"seeded.go:SeededActivate":         {class: wakeCensusInTxRewoken, rewake: "seededRewake"},
				"seeded.go:SeededRewoken":          {class: wakeCensusInTxRewoken, rewake: "seededRewake"},
				"seeded.go:SeededPoolBeforeCommit": {class: wakeCensusAudit, reason: "fixture"},
				"seeded.go:SeededPhase":            {class: wakeCensusCallerOwnedTx, reason: "fixture"},
				"seeded.go:SeededRelationship":     {class: wakeCensusInTxRewoken, rewake: "wakeRel"},
				"seeded.go:SeededWinners":          {class: wakeCensusInTxRewoken, rewake: "wakeWin"},
				"seeded.go:SeededHelper":           {class: wakeCensusPostCommitHelper, reason: "fixture"},
			},
			want: []string{
				"seeded.go:SeededActivate: in-tx wake without a call to seededRewake",
				"seeded.go:SeededHelper: post_commit_helper called before Commit by seeded.go:SeededBadHelperCaller",
				"seeded.go:SeededRelationship: in-tx wake without a call to wakeRel",
				"seeded.go:SeededWinners: in-tx wake without a call to wakeWin",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := auditWakeCensus(files, tt.registry)
			if len(got) != len(tt.want) {
				t.Fatalf("violations = %q, want %d matching %q", got, len(tt.want), tt.want)
			}
			for i := range tt.want {
				if !strings.HasPrefix(got[i], tt.want[i]) {
					t.Fatalf("violation %d = %q, want prefix %q", i, got[i], tt.want[i])
				}
			}
		})
	}
}
