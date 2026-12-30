// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	crossrepo "github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Regression test for #8294: UpsertResolved reports how many rows it
// inserted plus the full resolved repo scope, so the completion wake can
// run over that scope on every pass — including a retry that inserted
// nothing — while its fingerprint verdict decides what reopens.
func TestUpsertResolvedReportsInsertedCountAndRepoIDs(t *testing.T) {
	t.Parallel()

	database := &fakeExecQueryer{
		execResults: []sql.Result{
			fakeResultWithRowsAffected{rowsAffected: 1},
			fakeResultWithRowsAffected{rowsAffected: 0},
			fakeResultWithRowsAffected{rowsAffected: 1},
		},
	}
	store := NewRelationshipStore(database)
	resolved := []relationships.ResolvedRelationship{
		{
			SourceRepoID:     "repo-a",
			TargetRepoID:     "repo-b",
			RelationshipType: relationships.RelDeploysFrom,
			ResolutionSource: relationships.ResolutionSourceInferred,
		},
		{
			SourceRepoID:     "repo-c",
			TargetRepoID:     "repo-d",
			RelationshipType: relationships.RelDeploysFrom,
			ResolutionSource: relationships.ResolutionSourceInferred,
		},
		{
			SourceRepoID:     "repo-a",
			TargetRepoID:     "repo-e",
			RelationshipType: relationships.RelDeploysFrom,
			ResolutionSource: relationships.ResolutionSourceInferred,
		},
	}

	result, err := store.UpsertResolved(context.Background(), "gen-1", resolved)
	if err != nil {
		t.Fatalf("UpsertResolved() error = %v", err)
	}
	if result.Inserted != 2 {
		t.Fatalf("UpsertResolved() inserted = %d, want 2 (one row conflicted away)", result.Inserted)
	}
	// RepoIDs is the wake scope: every row in the upsert set, including the
	// conflicted row's repos, so a retry that inserts nothing still re-runs
	// the wake over the full resolved scope (#8294 review F3).
	for _, want := range []string{"repo-a", "repo-b", "repo-c", "repo-d", "repo-e"} {
		found := false
		for _, got := range result.RepoIDs {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("UpsertResolved() repo IDs = %v, want %q (full upsert scope)", result.RepoIDs, want)
		}
	}
}

func TestUpsertResolvedEmptyReportsZeroResult(t *testing.T) {
	t.Parallel()

	database := &fakeExecQueryer{}
	store := NewRelationshipStore(database)

	result, err := store.UpsertResolved(context.Background(), "gen-1", nil)
	if err != nil {
		t.Fatalf("UpsertResolved(nil) error = %v", err)
	}
	if result.Inserted != 0 || len(result.RepoIDs) != 0 {
		t.Fatalf("UpsertResolved(nil) = %+v, want zero result", result)
	}
	if len(database.execs) != 0 {
		t.Fatalf("UpsertResolved(nil) issued %d statements, want none", len(database.execs))
	}
}

// The completion wake reopens every succeeded deployable_unit_correlation item
// whose recorded fingerprint repo_ids overlap the inserted repos, in one
// UPDATE with no listing. Empty input is a no-op without touching the database.
func TestReopenDeployableUnitCorrelationsForReposEmptyIsNoOp(t *testing.T) {
	t.Parallel()

	database := &fakeExecQueryer{}
	store := NewRelationshipStore(database)

	woken, err := store.ReopenDeployableUnitCorrelationsForRepos(context.Background(), nil)
	if err != nil {
		t.Fatalf("ReopenDeployableUnitCorrelationsForRepos(nil) error = %v", err)
	}
	if woken.Reopened != 0 || woken.ReplayFlagged != 0 {
		t.Fatalf("ReopenDeployableUnitCorrelationsForRepos(nil) = %+v, want zero", woken)
	}
	if len(database.execs) != 0 {
		t.Fatalf("ReopenDeployableUnitCorrelationsForRepos(nil) issued %d statements, want none", len(database.execs))
	}
}

