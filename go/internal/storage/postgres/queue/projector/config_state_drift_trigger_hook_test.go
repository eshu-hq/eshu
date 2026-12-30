// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// configStateDriftTriggerHookFake implements ExecQueryer + Beginner +
// Transaction (every surface ProjectorQueue.Ack needs) plus
// ConfigStateDriftTrigger, recording every ExecContext call, the Commit call,
// and every TriggerConfigStateDrift call (with its scope/generation
// arguments) into one shared, ordered log.
type configStateDriftTriggerHookFake struct {
	log         *[]string
	triggerArgs *[][2]string
	triggerErr  error
}

func (f configStateDriftTriggerHookFake) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	*f.log = append(*f.log, "exec")
	return projectorRowsAffectedResult{rowsAffected: 1}, nil
}

func (f configStateDriftTriggerHookFake) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if query == DeltaBaselineFenceQuery { // #7319 Ack fence read: no row keeps the existing path.
		return &recordingRows{}, nil
	}
	if query == reducerqueue.TerminalGenerationActiveWaitKeysQuery { // #11016 probe: no terminal waits parked here.
		return &recordingRows{}, nil
	}
	if strings.Contains(query, "reducer_waiting_items") { // #10876 wake: no waits parked here.
		return &waitingWakeCountRows{}, nil
	}
	return nil, errors.New("query not expected in this test")
}

func (f configStateDriftTriggerHookFake) Begin(context.Context) (db.Transaction, error) {
	return f, nil
}

func (f configStateDriftTriggerHookFake) Commit() error {
	*f.log = append(*f.log, "commit")
	return nil
}

func (f configStateDriftTriggerHookFake) Rollback() error {
	*f.log = append(*f.log, "rollback")
	return nil
}

func (f configStateDriftTriggerHookFake) TriggerConfigStateDrift(_ context.Context, scopeID, generationID string) error {
	*f.log = append(*f.log, "hook-trigger")
	*f.triggerArgs = append(*f.triggerArgs, [2]string{scopeID, generationID})
	return f.triggerErr
}

// TestProjectorQueueAckInvokesConfigStateDriftTriggerAfterCommitForStateSnapshotScope
// proves the runtime delta-trigger required by issue #5593: Ack on a
// state_snapshot:* scope calls the wired ConfigStateDriftTrigger with the
// exact scope/generation that just activated, strictly AFTER Ack's own
// transaction commits (mirroring the CrossplaneRedrive hook's ordering
// contract), and a trigger error is swallowed (logged, not returned) so it
// can never fail Ack -- the generation is already correctly activated by the
// time the hook runs.
func TestProjectorQueueAckInvokesConfigStateDriftTriggerAfterCommitForStateSnapshotScope(t *testing.T) {
	var log []string
	var triggerArgs [][2]string
	fake := configStateDriftTriggerHookFake{log: &log, triggerArgs: &triggerArgs, triggerErr: errors.New("injected trigger failure")}

	queue := ProjectorQueue{
		database:                fake,
		LeaseOwner:              "test-owner",
		LeaseDuration:           time.Minute,
		ConfigStateDriftTrigger: fake,
	}

	work := projector.ScopeGenerationWork{
		WorkItemID: "work-under-test",
		Scope:      scope.IngestionScope{ScopeID: "state_snapshot:s3:hash-1"},
		Generation: scope.ScopeGeneration{GenerationID: "terraform_state:state_snapshot:s3:hash-1:lineage-1:serial:2"},
	}

	if err := queue.Ack(context.Background(), work, runtime.Result{}); err != nil {
		t.Fatalf("expected Ack to swallow the trigger's error, got: %v", err)
	}

	if len(log) == 0 || log[len(log)-1] != "hook-trigger" {
		t.Fatalf("expected the hook's TriggerConfigStateDrift call to be the LAST event in the log, got %v", log)
	}
	commitIndex, triggerIndex := -1, -1
	for i, event := range log {
		if event == "commit" {
			commitIndex = i
		}
		if event == "hook-trigger" {
			triggerIndex = i
		}
	}
	if commitIndex == -1 || triggerIndex == -1 {
		t.Fatalf("expected both a commit and a hook-trigger event in the log, got %v", log)
	}
	if triggerIndex < commitIndex {
		t.Fatalf("expected hook-trigger (index %d) to occur AFTER commit (index %d), got %v", triggerIndex, commitIndex, log)
	}

	if len(triggerArgs) != 1 {
		t.Fatalf("expected exactly one TriggerConfigStateDrift call, got %d: %v", len(triggerArgs), triggerArgs)
	}
	if got, want := triggerArgs[0][0], work.Scope.ScopeID; got != want {
		t.Fatalf("trigger scope_id = %q, want %q", got, want)
	}
	if got, want := triggerArgs[0][1], work.Generation.GenerationID; got != want {
		t.Fatalf("trigger generation_id = %q, want %q", got, want)
	}
}

