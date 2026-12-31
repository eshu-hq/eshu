// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cursor_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason disposable PostgreSQL 18 end-to-end conformance proof for generic collector scope cursors across real ClaimedService -> extensionhost.Source -> postgres.IngestionStore + collectorcursor.Store: (1) first claim commits facts/generation/projector work and advances cursor v1, (2) unchanged claim short-circuits with zero facts/generations/projector work and supports rotated ETag advance, (3) retryable/terminal/runner-error/invalid-cursor/tx-rollback/finalized-replay never advance cursor, (4) concurrent CAS races on complete (tx rollback + retryable) and unchanged (hold v+1 cleanly), and (5) freshness-hint skip day-1 cursor seeding
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/collectorcursor"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	workflowcontrol "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// cancelWhenEmptyControlStore delegates every claim lifecycle call to the real
// workflowcontrol.WorkflowControlStore and cancels ClaimedService.Run once the queue
// drains so each conformance step terminates deterministically.
type cancelWhenEmptyControlStore struct {
	*workflowcontrol.WorkflowControlStore
	cancel context.CancelFunc
	once   sync.Once
}

func (c *cancelWhenEmptyControlStore) ClaimNextEligible(
	ctx context.Context,
	selector workflow.ClaimSelector,
	now time.Time,
	lease time.Duration,
) (workflow.WorkItem, workflow.Claim, bool, error) {
	item, claim, found, err := c.WorkflowControlStore.ClaimNextEligible(ctx, selector, now, lease)
	if err == nil && !found {
		c.once.Do(c.cancel)
	}
	return item, claim, found, err
}

func openConformanceLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the scope cursor live PG18 conformance test")
	}
	database := postgresproof.OpenIsolatedSchema(t, dsn, "scope_cursor_conf", func(ctx context.Context, db *sql.DB) error {
		return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db})
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)

	// heartbeatWorkflowClaimQuery references scanner_image_scan_results, a
	// public-only 241a table skipped by OpenIsolatedSchema. Create the empty
	// schema-local stub matching ingestion_unchanged_state_live_test.go so real
	// in-tree HeartbeatClaim executes end-to-end.
	if _, err := database.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS scanner_image_scan_results (
    work_item_id TEXT NOT NULL,
    binding_id TEXT NOT NULL,
    scan_scope_id TEXT NOT NULL,
    scan_generation_id TEXT NOT NULL,
    claim_id TEXT NOT NULL,
    claim_fencing_token BIGINT NOT NULL,
    claim_owner_id TEXT NOT NULL
)`); err != nil {
		t.Fatalf("create isolated scanner_image_scan_results stub: %v", err)
	}
	return ctx, database
}

func enqueueLiveWorkItem(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	runID, workItemID, scopeID, genID, fairnessKey string,
	now time.Time,
) {
	t.Helper()
	if _, err := database.ExecContext(ctx,
		`INSERT INTO workflow_runs (run_id, trigger_kind, status, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $4) ON CONFLICT (run_id) DO NOTHING`,
		runID, string(workflow.TriggerKindSchedule), string(workflow.RunStatusCollectionPending), now,
	); err != nil {
		t.Fatalf("insert workflow_runs %s: %v", runID, err)
	}
	if _, err := database.ExecContext(ctx,
		`INSERT INTO workflow_work_items (
			work_item_id, run_id, collector_kind, collector_instance_id,
			source_system, scope_id, acceptance_unit_id, source_run_id,
			generation_id, fairness_key, status, visible_at, created_at, updated_at
		) VALUES ($1, $2, $3, $4, 'terraform_state', $5, $5, $6, $6, $7, 'pending', $8, $8, $8)`,
		workItemID, runID, string(conformanceKind), conformanceInstanceID,
		scopeID, genID, fairnessKey, now,
	); err != nil {
		t.Fatalf("insert workflow_work_items %s: %v", workItemID, err)
	}
}

func runLiveClaimedService(
	t *testing.T,
	parentCtx context.Context,
	database *sql.DB,
	ownerID string,
	claimID string,
	runner extensionhost.PagedRunner,
	inst *telemetry.Instruments,
	now time.Time,
) {
	t.Helper()
	sqlDB := postgres.SQLDB{DB: database}
	manifest := conformanceManifest()
	source, err := extensionhost.NewSource(extensionhost.Config{
		Manifest:            manifest,
		CollectorInstanceID: conformanceInstanceID,
		ScopeKind:           scope.KindStateSnapshot,
		ConfigHandle:        "cfg-live-conformance",
		Runner:              runner,
		Clock:               func() time.Time { return now },
		Grants:              conformanceGrants(manifest, now),
		ScopeCursorStore:    newConformanceCursorAdapter(sqlDB),
		Instruments:         inst,
	})
	if err != nil {
		t.Fatalf("NewSource(): %v", err)
	}
	runCtx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	committer := pgingestion.NewIngestionStore(sqlDB)
	committer.Now = func() time.Time { return now }
	committer.Instruments = inst

	var claimSeq atomic.Int64
	svc := collector.ClaimedService{
		ControlStore: &cancelWhenEmptyControlStore{
			WorkflowControlStore: workflowcontrol.NewWorkflowControlStore(sqlDB),
			cancel:               cancel,
		},
		Source:              source,
		Committer:           committer,
		CollectorKind:       conformanceKind,
		CollectorInstanceID: conformanceInstanceID,
		OwnerID:             ownerID,
		ClaimIDFunc: func() string {
			n := claimSeq.Add(1)
			if n == 1 {
				return claimID
			}
			return fmt.Sprintf("%s-retry-%d", claimID, n)
		},
		PollInterval:      time.Millisecond,
		ClaimLeaseTTL:     2 * time.Minute,
		HeartbeatInterval: 30 * time.Second,
		MaxAttempts:       3,
		Clock:             func() time.Time { return now },
		Instruments:       inst,
	}
	if err := svc.Run(runCtx); err != nil {
		t.Fatalf("ClaimedService.Run(%s): %v", claimID, err)
	}
}

func countScopeRowsLive(t *testing.T, ctx context.Context, database *sql.DB, scopeID string) (gens, factRows, workItems int) {
	t.Helper()
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM scope_generations WHERE scope_id = $1`, scopeID).Scan(&gens); err != nil {
		t.Fatalf("count scope_generations: %v", err)
	}
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM fact_records WHERE scope_id = $1`, scopeID).Scan(&factRows); err != nil {
		t.Fatalf("count fact_records: %v", err)
	}
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM fact_work_items WHERE scope_id = $1`, scopeID).Scan(&workItems); err != nil {
		t.Fatalf("count fact_work_items: %v", err)
	}
	return gens, factRows, workItems
}