func TestReopenDeployableUnitCorrelationsForReposReopensOverlappingSucceeded(t *testing.T) {
	t.Parallel()

	database := &fakeBeginnerExecQueryer{fakeExecQueryer: fakeExecQueryer{
		execResults: []sql.Result{
			fakeResultWithRowsAffected{rowsAffected: 0}, // DU: set lock_timeout
			fakeResultWithRowsAffected{rowsAffected: 1}, // DU: in-flight flag arm
			fakeResultWithRowsAffected{rowsAffected: 2}, // DU: succeeded reopen arm
			fakeResultWithRowsAffected{rowsAffected: 0}, // WL: set lock_timeout
			fakeResultWithRowsAffected{rowsAffected: 0}, // WL: in-flight flag arm
			fakeResultWithRowsAffected{rowsAffected: 0}, // WL: succeeded reopen arm
			fakeResultWithRowsAffected{rowsAffected: 0}, // SC: set lock_timeout
			fakeResultWithRowsAffected{rowsAffected: 0}, // SC: in-flight flag arm
			fakeResultWithRowsAffected{rowsAffected: 0}, // SC: succeeded reopen arm
		},
	}}
	store := NewRelationshipStore(database)

	woken, err := store.ReopenDeployableUnitCorrelationsForRepos(
		context.Background(), []string{"repo-a", "repo-b"},
	)
	if err != nil {
		t.Fatalf("ReopenDeployableUnitCorrelationsForRepos() error = %v", err)
	}
	if woken.Reopened != 2 || woken.ReplayFlagged != 1 {
		t.Fatalf("ReopenDeployableUnitCorrelationsForRepos() = %+v, want {Reopened:2 ReplayFlagged:1}", woken)
	}
	if !database.committed || database.rolledBack {
		t.Fatalf("wake transaction committed=%v rolledBack=%v, want committed only", database.committed, database.rolledBack)
	}
	// One lock_timeout-bounded transaction per gated domain (#10877):
	// lock_timeout, flag arm, reopen arm each; no listing.
	if len(database.execs) != 9 {
		t.Fatalf("wake issued %d statements, want 9 (3 per gated domain)", len(database.execs))
	}
	domains := map[string]string{
		"deployable_unit_correlation": "deployable_unit_reopen_fingerprints",
		"workload_materialization":    "workload_materialization_reopen_fingerprints",
		"service_catalog_correlation": "service_catalog_correlation_reopen_fingerprints",
	}
	seen := map[string]bool{}
	for i := 0; i < 9; i += 3 {
		if !strings.Contains(database.execs[i].query, "lock_timeout") {
			t.Fatalf("wake statement %d does not bound lock_timeout:\n%s", i, database.execs[i].query)
		}
		flagQuery := database.execs[i+1].query
		for _, want := range []string{
			"cross_scope_replay_required = TRUE",
			"status IN ('claimed', 'running')",
		} {
			if !strings.Contains(flagQuery, want) {
				t.Fatalf("flag-arm query missing %q:\n%s", want, flagQuery)
			}
		}
		updateAt := strings.Index(flagQuery, "UPDATE fact_work_items")
		setClause := flagQuery[strings.Index(flagQuery[updateAt:], "SET ")+updateAt : strings.Index(flagQuery[updateAt:], "WHERE ")+updateAt]
		if strings.Contains(setClause, "status") {
			t.Fatalf("flag arm SET must not name status (ACK trigger is UPDATE OF status):\n%s", flagQuery)
		}
		reopenQuery := database.execs[i+2].query
		matched := ""
		for domain, table := range domains {
			if strings.Contains(reopenQuery, "work.domain = '"+domain+"'") {
				matched = domain
				for _, want := range []string{
					"UPDATE fact_work_items",
					"work.status = 'succeeded'",
					"JOIN " + table + " AS fingerprint",
					"AND fingerprint.repo_ids && $2::text[]",
				} {
					if !strings.Contains(reopenQuery, want) {
						t.Fatalf("reopen-arm query missing %q:\n%s", want, reopenQuery)
					}
				}
				for _, forbid := range []string{
					"LEFT JOIN " + table,
					"fingerprint.work_item_id IS NULL",
				} {
					if strings.Contains(reopenQuery, forbid) {
						t.Fatalf("reopen-arm query must not contain %q (#11875-D1):\n%s", forbid, reopenQuery)
					}
				}
			}
		}
		if matched == "" {
			t.Fatalf("reopen-arm query names no gated domain:\n%s", reopenQuery)
		}
		if seen[matched] {
			t.Fatalf("reopen-arm query repeats domain %s", matched)
		}
		seen[matched] = true
	}
	if len(seen) != 3 {
		t.Fatalf("wake covered %d gated domains, want 3", len(seen))
	}
}