// TestProjectorQueueAckRecordsConfigStateDriftRuntimeTriggerFailureCounter
// proves the issue #5593 P1-2 fix: a TriggerConfigStateDrift error advances
// ConfigStateDriftRuntimeTriggerFailures{outcome="trigger_error"}, mirroring
// runCrossplaneRedriveHook's CrossplaneRedriveSweeps{outcome="sweep_error"}
// precedent, so a systematically failing trigger is visible on a dashboard
// instead of only in logs.
func TestProjectorQueueAckRecordsConfigStateDriftRuntimeTriggerFailureCounter(t *testing.T) {
	var log []string
	var triggerArgs [][2]string
	fake := configStateDriftTriggerHookFake{log: &log, triggerArgs: &triggerArgs, triggerErr: errors.New("injected trigger failure")}
	inst, reader := newEnqueueInstruments(t)

	queue := ProjectorQueue{
		database:                fake,
		LeaseOwner:              "test-owner",
		LeaseDuration:           time.Minute,
		ConfigStateDriftTrigger: fake,
		Instruments:             inst,
	}

	work := projector.ScopeGenerationWork{
		WorkItemID: "work-under-test",
		Scope:      scope.IngestionScope{ScopeID: "state_snapshot:s3:hash-1"},
		Generation: scope.ScopeGeneration{GenerationID: "gen-state-1"},
	}

	if err := queue.Ack(context.Background(), work, runtime.Result{}); err != nil {
		t.Fatalf("expected Ack to swallow the trigger's error, got: %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	metricName := "eshu_dp_config_state_drift_runtime_trigger_failures_total"
	if got, want := counterTotal(rm, metricName), int64(1); got != want {
		t.Fatalf("%s = %d, want %d", metricName, got, want)
	}
	assertCounterPresentWithLabels(t, rm, metricName, map[string]string{"outcome": "trigger_error"})
}

// TestProjectorQueueAckDoesNotRecordFailureCounterOnSuccessfulTrigger proves
// the failure counter stays at zero when TriggerConfigStateDrift succeeds --
// it is an error-outcome-only signal, not a general activity counter (that
// role belongs to CorrelationDriftIntentsEnqueued).
func TestProjectorQueueAckDoesNotRecordFailureCounterOnSuccessfulTrigger(t *testing.T) {
	var log []string
	var triggerArgs [][2]string
	fake := configStateDriftTriggerHookFake{log: &log, triggerArgs: &triggerArgs}
	inst, reader := newEnqueueInstruments(t)

	queue := ProjectorQueue{
		database:                fake,
		LeaseOwner:              "test-owner",
		LeaseDuration:           time.Minute,
		ConfigStateDriftTrigger: fake,
		Instruments:             inst,
	}

	work := projector.ScopeGenerationWork{
		WorkItemID: "work-under-test",
		Scope:      scope.IngestionScope{ScopeID: "state_snapshot:s3:hash-1"},
		Generation: scope.ScopeGeneration{GenerationID: "gen-state-1"},
	}

	if err := queue.Ack(context.Background(), work, runtime.Result{}); err != nil {
		t.Fatalf("Ack: %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got, want := counterTotal(rm, "eshu_dp_config_state_drift_runtime_trigger_failures_total"), int64(0); got != want {
		t.Fatalf("failure counter = %d, want %d on a successful trigger", got, want)
	}
}

// TestProjectorQueueAckSkipsConfigStateDriftTriggerForNonStateSnapshotScope
// proves the hook only fires for state_snapshot:* scopes -- every other scope
// kind (code repos, cloud inventory, etc.) activates through the exact same
// Ack path and must not pay for or trigger drift evaluation.
func TestProjectorQueueAckSkipsConfigStateDriftTriggerForNonStateSnapshotScope(t *testing.T) {
	var log []string
	var triggerArgs [][2]string
	fake := configStateDriftTriggerHookFake{log: &log, triggerArgs: &triggerArgs}

	queue := ProjectorQueue{
		database:                fake,
		LeaseOwner:              "test-owner",
		LeaseDuration:           time.Minute,
		ConfigStateDriftTrigger: fake,
	}

	work := projector.ScopeGenerationWork{
		WorkItemID: "work-under-test",
		Scope:      scope.IngestionScope{ScopeID: "repo:github.com/example/repo"},
		Generation: scope.ScopeGeneration{GenerationID: "gen-001"},
	}

	if err := queue.Ack(context.Background(), work, runtime.Result{}); err != nil {
		t.Fatalf("Ack: %v", err)
	}
	if len(triggerArgs) != 0 {
		t.Fatalf("expected no TriggerConfigStateDrift call for a non-state_snapshot scope, got %v", triggerArgs)
	}
}

// TestProjectorQueueAckRefusesConfigStateDriftTriggerWhenLeaseOwnerIsBootstrapIndex
// proves the issue #5593 bootstrap-wiring guard fix: "MUST NOT be wired on bootstrap-index's
// ProjectorQueue" is a runtime guard, not only a doc comment. Even when a
// future edit mistakenly sets ConfigStateDriftTrigger on the ProjectorQueue
// bootstrap-index constructs (LeaseOwner set to BootstrapIndexProjectorLeaseOwner,
// the SAME exported constant cmd/bootstrap-index/wiring.go passes to
// NewProjectorQueue), the hook must refuse to call it -- proving the Phase-1
// ordering race the doc comment describes cannot be reintroduced by a silent
// wiring accident. Asserts against the constant itself, not a re-typed
// string literal: a fifth independently authored copy of "bootstrap-index"
// here would defeat the whole point of exporting the constant -- this exact
// test exercises the guard's own runtime behavior, so it above all must not
// go stale against a rename (issue #5593 review finding).
func TestProjectorQueueAckRefusesConfigStateDriftTriggerWhenLeaseOwnerIsBootstrapIndex(t *testing.T) {
	var log []string
	var triggerArgs [][2]string
	fake := configStateDriftTriggerHookFake{log: &log, triggerArgs: &triggerArgs}
	inst, reader := newEnqueueInstruments(t)

	queue := ProjectorQueue{
		database: fake,
		// The SAME exported constant cmd/bootstrap-index/wiring.go passes to
		// projectorqueue.NewProjectorQueue -- not a re-typed literal, so a rename
		// of the constant's value cannot desync this test from the guard it
		// exercises.
		LeaseOwner:              BootstrapIndexProjectorLeaseOwner,
		LeaseDuration:           time.Minute,
		ConfigStateDriftTrigger: fake,
		Instruments:             inst,
	}

	work := projector.ScopeGenerationWork{
		WorkItemID: "work-under-test",
		Scope:      scope.IngestionScope{ScopeID: "state_snapshot:s3:hash-1"},
		Generation: scope.ScopeGeneration{GenerationID: "gen-state-1"},
	}

	if err := queue.Ack(context.Background(), work, runtime.Result{}); err != nil {
		t.Fatalf("Ack: %v", err)
	}

	if len(triggerArgs) != 0 {
		t.Fatalf("expected NO TriggerConfigStateDrift call when LeaseOwner is bootstrap-index, got %v", triggerArgs)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	metricName := "eshu_dp_config_state_drift_runtime_trigger_failures_total"
	if got, want := counterTotal(rm, metricName), int64(1); got != want {
		t.Fatalf("%s = %d, want %d", metricName, got, want)
	}
	assertCounterPresentWithLabels(t, rm, metricName, map[string]string{"outcome": "bootstrap_wiring_rejected"})
}

// TestProjectorQueueAckSkipsConfigStateDriftTriggerWhenNilTrigger proves the
// hook is a pure no-op (never panics, never adds latency) when
// ConfigStateDriftTrigger is unwired -- the default for every existing caller
// that predates this feature, including bootstrap-index which MUST NOT wire
// it (see RunConfigStateDriftTriggerHook's doc comment).
func TestProjectorQueueAckSkipsConfigStateDriftTriggerWhenNilTrigger(t *testing.T) {
	var log []string
	var triggerArgs [][2]string
	fake := configStateDriftTriggerHookFake{log: &log, triggerArgs: &triggerArgs}

	queue := ProjectorQueue{
		database:      fake,
		LeaseOwner:    "test-owner",
		LeaseDuration: time.Minute,
		// ConfigStateDriftTrigger intentionally left nil.
	}

	work := projector.ScopeGenerationWork{
		WorkItemID: "work-under-test",
		Scope:      scope.IngestionScope{ScopeID: "state_snapshot:s3:hash-1"},
		Generation: scope.ScopeGeneration{GenerationID: "gen-state-1"},
	}

	if err := queue.Ack(context.Background(), work, runtime.Result{}); err != nil {
		t.Fatalf("Ack: %v", err)
	}
	if len(triggerArgs) != 0 {
		t.Fatalf("expected no TriggerConfigStateDrift call when ConfigStateDriftTrigger is nil, got %v", triggerArgs)
	}
}

// repoReopenHookStubTrigger is a ConfigStateDriftTrigger plus
// ConfigStateDriftRepositoryTrigger with an injectable repository error for
// the #12248 Wave 2A hook tests. These tests call
// RunConfigStateDriftTriggerHook directly (the post-commit hook itself)
// instead of driving a full Ack, so the database double only ever sees the
// pending-marker statements under test.
type repoReopenHookStubTrigger struct {
	repoErr   error
	repoCalls [][2]string
}

func (s *repoReopenHookStubTrigger) TriggerConfigStateDrift(context.Context, string, string) error {
	return nil
}

func (s *repoReopenHookStubTrigger) TriggerConfigStateDriftForRepository(_ context.Context, scopeID, generationID string) error {
	s.repoCalls = append(s.repoCalls, [2]string{scopeID, generationID})
	return s.repoErr
}

func repoReopenHookWork() projector.ScopeGenerationWork {
	return projector.ScopeGenerationWork{
		WorkItemID: "work-repo-hook",
		Scope: scope.IngestionScope{
			ScopeID:   "repo:github.com/example/infra",
			ScopeKind: scope.KindRepository,
		},
		Generation: scope.ScopeGeneration{GenerationID: "repo-gen-5"},
	}
}

// TestRunConfigStateDriftTriggerHookRecordsPendingMarkerOnRepoFailure proves
// the #12248 Wave 2A hook contract: when the repository trigger fails, the
// hook records a durable pending marker for (scope_id, generation_id) so the
// catch-up sweep retries the reopen, while the hook itself still never fails.
func TestRunConfigStateDriftTriggerHookRecordsPendingMarkerOnRepoFailure(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	trigger := &repoReopenHookStubTrigger{repoErr: errors.New("injected reopen failure")}
	inst, reader := newEnqueueInstruments(t)
	queue := ProjectorQueue{
		database:                db,
		LeaseOwner:              "test-owner",
		ConfigStateDriftTrigger: trigger,
		Instruments:             inst,
	}

	work := repoReopenHookWork()
	queue.RunConfigStateDriftTriggerHook(context.Background(), work)

	if len(trigger.repoCalls) != 1 {
		t.Fatalf("repo trigger calls = %d, want 1", len(trigger.repoCalls))
	}
	if len(db.execs) != 1 {
		t.Fatalf("exec count = %d, want 1 (the pending-marker record)", len(db.execs))
	}
	record := db.execs[0]
	if !strings.Contains(record.query, "INSERT INTO config_state_drift_repo_reopen_pending") {
		t.Fatalf("record query = %q, want the pending-marker upsert", record.query)
	}
	if len(record.args) != 3 || record.args[0] != work.Scope.ScopeID || record.args[1] != work.Generation.GenerationID || record.args[2] != "injected reopen failure" {
		t.Fatalf("record args = %#v, want [scope generation cause]", record.args)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := counterByOutcome(rm, "eshu_dp_config_state_drift_runtime_trigger_failures_total", "trigger_error"); got != 1 {
		t.Fatalf("runtime trigger failures{outcome=trigger_error} = %d, want 1", got)
	}
}

// TestRunConfigStateDriftTriggerHookCountsPendingRecordFailure proves the
// hook stays non-failing when recording the pending marker itself fails,
// counting the double failure distinctly so it is visible on a dashboard
// instead of only in logs.
func TestRunConfigStateDriftTriggerHookCountsPendingRecordFailure(t *testing.T) {
	t.Parallel()

	recordErr := errors.New("marker table unavailable")
	db := &fakeExecQueryer{execErrors: []error{recordErr}}
	trigger := &repoReopenHookStubTrigger{repoErr: errors.New("injected reopen failure")}
	inst, reader := newEnqueueInstruments(t)
	queue := ProjectorQueue{
		database:                db,
		LeaseOwner:              "test-owner",
		ConfigStateDriftTrigger: trigger,
		Instruments:             inst,
	}

	queue.RunConfigStateDriftTriggerHook(context.Background(), repoReopenHookWork())

	if len(db.execs) != 1 {
		t.Fatalf("exec count = %d, want 1 (the attempted record)", len(db.execs))
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	metricName := "eshu_dp_config_state_drift_runtime_trigger_failures_total"
	if got := counterByOutcome(rm, metricName, "trigger_error"); got != 1 {
		t.Fatalf("%s{outcome=trigger_error} = %d, want 1", metricName, got)
	}
	if got := counterByOutcome(rm, metricName, "pending_record_error"); got != 1 {
		t.Fatalf("%s{outcome=pending_record_error} = %d, want 1", metricName, got)
	}
}

// TestRunConfigStateDriftTriggerHookClearsPendingMarkerOnRepoSuccess proves a
// later fresh Ack whose repository trigger succeeds clears any matching
// pending marker, so the sweep never retries a reopen that already landed.
func TestRunConfigStateDriftTriggerHookClearsPendingMarkerOnRepoSuccess(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	trigger := &repoReopenHookStubTrigger{}
	inst, reader := newEnqueueInstruments(t)
	queue := ProjectorQueue{
		database:                db,
		LeaseOwner:              "test-owner",
		ConfigStateDriftTrigger: trigger,
		Instruments:             inst,
	}

	work := repoReopenHookWork()
	queue.RunConfigStateDriftTriggerHook(context.Background(), work)

	if len(db.execs) != 1 {
		t.Fatalf("exec count = %d, want 1 (the pending-marker clear)", len(db.execs))
	}
	clear := db.execs[0]
	if !strings.Contains(clear.query, "DELETE FROM config_state_drift_repo_reopen_pending") {
		t.Fatalf("clear query = %q, want the pending-marker delete", clear.query)
	}
	if len(clear.args) != 2 || clear.args[0] != work.Scope.ScopeID || clear.args[1] != work.Generation.GenerationID {
		t.Fatalf("clear args = %#v, want [scope generation]", clear.args)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := counterTotal(rm, "eshu_dp_config_state_drift_runtime_trigger_failures_total"); got != 0 {
		t.Fatalf("failure counter = %d, want 0 on a successful trigger with a clean clear", got)
	}
}

// TestRunConfigStateDriftTriggerHookCountsPendingClearFailure proves a clear
// failure after a successful trigger is counted distinctly and stays
// non-failing: the marker row survives and the sweep retries the idempotent
// trigger, which clears it on success.
func TestRunConfigStateDriftTriggerHookCountsPendingClearFailure(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{execErrors: []error{errors.New("clear boom")}}
	trigger := &repoReopenHookStubTrigger{}
	inst, reader := newEnqueueInstruments(t)
	queue := ProjectorQueue{
		database:                db,
		LeaseOwner:              "test-owner",
		ConfigStateDriftTrigger: trigger,
		Instruments:             inst,
	}

	queue.RunConfigStateDriftTriggerHook(context.Background(), repoReopenHookWork())

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := counterByOutcome(rm, "eshu_dp_config_state_drift_runtime_trigger_failures_total", "pending_clear_error"); got != 1 {
		t.Fatalf("pending_clear_error count = %d, want 1", got)
	}
}

// TestRunConfigStateDriftTriggerHookSkipsPendingMarkerWhenTriggerLacksRepoExtension
// proves the hook touches no pending-marker state when the wired trigger
// does not implement ConfigStateDriftRepositoryTrigger.
func TestRunConfigStateDriftTriggerHookSkipsPendingMarkerWhenTriggerLacksRepoExtension(t *testing.T) {
	t.Parallel()

	var log []string
	var triggerArgs [][2]string
	plain := configStateDriftTriggerHookFake{log: &log, triggerArgs: &triggerArgs}
	db := &fakeExecQueryer{}
	queue := ProjectorQueue{
		database:                db,
		LeaseOwner:              "test-owner",
		ConfigStateDriftTrigger: plain,
	}

	queue.RunConfigStateDriftTriggerHook(context.Background(), repoReopenHookWork())

	if len(db.execs) != 0 || len(db.queries) != 0 {
		t.Fatalf("execs = %d, queries = %d, want no pending-marker statements", len(db.execs), len(db.queries))
	}
}

// TestRunConfigStateDriftTriggerHookRecordsPendingWithoutInstruments proves
// the record path needs no telemetry wiring: an unwired queue still records
// the marker instead of panicking.
func TestRunConfigStateDriftTriggerHookRecordsPendingWithoutInstruments(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	trigger := &repoReopenHookStubTrigger{repoErr: errors.New("injected reopen failure")}
	queue := ProjectorQueue{
		database:                db,
		LeaseOwner:              "test-owner",
		ConfigStateDriftTrigger: trigger,
	}

	queue.RunConfigStateDriftTriggerHook(context.Background(), repoReopenHookWork())

	if len(db.execs) != 1 {
		t.Fatalf("exec count = %d, want 1 (the pending-marker record)", len(db.execs))
	}
}

// TestRunConfigStateDriftTriggerHookToleratesPartialInstrumentsOnMarkerErrors
// proves both record-error and clear-error helpers guard against a non-nil
// Instruments struct whose ConfigStateDriftRuntimeTriggerFailures counter is
// nil without panicking.
func TestRunConfigStateDriftTriggerHookToleratesPartialInstrumentsOnMarkerErrors(t *testing.T) {
	t.Parallel()

	recordDB := &fakeExecQueryer{execErrors: []error{errors.New("record boom")}}
	recordQueue := ProjectorQueue{
		database:                recordDB,
		LeaseOwner:              "test-owner",
		ConfigStateDriftTrigger: &repoReopenHookStubTrigger{repoErr: errors.New("trigger boom")},
		Instruments:             &telemetry.Instruments{},
	}
	recordQueue.RunConfigStateDriftTriggerHook(context.Background(), repoReopenHookWork())
	if len(recordDB.execs) != 1 {
		t.Fatalf("record exec count = %d, want 1", len(recordDB.execs))
	}

	clearDB := &fakeExecQueryer{execErrors: []error{errors.New("clear boom")}}
	clearQueue := ProjectorQueue{
		database:                clearDB,
		LeaseOwner:              "test-owner",
		ConfigStateDriftTrigger: &repoReopenHookStubTrigger{},
		Instruments:             &telemetry.Instruments{},
	}
	clearQueue.RunConfigStateDriftTriggerHook(context.Background(), repoReopenHookWork())
	if len(clearDB.execs) != 1 {
		t.Fatalf("clear exec count = %d, want 1", len(clearDB.execs))
	}
}