func claimStatusLive(t *testing.T, ctx context.Context, database *sql.DB, claimID string) string {
	t.Helper()
	var status, failureClass, failureMsg string
	if err := database.QueryRowContext(
		ctx,
		`SELECT status, COALESCE(failure_class, ''), COALESCE(failure_message, '') FROM workflow_claims WHERE claim_id = $1`,
		claimID,
	).Scan(&status, &failureClass, &failureMsg); err != nil {
		t.Fatalf("query workflow_claims(%s): %v", claimID, err)
	}
	if failureClass != "" || failureMsg != "" {
		t.Logf("claim %s: status=%q failure_class=%q failure_message=%q", claimID, status, failureClass, failureMsg)
	}
	return status
}

func TestScopeCursorConformanceLive(t *testing.T) {
	ctx, database := openConformanceLiveDB(t)
	sqlDB := postgres.SQLDB{DB: database}
	cursorStore := collectorcursor.NewStore(sqlDB)
	t0 := time.Now().UTC().Truncate(time.Microsecond)

	t.Run("1_first_claim_and_2_unchanged_short_circuit_and_rotate", func(t *testing.T) {
		inst, reader := newConformanceInstruments(t)
		scopeID := "tfstate://live/network.tfstate"
		key := collectorcursor.Key{
			CollectorInstanceID: conformanceInstanceID,
			CollectorKind:       string(conformanceKind),
			ScopeID:             scopeID,
		}

		// 1. First claim: cursor miss -> commits facts, generation, projector work, and cursor v1.
		enqueueLiveWorkItem(t, ctx, database, "run-live-1", "wi-live-1", scopeID, "gen-live-1", scopeID, t0)
		runner1 := &funcPagedRunner{fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
			if _, has := req.Config[extensionhost.HostScopeCursorKey]; has {
				t.Errorf("first claim unexpectedly received %q", extensionhost.HostScopeCursorKey)
			}
			return extensionhost.CallResult{
				Result: conformanceCompleteResult(req, t0, "hint-live-1", "snap-live-1"),
				Cursor: &extensionhost.ScopeCursorUpdate{ETag: `W/"v1"`, Serial: "1"},
			}, nil
		}}
		runLiveClaimedService(t, ctx, database, "owner-1", "claim-live-1", runner1, inst, t0)

		if status := claimStatusLive(t, ctx, database, "claim-live-1"); status != "completed" {
			t.Fatalf("claim-live-1 status = %q, want completed", status)
		}
		gens, factRows, work := countScopeRowsLive(t, ctx, database, scopeID)
		if gens != 1 || factRows != 1 || work != 1 {
			t.Fatalf("live counts after claim 1 = (%d,%d,%d), want (1,1,1)", gens, factRows, work)
		}
		cur, found, err := cursorStore.GetCursor(ctx, key)
		if err != nil || !found || cur.CASVersion != 1 || cur.ETag != `W/"v1"` || cur.Serial != "1" {
			t.Fatalf("cursor after claim 1 = (%+v, found=%v, err=%v)", cur, found, err)
		}
		metrics := readConformanceCursorMetrics(t, reader)
		if metrics[cursorMetricKey{"terraform_state", telemetry.CollectorCursorOutcomeMiss}] != 1 ||
			metrics[cursorMetricKey{"terraform_state", telemetry.CollectorCursorOutcomeAdvanced}] != 1 {
			t.Fatalf("metrics after claim 1 = %v", metrics)
		}

		// 2a. Second claim unchanged: cursor injected -> zero new facts/gens/projector work, cas_version stays 1.
		t1 := t0.Add(5 * time.Minute)
		enqueueLiveWorkItem(t, ctx, database, "run-live-2", "wi-live-2", scopeID, "gen-live-2", scopeID, t1)
		runner2 := &funcPagedRunner{fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
			injected, ok := req.Config[extensionhost.HostScopeCursorKey].(map[string]any)
			if !ok || injected["etag"] != `W/"v1"` || injected["serial"] != "1" || injected["cas_version"] != int64(1) {
				t.Errorf("unchanged claim received host_scope_cursor = %#v", req.Config[extensionhost.HostScopeCursorKey])
			}
			return extensionhost.CallResult{Result: conformanceUnchangedResult(req, t1, "hint-live-1")}, nil
		}}
		runLiveClaimedService(t, ctx, database, "owner-1", "claim-live-2", runner2, inst, t1)

		if status := claimStatusLive(t, ctx, database, "claim-live-2"); status != "completed" {
			t.Fatalf("claim-live-2 status = %q, want completed", status)
		}
		gens, factRows, work = countScopeRowsLive(t, ctx, database, scopeID)
		if gens != 1 || factRows != 1 || work != 1 {
			t.Fatalf("live counts after unchanged = (%d,%d,%d), want (1,1,1)", gens, factRows, work)
		}
		cur, _, _ = cursorStore.GetCursor(ctx, key)
		if cur.CASVersion != 1 || cur.ETag != `W/"v1"` || cur.LastUnchangedAt == nil || !cur.LastUnchangedAt.Equal(t1) {
			t.Fatalf("cursor after unchanged = %+v", cur)
		}

		// 2b. Unchanged with rotated ETag advances cas_version 1 -> 2 with zero new facts/gens/projector work.
		t2 := t0.Add(10 * time.Minute)
		enqueueLiveWorkItem(t, ctx, database, "run-live-3", "wi-live-3", scopeID, "gen-live-3", scopeID, t2)
		runner3 := &funcPagedRunner{fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
			return extensionhost.CallResult{
				Result: conformanceUnchangedResult(req, t2, "hint-live-1"),
				Cursor: &extensionhost.ScopeCursorUpdate{ETag: `W/"v1-rotated"`, Serial: "1"},
			}, nil
		}}
		runLiveClaimedService(t, ctx, database, "owner-1", "claim-live-3", runner3, inst, t2)

		gens, factRows, work = countScopeRowsLive(t, ctx, database, scopeID)
		if gens != 1 || factRows != 1 || work != 1 {
			t.Fatalf("live counts after rotated unchanged = (%d,%d,%d), want (1,1,1)", gens, factRows, work)
		}
		cur, _, _ = cursorStore.GetCursor(ctx, key)
		if cur.CASVersion != 2 || cur.ETag != `W/"v1-rotated"` || cur.LastOutcome != collectorcursor.OutcomeUnchanged {
			t.Fatalf("cursor after rotated unchanged = %+v", cur)
		}
		metrics = readConformanceCursorMetrics(t, reader)
		if metrics[cursorMetricKey{"terraform_state", telemetry.CollectorCursorOutcomeInjected}] != 2 ||
			metrics[cursorMetricKey{"terraform_state", telemetry.CollectorCursorOutcomeUnchangedShortCircuit}] != 2 {
			t.Fatalf("metrics after unchanged claims = %v", metrics)
		}
	})

	t.Run("3_failed_rollback_and_finalized_replay_never_advance_cursor", func(t *testing.T) {
		inst, _ := newConformanceInstruments(t)
		scopeID := "tfstate://live/failures.tfstate"
		key := collectorcursor.Key{
			CollectorInstanceID: conformanceInstanceID,
			CollectorKind:       string(conformanceKind),
			ScopeID:             scopeID,
		}

		// Seed initial committed generation + cursor v1.
		enqueueLiveWorkItem(t, ctx, database, "run-fail-seed", "wi-fail-seed", scopeID, "gen-fail-seed", scopeID, t0)
		runLiveClaimedService(t, ctx, database, "owner-fail", "claim-fail-seed", &funcPagedRunner{
			fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
				return extensionhost.CallResult{
					Result: conformanceCompleteResult(req, t0, "hint-orig", "snap-orig"),
					Cursor: &extensionhost.ScopeCursorUpdate{ETag: `W/"v1"`, Serial: "1"},
				}, nil
			},
		}, inst, t0)

		assertCursorUntouched := func(step string) {
			t.Helper()
			cur, found, err := cursorStore.GetCursor(ctx, key)
			if err != nil || !found || cur.CASVersion != 1 || cur.ETag != `W/"v1"` {
				t.Fatalf("after %s cursor mutated: %+v (found=%v err=%v)", step, cur, found, err)
			}
		}

		// 3a: retryable, terminal, runner error, invalid cursor.
		for _, tc := range []struct {
			name string
			fn   func(context.Context, extensionhost.Request) (extensionhost.CallResult, error)
		}{
			{
				name: "retryable",
				fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
					return extensionhost.CallResult{Result: sdkcollector.Result{
						ProtocolVersion: req.ProtocolVersion,
						State:           sdkcollector.ResultRetryable,
						Claim:           req.Claim,
						Generation:      sdkcollector.Generation{ID: req.Claim.GenerationID, ObservedAt: t0},
						Statuses:        []sdkcollector.Status{{Class: sdkcollector.StatusFailure, FailureClass: "rate_limited"}},
					}}, nil
				},
			},
			{
				name: "terminal",
				fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
					return extensionhost.CallResult{Result: sdkcollector.Result{
						ProtocolVersion: req.ProtocolVersion,
						State:           sdkcollector.ResultTerminal,
						Claim:           req.Claim,
						Generation:      sdkcollector.Generation{ID: req.Claim.GenerationID, ObservedAt: t0},
						Statuses:        []sdkcollector.Status{{Class: sdkcollector.StatusFailure, FailureClass: "auth_denied"}},
					}}, nil
				},
			},
			{
				name: "runner-err",
				fn: func(_ context.Context, _ extensionhost.Request) (extensionhost.CallResult, error) {
					return extensionhost.CallResult{}, errors.New("satellite crashed")
				},
			},
			{
				name: "invalid-cursor",
				fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
					return extensionhost.CallResult{
						Result: conformanceCompleteResult(req, t0, "hint-bad", "snap-bad"),
						Cursor: &extensionhost.ScopeCursorUpdate{ETag: "bad\r\netag"},
					}, nil
				},
			},
		} {
			wi := "wi-fail-" + tc.name
			enqueueLiveWorkItem(t, ctx, database, "run-fail-"+tc.name, wi, scopeID, "gen-fail-"+tc.name, scopeID, t0)
			// Mark previous retryable items non-pending so only this item is claimed.
			runLiveClaimedService(t, ctx, database, "owner-fail", "claim-fail-"+tc.name, &funcPagedRunner{fn: tc.fn}, inst, t0)
			// Cancel retryable item so it does not re-enter subsequent sub-steps.
			_, _ = database.ExecContext(ctx, `UPDATE workflow_work_items SET status = 'failed_terminal' WHERE work_item_id = $1 AND status = 'pending'`, wi)
			assertCursorUntouched(tc.name)
		}

		// 3b: commit transaction failure / rollback (fenced claim bumped mid-flight -> HeartbeatClaim fails inside commit tx -> rollback).
		enqueueLiveWorkItem(t, ctx, database, "run-fail-rb", "wi-fail-rb", scopeID, "gen-fail-rb", scopeID, t0)
		rbRunner := &funcPagedRunner{fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
			if _, err := database.ExecContext(ctx, `UPDATE workflow_work_items SET current_fencing_token = current_fencing_token + 10 WHERE work_item_id = 'wi-fail-rb'`); err != nil {
				t.Errorf("bump fencing token: %v", err)
			}
			return extensionhost.CallResult{
				Result: conformanceCompleteResult(req, t0, "hint-rb", "snap-rb"),
				Cursor: &extensionhost.ScopeCursorUpdate{ETag: `W/"rolled-back"`},
			}, nil
		}}
		// Expect ClaimedService to reject fenced claim commit; ignore ErrClaimRejected from FailClaimRetryable since fence was bumped.
		sqlDBLocal := postgres.SQLDB{DB: database}
		rbManifest := conformanceManifest()
		rbSource, err := extensionhost.NewSource(extensionhost.Config{
			Manifest:            rbManifest,
			CollectorInstanceID: conformanceInstanceID,
			ScopeKind:           scope.KindStateSnapshot,
			ConfigHandle:        "cfg-live-rb",
			Runner:              rbRunner,
			Clock:               func() time.Time { return t0 },
			Grants:              conformanceGrants(rbManifest, t0),
			ScopeCursorStore:    newConformanceCursorAdapter(sqlDBLocal),
			Instruments:         inst,
		})
		if err != nil {
			t.Fatalf("NewSource(rb): %v", err)
		}
		rbCtx, rbCancel := context.WithCancel(ctx)
		rbCommitter := pgingestion.NewIngestionStore(sqlDBLocal)
		rbCommitter.Now = func() time.Time { return t0 }
		rbSvc := collector.ClaimedService{
			ControlStore: &cancelWhenEmptyControlStore{
				WorkflowControlStore: workflowcontrol.NewWorkflowControlStore(sqlDBLocal),
				cancel:               rbCancel,
			},
			Source:              rbSource,
			Committer:           rbCommitter,
			CollectorKind:       conformanceKind,
			CollectorInstanceID: conformanceInstanceID,
			OwnerID:             "owner-fail",
			ClaimIDFunc:         func() string { return "claim-fail-rb" },
			PollInterval:        time.Millisecond,
			ClaimLeaseTTL:       2 * time.Minute,
			HeartbeatInterval:   30 * time.Second,
			MaxAttempts:         3,
			Clock:               func() time.Time { return t0 },
		}
		_ = rbSvc.Run(rbCtx)
		rbCancel()
		_, _ = database.ExecContext(ctx, `UPDATE workflow_work_items SET status = 'failed_terminal' WHERE work_item_id = 'wi-fail-rb'`)
		assertCursorUntouched("commit_tx_rollback")

		// 3c: finalized_generation_replay completes without touching cursor.
		if _, err := database.ExecContext(ctx, `UPDATE scope_generations SET status = 'active', activated_at = $1 WHERE generation_id = 'gen-fail-seed'`, t0); err != nil {
			t.Fatalf("activate gen-fail-seed: %v", err)
		}
		if _, err := database.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = 'gen-fail-seed' WHERE scope_id = $1`, scopeID); err != nil {
			t.Fatalf("set active_generation_id: %v", err)
		}
		enqueueLiveWorkItem(t, ctx, database, "run-fail-replay", "wi-fail-replay", scopeID, "gen-fail-seed", scopeID, t0.Add(time.Minute))
		runLiveClaimedService(t, ctx, database, "owner-fail", "claim-fail-replay", &funcPagedRunner{
			fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
				// Distinct freshness_hint so it enters commit tx and hits errGenerationAlreadyFinalized -> MarkCommitFinalizedReplay.
				return extensionhost.CallResult{
					Result: conformanceCompleteResult(req, t0.Add(time.Minute), "hint-replay-different", "snap-replay"),
					Cursor: &extensionhost.ScopeCursorUpdate{ETag: `W/"must-not-land"`},
				}, nil
			},
		}, inst, t0.Add(time.Minute))
		if status := claimStatusLive(t, ctx, database, "claim-fail-replay"); status != "completed" {
			t.Fatalf("claim-fail-replay status = %q, want completed", status)
		}
		assertCursorUntouched("finalized_generation_replay")
		gens, factRows, work := countScopeRowsLive(t, ctx, database, scopeID)
		if gens != 1 || factRows != 1 || work != 1 {
			t.Fatalf("counts after failure/replay suite = (%d,%d,%d), want (1,1,1)", gens, factRows, work)
		}
	})

	t.Run("4_concurrent_cas_race_complete_and_unchanged", func(t *testing.T) {
		inst, reader := newConformanceInstruments(t)
		scopeID := "tfstate://live/race.tfstate"
		key := collectorcursor.Key{
			CollectorInstanceID: conformanceInstanceID,
			CollectorKind:       string(conformanceKind),
			ScopeID:             scopeID,
		}

		// Seed v1.
		enqueueLiveWorkItem(t, ctx, database, "run-race-seed", "wi-race-seed", scopeID, "gen-race-seed", scopeID, t0)
		runLiveClaimedService(t, ctx, database, "owner-race", "claim-race-seed", &funcPagedRunner{
			fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
				return extensionhost.CallResult{
					Result: conformanceCompleteResult(req, t0, "hint-race-1", "snap-race-1"),
					Cursor: &extensionhost.ScopeCursorUpdate{ETag: `W/"v1"`, Serial: "1"},
				}, nil
			},
		}, inst, t0)

		// 4a: Two concurrent claims start from cas_version = 1.
		// Claim B pauses inside runner AFTER observing cas_version = 1; Claim A commits v1 -> v2; Claim B resumes and rolls back on ErrCASConflict.
		enqueueLiveWorkItem(t, ctx, database, "run-race-b", "wi-race-b", scopeID, "gen-race-b", scopeID+":b", t0.Add(time.Minute))
		bObservedV1 := make(chan struct{})
		releaseB := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			runnerB := &funcPagedRunner{fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
				injected, ok := req.Config[extensionhost.HostScopeCursorKey].(map[string]any)
				if !ok || injected["cas_version"] != int64(1) {
					t.Errorf("Claim B saw host_scope_cursor = %#v, want cas_version=1", req.Config[extensionhost.HostScopeCursorKey])
				}
				close(bObservedV1)
				<-releaseB
				return extensionhost.CallResult{
					Result: conformanceCompleteResult(req, t0.Add(time.Minute), "hint-race-b", "snap-race-b"),
					Cursor: &extensionhost.ScopeCursorUpdate{ETag: `W/"stale-b"`, Serial: "2"},
				}, nil
			}}
			// Wrap ClaimNextEligible so worker B processes only wi-race-b and exits immediately after failing retryable.
			runSingleItemLiveClaimedService(t, ctx, database, "owner-race-b", "claim-race-b", runnerB, inst, t0.Add(time.Minute))
		}()

		<-bObservedV1
		enqueueLiveWorkItem(t, ctx, database, "run-race-a", "wi-race-a", scopeID, "gen-race-a", scopeID+":a", t0.Add(time.Minute))
		runnerA := &funcPagedRunner{fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
			return extensionhost.CallResult{
				Result: conformanceCompleteResult(req, t0.Add(time.Minute), "hint-race-a", "snap-race-a"),
				Cursor: &extensionhost.ScopeCursorUpdate{ETag: `W/"v2"`, Serial: "2"},
			}, nil
		}}
		runSingleItemLiveClaimedService(t, ctx, database, "owner-race-a", "claim-race-a", runnerA, inst, t0.Add(time.Minute))
		if status := claimStatusLive(t, ctx, database, "claim-race-a"); status != "completed" {
			t.Fatalf("claim-race-a status = %q, want completed", status)
		}

		close(releaseB)
		wg.Wait()

		if status := claimStatusLive(t, ctx, database, "claim-race-b"); status != "failed_retryable" {
			t.Fatalf("claim-race-b status = %q, want failed_retryable", status)
		}
		// Ensure zero stale facts or scope_generations landed for gen-race-b.
		var staleGens, staleFacts int
		_ = database.QueryRowContext(ctx, `SELECT count(*) FROM scope_generations WHERE generation_id = 'gen-race-b'`).Scan(&staleGens)
		_ = database.QueryRowContext(ctx, `SELECT count(*) FROM fact_records WHERE generation_id = 'gen-race-b'`).Scan(&staleFacts)
		if staleGens != 0 || staleFacts != 0 {
			t.Fatalf("stale Claim B leaked rows: scope_generations=%d fact_records=%d, want 0/0", staleGens, staleFacts)
		}
		cur, _, _ := cursorStore.GetCursor(ctx, key)
		if cur.CASVersion != 2 || cur.ETag != `W/"v2"` {
			t.Fatalf("cursor after complete CAS race = %+v, want v2 W/\"v2\"", cur)
		}
		// Retire wi-race-b so it doesn't interfere with 4b.
		_, _ = database.ExecContext(ctx, `UPDATE workflow_work_items SET status = 'failed_terminal' WHERE work_item_id = 'wi-race-b'`)

		// 4b: Stale unchanged check against v2 after v3 commits holds v3 untouched, emits cas_conflict, completes cleanly.
		t2 := t0.Add(2 * time.Minute)
		enqueueLiveWorkItem(t, ctx, database, "run-race-unch", "wi-race-unch", scopeID, "gen-race-unch", scopeID+":u", t2)
		unchObservedV2 := make(chan struct{})
		releaseUnch := make(chan struct{})
		wg.Add(1)
		go func() {
			defer wg.Done()
			runnerU := &funcPagedRunner{fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
				close(unchObservedV2)
				<-releaseUnch
				return extensionhost.CallResult{Result: conformanceUnchangedResult(req, t2, "hint-race-a")}, nil
			}}
			runSingleItemLiveClaimedService(t, ctx, database, "owner-race-u", "claim-race-unch", runnerU, inst, t2)
		}()
		<-unchObservedV2
		if _, err := cursorStore.CompareAndAdvance(ctx, key, 2, collectorcursor.Update{
			ETag:         `W/"v3"`,
			Serial:       "3",
			GenerationID: "gen-race-v3",
			Outcome:      collectorcursor.OutcomeComplete,
			ObservedAt:   t2,
		}); err != nil {
			t.Fatalf("concurrent v2->v3 advance: %v", err)
		}
		close(releaseUnch)
		wg.Wait()

		if status := claimStatusLive(t, ctx, database, "claim-race-unch"); status != "completed" {
			t.Fatalf("claim-race-unch status = %q, want completed", status)
		}
		cur, _, _ = cursorStore.GetCursor(ctx, key)
		if cur.CASVersion != 3 || cur.ETag != `W/"v3"` || cur.LastGenerationID != "gen-race-v3" {
			t.Fatalf("cursor after stale unchanged = %+v, want v3 untouched", cur)
		}
		metrics := readConformanceCursorMetrics(t, reader)
		if metrics[cursorMetricKey{"terraform_state", telemetry.CollectorCursorOutcomeCASConflict}] != 2 {
			t.Fatalf("live cas_conflict metrics = %v, want 2", metrics)
		}
	})

	t.Run("5_freshness_hint_skip_day1_seeding", func(t *testing.T) {
		inst, _ := newConformanceInstruments(t)
		scopeID := "tfstate://live/day1-seed.tfstate"
		key := collectorcursor.Key{
			CollectorInstanceID: conformanceInstanceID,
			CollectorKind:       string(conformanceKind),
			ScopeID:             scopeID,
		}

		// Seed an active generation with freshness_hint = "hint-1" and NO cursor row.
		if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload
) VALUES ($1, 'state_snapshot', 'terraform_state', $1, $2, $1, $3, $3, 'active', '{}'::jsonb)`,
			scopeID, string(conformanceKind), t0,
		); err != nil {
			t.Fatalf("seed ingestion_scopes: %v", err)
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint,
    observed_at, ingested_at, status, activated_at
) VALUES ('gen-day0-active', $1, 'snapshot', 'hint-1', $2, $2, 'active', $2)`,
			scopeID, t0,
		); err != nil {
			t.Fatalf("seed active scope_generations: %v", err)
		}
		if _, err := database.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = 'gen-day0-active' WHERE scope_id = $1`, scopeID); err != nil {
			t.Fatalf("point active_generation_id: %v", err)
		}

		t1 := t0.Add(time.Minute)
		enqueueLiveWorkItem(t, ctx, database, "run-day1-seed", "wi-day1-seed", scopeID, "gen-day1-seed", scopeID, t1)
		runLiveClaimedService(t, ctx, database, "owner-day1", "claim-day1-seed", &funcPagedRunner{
			fn: func(_ context.Context, req extensionhost.Request) (extensionhost.CallResult, error) {
				return extensionhost.CallResult{
					Result: conformanceCompleteResult(req, t1, "hint-1", "snap-day1"),
					Cursor: &extensionhost.ScopeCursorUpdate{ETag: `W/"seed"`},
				}, nil
			},
		}, inst, t1)

		if status := claimStatusLive(t, ctx, database, "claim-day1-seed"); status != "completed" {
			t.Fatalf("claim-day1-seed status = %q, want completed", status)
		}
		gens, factRows, work := countScopeRowsLive(t, ctx, database, scopeID)
		if gens != 1 || factRows != 0 || work != 0 {
			t.Fatalf("counts after day-1 freshness skip = (%d,%d,%d), want (1,0,0)", gens, factRows, work)
		}
		cur, found, err := cursorStore.GetCursor(ctx, key)
		if err != nil || !found || cur.CASVersion != 1 || cur.ETag != `W/"seed"` || cur.LastOutcome != collectorcursor.OutcomeUnchanged {
			t.Fatalf("day-1 seeded cursor = (%+v, found=%v, err=%v), want v1 W/\"seed\" unchanged", cur, found, err)
		}
	})
}