// Both wake arms INNER JOIN the domain's reopen fingerprint table (#11875-D1):
// an in-flight item with no fingerprint row is mid-first-execution (#8608),
// and a succeeded item with no fingerprint row is left to
// RunDeferredRelationshipMaintenance so un-fingerprinted backlogs cannot turn
// every completion wake into a full-domain scan and 55P03 lock storm.
func TestCompletionWakeFlagArmRequiresRecordedFingerprint(t *testing.T) {
	t.Parallel()

	database := &fakeBeginnerExecQueryer{fakeExecQueryer: fakeExecQueryer{
		execResults: []sql.Result{
			fakeResultWithRowsAffected{rowsAffected: 0}, // DU: set lock_timeout
			fakeResultWithRowsAffected{rowsAffected: 0}, // DU: in-flight flag arm
			fakeResultWithRowsAffected{rowsAffected: 0}, // DU: succeeded reopen arm
			fakeResultWithRowsAffected{rowsAffected: 0}, // WL: set lock_timeout
			fakeResultWithRowsAffected{rowsAffected: 0}, // WL: in-flight flag arm
			fakeResultWithRowsAffected{rowsAffected: 0}, // WL: succeeded reopen arm
			fakeResultWithRowsAffected{rowsAffected: 0}, // SC: set lock_timeout
			fakeResultWithRowsAffected{rowsAffected: 0}, // SC: in-flight flag arm
			fakeResultWithRowsAffected{rowsAffected: 0}, // SC: succeeded reopen arm
		},
	}}
	store := NewRelationshipStore(database)

	if _, err := store.ReopenDeployableUnitCorrelationsForRepos(
		context.Background(), []string{"repo-a"},
	); err != nil {
		t.Fatalf("ReopenDeployableUnitCorrelationsForRepos() error = %v", err)
	}
	if len(database.execs) != 9 {
		t.Fatalf("wake issued %d statements, want 9 (3 per gated domain)", len(database.execs))
	}
	for i := 1; i < 9; i += 3 {
		flagQuery := database.execs[i].query
		if strings.Contains(flagQuery, "LEFT JOIN "+corpusCompletionWakeDomains[(i-1)/3].table) ||
			strings.Contains(flagQuery, "fingerprint.work_item_id IS NULL") {
			t.Fatalf("flag arm %d must INNER JOIN the fingerprint table (#11875-D1):\n%s", i, flagQuery)
		}
		for _, want := range []string{
			"JOIN " + corpusCompletionWakeDomains[(i-1)/3].table + " AS fingerprint",
			"work.status IN ('claimed', 'running')",
			"NOT work.cross_scope_replay_required",
			"AND fingerprint.repo_ids && $2::text[]",
		} {
			if !strings.Contains(flagQuery, want) {
				t.Fatalf("flag arm %d missing %q:\n%s", i, want, flagQuery)
			}
		}
	}
}

// The wake reuses the shared succeeded-to-pending SET clause (#7731) so it
// resets every state column the reducer claim path reads. A drift between the
// wake and the shared clause fails here instead of silently narrowing a reopen.
func TestCompletionWakeQueryComposesSharedReopenClause(t *testing.T) {
	t.Parallel()

	if !strings.Contains(reopenDeployableUnitCorrelationsForReposQuery, "last_requeue_reason = 'completion_wake'") {
		t.Fatal("completion wake query does not stamp the completion_wake reason through the shared clause")
	}
}

// Both wake arms compose the single scope replay floor text and lock their
// candidates in work_item_id C order (#8294 review F1/F2). A hand copy of
// the floor, or an unordered multi-row lock, fails here; the floor's live
// behavior is proven on Postgres.
func TestCompletionWakeQueriesComposeFloorAndOrderedLock(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"flag": completionWakeFlagQueryForDomain(
			string(reducercontract.DomainDeployableUnitCorrelation),
			"deployable_unit_reopen_fingerprints",
			reducercontract.DeployableUnitCorrelationLogicVersion),
		"reopen": reopenDeployableUnitCorrelationsForReposQuery,
	} {
		if !strings.Contains(query, backfill.ScopeReplayFloorCTE) {
			t.Errorf("%s arm does not compose backfill.ScopeReplayFloorCTE", name)
		}
		if !strings.Contains(query, backfill.ScopeReplayFloorJoins) {
			t.Errorf("%s arm does not compose backfill.ScopeReplayFloorJoins", name)
		}
		for _, want := range []string{
			"work_generation.status <> 'failed'",
			">= (floor.floor_ingested_at, floor.floor_generation_id)",
			`ORDER BY work.work_item_id COLLATE "C"`,
			"FOR UPDATE OF work",
			backfill.ResolvedInputFingerprintSQL("fingerprint.repo_ids"),
		} {
			if !strings.Contains(query, want) {
				t.Errorf("%s arm missing %q", name, want)
			}
		}
	}
}

// Lock contention (55P03/40P01) classifies retryable under
// CompletionWakeLockContentionFailureClass with ExpectedWait()=true; every
// other error passes through unchanged (#8294, #11875-D2).
func TestClassifyCompletionWakeError(t *testing.T) {
	t.Parallel()

	for _, code := range []string{"55P03", "40P01"} {
		err := classifyCompletionWakeError(&pgconn.PgError{Code: code})
		var contention CompletionWakeContentionError
		if !errors.As(err, &contention) || !contention.Retryable() {
			t.Fatalf("classify(%s) = %v, want retryable CompletionWakeContentionError", code, err)
		}
		if got := contention.FailureClass(); got != crossrepo.CompletionWakeLockContentionFailureClass {
			t.Fatalf("classify(%s) FailureClass() = %q, want %q", code, got, crossrepo.CompletionWakeLockContentionFailureClass)
		}
		if !contention.ExpectedWait() {
			t.Fatalf("classify(%s) ExpectedWait() = false, want true", code)
		}
		if contention.FailureDetails() == "" {
			t.Fatalf("classify(%s) FailureDetails() is empty", code)
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != code {
			t.Fatalf("classify(%s) lost the driver error: %v", code, err)
		}
	}
	plain := errors.New("boom")
	if got := classifyCompletionWakeError(plain); got != plain {
		t.Fatalf("classify(plain) = %v, want unchanged", got)
	}
}

type completionWakeExecStep struct {
	rows int64
	err  error
}

type fakeCompletionWakeBeginner struct {
	steps []completionWakeExecStep
	execs int
}

func (f *fakeCompletionWakeBeginner) Begin(context.Context) (db.Transaction, error) {
	return f, nil
}

func (f *fakeCompletionWakeBeginner) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	idx := f.execs
	f.execs++
	if idx < len(f.steps) {
		step := f.steps[idx]
		if step.err != nil {
			return nil, step.err
		}
		return fakeResultWithRowsAffected{rowsAffected: step.rows}, nil
	}
	return fakeResultWithRowsAffected{}, nil
}

func (f *fakeCompletionWakeBeginner) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("unexpected query")
}

func (f *fakeCompletionWakeBeginner) Commit() error   { return nil }
func (f *fakeCompletionWakeBeginner) Rollback() error { return nil }