// singleItemControlStore claims at most one work item from the real
// WorkflowControlStore and cancels ClaimedService.Run on the next poll so
// concurrent workers never steal each other's retryable items.
type singleItemControlStore struct {
	*workflowcontrol.WorkflowControlStore
	cancel  context.CancelFunc
	mu      sync.Mutex
	claimed bool
}

func (s *singleItemControlStore) ClaimNextEligible(
	ctx context.Context,
	selector workflow.ClaimSelector,
	now time.Time,
	lease time.Duration,
) (workflow.WorkItem, workflow.Claim, bool, error) {
	s.mu.Lock()
	if s.claimed {
		s.mu.Unlock()
		s.cancel()
		return workflow.WorkItem{}, workflow.Claim{}, false, nil
	}
	s.claimed = true
	s.mu.Unlock()
	item, claim, found, err := s.WorkflowControlStore.ClaimNextEligible(ctx, selector, now, lease)
	if err == nil && !found {
		s.cancel()
	}
	return item, claim, found, err
}

func runSingleItemLiveClaimedService(
	t *testing.T,
	parentCtx context.Context,
	database *sql.DB,
	ownerID string,
	claimID string,
	runner extensionhost.PagedRunner,
	inst *telemetry.Instruments,
	now time.Time,
) {
	t.Helper()
	sqlDB := postgres.SQLDB{DB: database}
	manifest := conformanceManifest()
	source, err := extensionhost.NewSource(extensionhost.Config{
		Manifest:            manifest,
		CollectorInstanceID: conformanceInstanceID,
		ScopeKind:           scope.KindStateSnapshot,
		ConfigHandle:        "cfg-live-single",
		Runner:              runner,
		Clock:               func() time.Time { return now },
		Grants:              conformanceGrants(manifest, now),
		ScopeCursorStore:    newConformanceCursorAdapter(sqlDB),
		Instruments:         inst,
	})
	if err != nil {
		t.Fatalf("NewSource(): %v", err)
	}
	runCtx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	committer := pgingestion.NewIngestionStore(sqlDB)
	committer.Now = func() time.Time { return now }
	committer.Instruments = inst

	svc := collector.ClaimedService{
		ControlStore: &singleItemControlStore{
			WorkflowControlStore: workflowcontrol.NewWorkflowControlStore(sqlDB),
			cancel:               cancel,
		},
		Source:              source,
		Committer:           committer,
		CollectorKind:       conformanceKind,
		CollectorInstanceID: conformanceInstanceID,
		OwnerID:             ownerID,
		ClaimIDFunc:         func() string { return claimID },
		PollInterval:        time.Millisecond,
		ClaimLeaseTTL:       2 * time.Minute,
		HeartbeatInterval:   30 * time.Second,
		MaxAttempts:         3,
		Clock:               func() time.Time { return now },
		Instruments:         inst,
	}
	if err := svc.Run(runCtx); err != nil {
		t.Fatalf("ClaimedService.Run(%s): %v", claimID, err)
	}
}