// TestReopenDeployableUnitCorrelationsForReposRetriesContentionAndEmitsOutcome
// proves the #11875-D2 in-handler retry bound and outcome="contention" metric:
//   - Transient 55P03/40P01 clears within 2 retries without surfacing an error
//     and records outcome="contention" for each rolled-back attempt.
//   - Persistent 55P03 exhausts initial + 2 retries (3 total) and returns
//     CompletionWakeContentionError with outcome="contention" == 3 and error == 0.
//   - Non-contention errors do not retry and record outcome="error" == 1.
func TestReopenDeployableUnitCorrelationsForReposRetriesContentionAndEmitsOutcome(t *testing.T) {
	t.Parallel()

	t.Run("transient_contention_recovers_within_two_retries", func(t *testing.T) {
		t.Parallel()
		inst, reader := newDeltaUnionTestInstruments(t)
		database := &fakeCompletionWakeBeginner{
			steps: []completionWakeExecStep{
				{}, {err: &pgconn.PgError{Code: "55P03"}}, // DU attempt 1: flag fails 55P03
				{}, {}, {err: &pgconn.PgError{Code: "40P01"}}, // DU attempt 2: reopen fails 40P01
				{}, {rows: 1}, {rows: 2}, // DU attempt 3: succeeds
				{}, {}, {}, // WL: succeeds
				{}, {}, {}, // SC: succeeds
			},
		}
		store := NewRelationshipStore(database).WithInstruments(inst)
		woken, err := store.ReopenDeployableUnitCorrelationsForRepos(context.Background(), []string{"repo-a"})
		if err != nil {
			t.Fatalf("transient contention error = %v, want nil after retry recovery", err)
		}
		if woken.ReplayFlagged != 1 || woken.Reopened != 2 {
			t.Fatalf("woken = %+v, want {Reopened:2 ReplayFlagged:1}", woken)
		}
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("collect metrics: %v", err)
		}
		if got := completionWakeMetricValue(t, rm, "eshu_dp_reducer_completion_wake_total", "outcome", "contention"); got != 2 {
			t.Errorf("completion_wake{contention} = %d, want 2", got)
		}
		if got := completionWakeMetricValue(t, rm, "eshu_dp_reducer_completion_wake_total", "outcome", "reopened"); got != 1 {
			t.Errorf("completion_wake{reopened} = %d, want 1", got)
		}
		if got := completionWakeMetricValue(t, rm, "eshu_dp_reducer_completion_wake_total", "outcome", "noop"); got != 2 {
			t.Errorf("completion_wake{noop} = %d, want 2", got)
		}
		if got := completionWakeMetricValue(t, rm, "eshu_dp_reducer_completion_wake_total", "outcome", "error"); got != 0 {
			t.Errorf("completion_wake{error} = %d, want 0", got)
		}
	})

	t.Run("persistent_contention_caps_at_two_retries", func(t *testing.T) {
		t.Parallel()
		inst, reader := newDeltaUnionTestInstruments(t)
		database := &fakeCompletionWakeBeginner{
			steps: []completionWakeExecStep{
				{},
				{err: &pgconn.PgError{Code: "55P03"}},
				{},
				{err: &pgconn.PgError{Code: "55P03"}},
				{},
				{err: &pgconn.PgError{Code: "55P03"}},
			},
		}
		store := NewRelationshipStore(database).WithInstruments(inst)
		_, err := store.ReopenDeployableUnitCorrelationsForRepos(context.Background(), []string{"repo-a"})
		var contention CompletionWakeContentionError
		if !errors.As(err, &contention) {
			t.Fatalf("persistent contention error = %v, want CompletionWakeContentionError", err)
		}
		if got := database.execs; got != 6 {
			t.Fatalf("execs = %d, want 6 (3 attempts * 2 statements)", got)
		}
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("collect metrics: %v", err)
		}
		if got := completionWakeMetricValue(t, rm, "eshu_dp_reducer_completion_wake_total", "outcome", "contention"); got != 3 {
			t.Errorf("completion_wake{contention} = %d, want 3", got)
		}
		if got := completionWakeMetricValue(t, rm, "eshu_dp_reducer_completion_wake_total", "outcome", "error"); got != 0 {
			t.Errorf("completion_wake{error} = %d, want 0", got)
		}
	})

	t.Run("non_contention_error_does_not_retry", func(t *testing.T) {
		t.Parallel()
		inst, reader := newDeltaUnionTestInstruments(t)
		database := &fakeCompletionWakeBeginner{
			steps: []completionWakeExecStep{
				{}, {err: errors.New("connection reset")},
			},
		}
		store := NewRelationshipStore(database).WithInstruments(inst)
		_, err := store.ReopenDeployableUnitCorrelationsForRepos(context.Background(), []string{"repo-a"})
		if err == nil {
			t.Fatal("non-contention error = nil, want error")
		}
		if got := database.execs; got != 2 {
			t.Fatalf("execs = %d, want 2 (no retry on non-contention error)", got)
		}
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("collect metrics: %v", err)
		}
		if got := completionWakeMetricValue(t, rm, "eshu_dp_reducer_completion_wake_total", "outcome", "error"); got != 1 {
			t.Errorf("completion_wake{error} = %d, want 1", got)
		}
		if got := completionWakeMetricValue(t, rm, "eshu_dp_reducer_completion_wake_total", "outcome", "contention"); got != 0 {
			t.Errorf("completion_wake{contention} = %d, want 0", got)
		}
	})
}
