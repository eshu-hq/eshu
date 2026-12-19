// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type activeStateSnapshotListCall struct {
	afterScopeID string
	limit        int
}

type fakeActiveStateSnapshotScopeLister struct {
	mu     sync.Mutex
	scopes []PendingConfigStateDriftScope
	err    error
	calls  []activeStateSnapshotListCall
}

func (f *fakeActiveStateSnapshotScopeLister) ListActiveStateSnapshotScopes(_ context.Context, afterScopeID string, limit int) ([]PendingConfigStateDriftScope, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, activeStateSnapshotListCall{afterScopeID: afterScopeID, limit: limit})
	if f.err != nil {
		return nil, f.err
	}
	var page []PendingConfigStateDriftScope
	for _, s := range f.scopes {
		if s.ScopeID > afterScopeID {
			page = append(page, s)
			if limit > 0 && len(page) == limit {
				break
			}
		}
	}
	return page, nil
}

type fakeCatchUpIntentWriter struct {
	mu     sync.Mutex
	got    []runtime.ReducerIntent
	calls  int
	result runtime.IntentResult
	err    error
}

func (f *fakeCatchUpIntentWriter) Enqueue(_ context.Context, intents []runtime.ReducerIntent) (runtime.IntentResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.got = intents
	if f.err != nil {
		return runtime.IntentResult{}, f.err
	}
	return f.result, nil
}

// TestConfigStateDriftCatchUpSweeperRunOnceEnqueuesOneIntentPerActiveScope
// proves the issue #5593 P1-1 sweeper builds the same reducer intent shape
// (domain, reason, source_system) the other two config_state_drift producers
// use, for every scope the lister returns, and returns the DB's actual
// insertion count (not len(scopes)) as its own result.
func TestConfigStateDriftCatchUpSweeperRunOnceEnqueuesOneIntentPerActiveScope(t *testing.T) {
	t.Parallel()

	lister := &fakeActiveStateSnapshotScopeLister{scopes: []PendingConfigStateDriftScope{
		{ScopeID: "state_snapshot:s3:hash-1", GenerationID: "gen-state-1"},
		{ScopeID: "state_snapshot:s3:hash-2", GenerationID: "gen-state-2"},
	}}
	writer := &fakeCatchUpIntentWriter{result: runtime.IntentResult{Count: 2}}
	sweeper := ConfigStateDriftCatchUpSweeper{Active: lister, Intents: writer}

	got, err := sweeper.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v, want nil", err)
	}
	if got != 2 {
		t.Fatalf("RunOnce() = %d, want 2", got)
	}
	if len(writer.got) != 2 {
		t.Fatalf("Enqueue() called with %d intents, want 2", len(writer.got))
	}
	for i, intent := range writer.got {
		if intent.Domain != reducer.DomainConfigStateDrift {
			t.Fatalf("intent[%d].Domain = %q, want %q", i, intent.Domain, reducer.DomainConfigStateDrift)
		}
		if intent.Reason != configStateDriftCatchUpReason {
			t.Fatalf("intent[%d].Reason = %q, want %q", i, intent.Reason, configStateDriftCatchUpReason)
		}
		if intent.SourceSystem != configStateDriftCatchUpSourceSystem {
			t.Fatalf("intent[%d].SourceSystem = %q, want %q", i, intent.SourceSystem, configStateDriftCatchUpSourceSystem)
		}
	}
	if writer.got[0].ScopeID != "state_snapshot:s3:hash-1" || writer.got[0].GenerationID != "gen-state-1" {
		t.Fatalf("intent[0] = %#v, want scope/generation from the lister", writer.got[0])
	}
}

// TestConfigStateDriftCatchUpSweeperRunOnceIsNoOpWhenNoActiveScopes proves the
// sweeper never calls Enqueue with an empty slice.
func TestConfigStateDriftCatchUpSweeperRunOnceIsNoOpWhenNoActiveScopes(t *testing.T) {
	t.Parallel()

	lister := &fakeActiveStateSnapshotScopeLister{}
	writer := &fakeCatchUpIntentWriter{}
	sweeper := ConfigStateDriftCatchUpSweeper{Active: lister, Intents: writer}

	got, err := sweeper.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v, want nil", err)
	}
	if got != 0 {
		t.Fatalf("RunOnce() = %d, want 0", got)
	}
	if writer.got != nil {
		t.Fatalf("Enqueue() called with %#v, want no call", writer.got)
	}
}

// TestConfigStateDriftCatchUpSweeperRunOnceUsesConfiguredLimit proves Limit
// (and its default) reach the lister so a large corpus cannot turn every tick
// into an unbounded scan.
func TestConfigStateDriftCatchUpSweeperRunOnceUsesConfiguredLimit(t *testing.T) {
	t.Parallel()

	lister := &fakeActiveStateSnapshotScopeLister{}
	writer := &fakeCatchUpIntentWriter{}

	defaultSweeper := ConfigStateDriftCatchUpSweeper{Active: lister, Intents: writer}
	if _, err := defaultSweeper.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v, want nil", err)
	}

	customSweeper := ConfigStateDriftCatchUpSweeper{Active: lister, Intents: writer, Limit: 42}
	if _, err := customSweeper.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v, want nil", err)
	}

	if len(lister.calls) != 2 {
		t.Fatalf("lister called %d times, want 2", len(lister.calls))
	}
	if lister.calls[0].limit != defaultConfigStateDriftCatchUpLimit || lister.calls[0].afterScopeID != "" {
		t.Fatalf("default call = %+v, want {afterScopeID:\"\" limit:%d}", lister.calls[0], defaultConfigStateDriftCatchUpLimit)
	}
	if lister.calls[1].limit != 42 || lister.calls[1].afterScopeID != "" {
		t.Fatalf("custom call = %+v, want {afterScopeID:\"\" limit:42}", lister.calls[1])
	}
}

// TestConfigStateDriftCatchUpSweeperRunOnceSurfacesListerError proves a
// lister failure is returned, not swallowed.
func TestConfigStateDriftCatchUpSweeperRunOnceSurfacesListerError(t *testing.T) {
	t.Parallel()

	lister := &fakeActiveStateSnapshotScopeLister{err: errors.New("db unavailable")}
	sweeper := ConfigStateDriftCatchUpSweeper{Active: lister, Intents: &fakeCatchUpIntentWriter{}}

	if _, err := sweeper.RunOnce(context.Background()); err == nil {
		t.Fatal("RunOnce() error = nil, want non-nil")
	}
}

// TestConfigStateDriftCatchUpSweeperRunOnceSurfacesEnqueueError proves an
// Enqueue failure is returned, not swallowed.
func TestConfigStateDriftCatchUpSweeperRunOnceSurfacesEnqueueError(t *testing.T) {
	t.Parallel()

	lister := &fakeActiveStateSnapshotScopeLister{scopes: []PendingConfigStateDriftScope{
		{ScopeID: "state_snapshot:s3:hash-1", GenerationID: "gen-state-1"},
	}}
	writer := &fakeCatchUpIntentWriter{err: errors.New("enqueue boom")}
	sweeper := ConfigStateDriftCatchUpSweeper{Active: lister, Intents: writer}

	if _, err := sweeper.RunOnce(context.Background()); err == nil {
		t.Fatal("RunOnce() error = nil, want non-nil")
	}
}

// TestConfigStateDriftCatchUpSweeperRunOnceIsNilSafe proves the sweeper is a
// pure no-op (never panics) when either dependency is unwired.
func TestConfigStateDriftCatchUpSweeperRunOnceIsNilSafe(t *testing.T) {
	t.Parallel()

	var sweeper ConfigStateDriftCatchUpSweeper
	got, err := sweeper.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v, want nil", err)
	}
	if got != 0 {
		t.Fatalf("RunOnce() = %d, want 0", got)
	}
}

// TestConfigStateDriftCatchUpSweeperRunOnceRecordsEnqueueCounterByActualCount
// proves the sweeper's own CorrelationDriftIntentsEnqueued contribution uses
// the DB's actual insertion count (IntentResult.Count), labeled with
// source=reducer_catch_up_sweep, and stays silent when Instruments is nil.
func TestConfigStateDriftCatchUpSweeperRunOnceRecordsEnqueueCounterByActualCount(t *testing.T) {
	t.Parallel()

	reader := metric.NewManualReader()
	meter := metric.NewMeterProvider(metric.WithReader(reader)).Meter("test")
	inst, err := telemetry.NewInstruments(meter)
	if err != nil {
		t.Fatalf("telemetry.NewInstruments() error = %v", err)
	}

	lister := &fakeActiveStateSnapshotScopeLister{scopes: []PendingConfigStateDriftScope{
		{ScopeID: "state_snapshot:s3:hash-1", GenerationID: "gen-state-1"},
		{ScopeID: "state_snapshot:s3:hash-2", GenerationID: "gen-state-2"},
	}}
	// Only 1 of the 2 attempted rows was actually inserted -- the other was
	// already enqueued by one of the other two producers.
	writer := &fakeCatchUpIntentWriter{result: runtime.IntentResult{Count: 1}}
	sweeper := ConfigStateDriftCatchUpSweeper{Active: lister, Intents: writer, Instruments: inst}

	if _, err := sweeper.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v, want nil", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	metricName := "eshu_dp_correlation_drift_intents_enqueued_total"
	found := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != metricName {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				source, _ := dp.Attributes.Value(attribute.Key("source"))
				if source.AsString() == "reducer_catch_up_sweep" {
					found = true
					if dp.Value != 1 {
						t.Fatalf("%s{source=reducer_catch_up_sweep} = %d, want 1 (2 attempted, 1 actually inserted)", metricName, dp.Value)
					}
				}
			}
		}
	}
	if !found {
		t.Fatalf("%s{source=reducer_catch_up_sweep} series not found", metricName)
	}
}

// TestConfigStateDriftCatchUpSweeperSweepsPastFirstPageAcrossTicks proves
// issue #12322: when more active scopes exist than the per-tick Limit,
// repeated ticks advance the keyset cursor past page 1, cover the entire set,
// and wrap the cursor back to "" after a short final page so the next tick
// starts a fresh cycle.
func TestConfigStateDriftCatchUpSweeperSweepsPastFirstPageAcrossTicks(t *testing.T) {
	t.Parallel()

	allScopes := []PendingConfigStateDriftScope{
		{ScopeID: "state_snapshot:s3:hash-1", GenerationID: "gen-1"},
		{ScopeID: "state_snapshot:s3:hash-2", GenerationID: "gen-2"},
		{ScopeID: "state_snapshot:s3:hash-3", GenerationID: "gen-3"},
		{ScopeID: "state_snapshot:s3:hash-4", GenerationID: "gen-4"},
		{ScopeID: "state_snapshot:s3:hash-5", GenerationID: "gen-5"},
	}
	lister := &fakeActiveStateSnapshotScopeLister{scopes: allScopes}
	writer := &fakeCatchUpIntentWriter{result: runtime.IntentResult{Count: 1}}
	sweeper := &ConfigStateDriftCatchUpSweeper{Active: lister, Intents: writer, Limit: 2}

	wantPages := [][]string{
		{"state_snapshot:s3:hash-1", "state_snapshot:s3:hash-2"},
		{"state_snapshot:s3:hash-3", "state_snapshot:s3:hash-4"},
		{"state_snapshot:s3:hash-5"},
		{"state_snapshot:s3:hash-1", "state_snapshot:s3:hash-2"}, // wrapped after short page
	}
	wantCursors := []string{
		"",
		"state_snapshot:s3:hash-2",
		"state_snapshot:s3:hash-4",
		"",
	}

	for tick, wantPage := range wantPages {
		if _, err := sweeper.RunOnce(context.Background()); err != nil {
			t.Fatalf("tick %d RunOnce() error = %v, want nil", tick+1, err)
		}
		if len(writer.got) != len(wantPage) {
			t.Fatalf("tick %d enqueued %d intents, want %d (%v)", tick+1, len(writer.got), len(wantPage), wantPage)
		}
		for i, wantID := range wantPage {
			if writer.got[i].ScopeID != wantID {
				t.Fatalf("tick %d intent[%d].ScopeID = %q, want %q", tick+1, i, writer.got[i].ScopeID, wantID)
			}
		}
	}
	if len(lister.calls) != len(wantCursors) {
		t.Fatalf("lister calls = %d, want %d", len(lister.calls), len(wantCursors))
	}
	for i, wantCursor := range wantCursors {
		if lister.calls[i].afterScopeID != wantCursor {
			t.Fatalf("call[%d].afterScopeID = %q, want %q", i, lister.calls[i].afterScopeID, wantCursor)
		}
	}
}

// TestConfigStateDriftCatchUpSweeperWrapsCursorOnEmptyTailPage proves that
// when the active scope count is an exact multiple of Limit, the empty tail
// page resets the cursor back to "" without calling Enqueue so the next tick
// starts a fresh cycle from the beginning.
func TestConfigStateDriftCatchUpSweeperWrapsCursorOnEmptyTailPage(t *testing.T) {
	t.Parallel()

	allScopes := []PendingConfigStateDriftScope{
		{ScopeID: "state_snapshot:s3:hash-1", GenerationID: "gen-1"},
		{ScopeID: "state_snapshot:s3:hash-2", GenerationID: "gen-2"},
		{ScopeID: "state_snapshot:s3:hash-3", GenerationID: "gen-3"},
		{ScopeID: "state_snapshot:s3:hash-4", GenerationID: "gen-4"},
	}
	lister := &fakeActiveStateSnapshotScopeLister{scopes: allScopes}
	writer := &fakeCatchUpIntentWriter{result: runtime.IntentResult{Count: 2}}
	sweeper := &ConfigStateDriftCatchUpSweeper{Active: lister, Intents: writer, Limit: 2}

	// Tick 1: [1, 2], Tick 2: [3, 4], Tick 3: [] (wrap), Tick 4: [1, 2].
	for tick := 1; tick <= 4; tick++ {
		got, err := sweeper.RunOnce(context.Background())
		if err != nil {
			t.Fatalf("tick %d RunOnce() error = %v, want nil", tick, err)
		}
		if tick == 3 && got != 0 {
			t.Fatalf("tick 3 (empty tail) RunOnce() = %d, want 0", got)
		}
	}
	if writer.calls != 3 {
		t.Fatalf("Enqueue calls = %d, want 3 (empty tail page must not call Enqueue)", writer.calls)
	}
	wantCursors := []string{"", "state_snapshot:s3:hash-2", "state_snapshot:s3:hash-4", ""}
	for i, wantCursor := range wantCursors {
		if lister.calls[i].afterScopeID != wantCursor {
			t.Fatalf("call[%d].afterScopeID = %q, want %q", i, lister.calls[i].afterScopeID, wantCursor)
		}
	}
	if len(writer.got) != 2 || writer.got[0].ScopeID != "state_snapshot:s3:hash-1" {
		t.Fatalf("tick 4 enqueued %#v, want wrap back to hash-1, hash-2", writer.got)
	}
}

// TestConfigStateDriftCatchUpSweeperDoesNotAdvanceCursorOnError proves that
// neither a lister failure nor an enqueue failure advances the cursor, so the
// next tick retries the exact same page and wraps the underlying errors.
func TestConfigStateDriftCatchUpSweeperDoesNotAdvanceCursorOnError(t *testing.T) {
	t.Parallel()

	allScopes := []PendingConfigStateDriftScope{
		{ScopeID: "state_snapshot:s3:hash-1", GenerationID: "gen-1"},
		{ScopeID: "state_snapshot:s3:hash-2", GenerationID: "gen-2"},
		{ScopeID: "state_snapshot:s3:hash-3", GenerationID: "gen-3"},
		{ScopeID: "state_snapshot:s3:hash-4", GenerationID: "gen-4"},
	}
	lister := &fakeActiveStateSnapshotScopeLister{scopes: allScopes}
	writer := &fakeCatchUpIntentWriter{result: runtime.IntentResult{Count: 2}}
	sweeper := &ConfigStateDriftCatchUpSweeper{Active: lister, Intents: writer, Limit: 2}

	// Tick 1 succeeds and advances cursor to hash-2.
	if _, err := sweeper.RunOnce(context.Background()); err != nil {
		t.Fatalf("tick 1 RunOnce() error = %v, want nil", err)
	}

	// Tick 2 fails in lister: cursor must stay at hash-2.
	listErr := errors.New("db list timeout")
	lister.err = listErr
	if _, err := sweeper.RunOnce(context.Background()); !errors.Is(err, listErr) {
		t.Fatalf("tick 2 error = %v, want wrapped %v", err, listErr)
	}
	lister.err = nil

	// Tick 3 fails in Enqueue: cursor must STILL stay at hash-2.
	enqueueErr := errors.New("db enqueue timeout")
	writer.err = enqueueErr
	if _, err := sweeper.RunOnce(context.Background()); !errors.Is(err, enqueueErr) {
		t.Fatalf("tick 3 error = %v, want wrapped %v", err, enqueueErr)
	}
	writer.err = nil

	// Tick 4 retries from hash-2 and sweeps hash-3, hash-4.
	if _, err := sweeper.RunOnce(context.Background()); err != nil {
		t.Fatalf("tick 4 RunOnce() error = %v, want nil", err)
	}
	wantCursors := []string{"", "state_snapshot:s3:hash-2", "state_snapshot:s3:hash-2", "state_snapshot:s3:hash-2"}
	if len(lister.calls) != len(wantCursors) {
		t.Fatalf("lister calls = %d, want %d", len(lister.calls), len(wantCursors))
	}
	for i, wantCursor := range wantCursors {
		if lister.calls[i].afterScopeID != wantCursor {
			t.Fatalf("call[%d].afterScopeID = %q, want %q", i, lister.calls[i].afterScopeID, wantCursor)
		}
	}
	if len(writer.got) != 2 || writer.got[0].ScopeID != "state_snapshot:s3:hash-3" || writer.got[1].ScopeID != "state_snapshot:s3:hash-4" {
		t.Fatalf("tick 4 enqueued %#v, want [hash-3, hash-4]", writer.got)
	}
}

// TestConfigStateDriftCatchUpSweeperConcurrentRunOnceNoRace proves concurrent
// RunOnce calls safely share the keyset cursor without data races.
func TestConfigStateDriftCatchUpSweeperConcurrentRunOnceNoRace(t *testing.T) {
	t.Parallel()

	allScopes := []PendingConfigStateDriftScope{
		{ScopeID: "state_snapshot:s3:hash-1", GenerationID: "gen-1"},
		{ScopeID: "state_snapshot:s3:hash-2", GenerationID: "gen-2"},
		{ScopeID: "state_snapshot:s3:hash-3", GenerationID: "gen-3"},
	}
	sweeper := &ConfigStateDriftCatchUpSweeper{
		Active:  &fakeActiveStateSnapshotScopeLister{scopes: allScopes},
		Intents: &fakeCatchUpIntentWriter{result: runtime.IntentResult{Count: 1}},
		Limit:   2,
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 5 {
				if _, err := sweeper.RunOnce(context.Background()); err != nil {
					t.Errorf("concurrent RunOnce() error = %v", err)
				}
			}
		}()
	}
	wg.Wait()
}

// TestConfigStateDriftCatchUpSweeperNilGuardsAndCursorWrapLogs kills the four
// Go mutation survivors on nil-receiver/nil-field guards and cursor_wrapped
// structured sweep logs (#12322).
func TestConfigStateDriftCatchUpSweeperNilGuardsAndCursorWrapLogs(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	var nilSweeper *ConfigStateDriftCatchUpSweeper
	if n, err := nilSweeper.RunOnce(ctx); err != nil || n != 0 {
		t.Fatalf("nil sweeper RunOnce() = (%d, %v), want (0, nil)", n, err)
	}
	if n, err := (&ConfigStateDriftCatchUpSweeper{
		Intents: &fakeCatchUpIntentWriter{},
	}).RunOnce(ctx); err != nil || n != 0 {
		t.Fatalf("nil Active RunOnce() = (%d, %v), want (0, nil)", n, err)
	}
	if n, err := (&ConfigStateDriftCatchUpSweeper{
		Active: &fakeActiveStateSnapshotScopeLister{},
	}).RunOnce(ctx); err != nil || n != 0 {
		t.Fatalf("nil Intents RunOnce() = (%d, %v), want (0, nil)", n, err)
	}

	// Initial empty page (afterScopeID == "") must not emit a completion log.
	var initialEmptyBuf bytes.Buffer
	emptySweeper := &ConfigStateDriftCatchUpSweeper{
		Active:  &fakeActiveStateSnapshotScopeLister{},
		Intents: &fakeCatchUpIntentWriter{},
		Limit:   2,
		Logger:  slog.New(slog.NewTextHandler(&initialEmptyBuf, nil)),
	}
	if n, err := emptySweeper.RunOnce(ctx); err != nil || n != 0 {
		t.Fatalf("initial empty RunOnce() = (%d, %v), want (0, nil)", n, err)
	}
	if initialEmptyBuf.Len() != 0 {
		t.Fatalf("initial empty tick logged unexpectedly: %s", initialEmptyBuf.String())
	}

	// Exact-multiple sweep: tick 1 (full page -> cursor_wrapped=false),
	// tick 2 (empty tail with afterScopeID != "" -> logs cursor_wrapped=true).
	var sweepBuf bytes.Buffer
	pagedSweeper := &ConfigStateDriftCatchUpSweeper{
		Active: &fakeActiveStateSnapshotScopeLister{scopes: []PendingConfigStateDriftScope{
			{ScopeID: "state_snapshot:s3:hash-1", GenerationID: "gen-1"},
			{ScopeID: "state_snapshot:s3:hash-2", GenerationID: "gen-2"},
		}},
		Intents: &fakeCatchUpIntentWriter{result: runtime.IntentResult{Count: 1}},
		Limit:   2,
		Logger:  slog.New(slog.NewTextHandler(&sweepBuf, nil)),
	}
	if _, err := pagedSweeper.RunOnce(ctx); err != nil {
		t.Fatalf("tick 1 RunOnce() error = %v", err)
	}
	if got := sweepBuf.String(); !strings.Contains(got, "cursor_wrapped=false") {
		t.Fatalf("full page log = %q, want cursor_wrapped=false", got)
	}
	sweepBuf.Reset()
	if _, err := pagedSweeper.RunOnce(ctx); err != nil {
		t.Fatalf("tick 2 RunOnce() error = %v", err)
	}
	if got := sweepBuf.String(); !strings.Contains(got, "cursor_wrapped=true") ||
		!strings.Contains(got, "after_scope_id=state_snapshot:s3:hash-2") {
		t.Fatalf("empty wrap log = %q, want cursor_wrapped=true and after_scope_id=state_snapshot:s3:hash-2", got)
	}
}

// fakePendingRepoReopenDrainer records DrainPendingRepoReopens calls for the
// #12248 Wave 2A drain tests.
type fakePendingRepoReopenDrainer struct {
	mu     sync.Mutex
	limits []int
	calls  int
	counts PendingRepoReopenDrainCounts
	err    error
}

func (f *fakePendingRepoReopenDrainer) DrainPendingRepoReopens(_ context.Context, limit int) (PendingRepoReopenDrainCounts, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.limits = append(f.limits, limit)
	return f.counts, f.err
}

// TestConfigStateDriftCatchUpSweeperRunOnceDrainsPendingRepoReopens proves
// the #12248 Wave 2A drain: after the state_snapshot page, RunOnce drains
// due pending repo reopen markers through the wired drainer with the same
// bounded limit, returns the state page's own count, and logs the structured
// drain counts.
func TestConfigStateDriftCatchUpSweeperRunOnceDrainsPendingRepoReopens(t *testing.T) {
	t.Parallel()

	lister := &fakeActiveStateSnapshotScopeLister{scopes: []PendingConfigStateDriftScope{
		{ScopeID: "state_snapshot:s3:hash-1", GenerationID: "gen-1"},
	}}
	writer := &fakeCatchUpIntentWriter{result: runtime.IntentResult{Count: 1}}
	drainer := &fakePendingRepoReopenDrainer{counts: PendingRepoReopenDrainCounts{Claimed: 3, Recovered: 2, Failed: 1}}
	var buf bytes.Buffer
	sweeper := &ConfigStateDriftCatchUpSweeper{
		Active:             lister,
		Intents:            writer,
		Limit:              42,
		PendingRepoReopens: drainer,
		Logger:             slog.New(slog.NewTextHandler(&buf, nil)),
	}

	got, err := sweeper.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v, want nil", err)
	}
	if got != 1 {
		t.Fatalf("RunOnce() = %d, want 1 (the state page's own count)", got)
	}
	if drainer.calls != 1 {
		t.Fatalf("drain calls = %d, want 1", drainer.calls)
	}
	if len(drainer.limits) != 1 || drainer.limits[0] != 42 {
		t.Fatalf("drain limits = %v, want [42]", drainer.limits)
	}
	logged := buf.String()
	for _, want := range []string{
		"pending_reopens_claimed=3",
		"pending_reopens_recovered=2",
		"pending_reopens_failed=1",
		"pending_reopens_superseded=0",
	} {
		if !strings.Contains(logged, want) {
			t.Fatalf("drain log = %q, want substring %q", logged, want)
		}
	}
}

// TestConfigStateDriftCatchUpSweeperRunOncePendingReopenDrainIsBestEffort
// proves a drain failure is logged with its partial counts and never fails
// the tick: RunOnce still returns the state page's result, and the pending
// rows keep their backed-off retries for the next tick.
func TestConfigStateDriftCatchUpSweeperRunOncePendingReopenDrainIsBestEffort(t *testing.T) {
	t.Parallel()

	drainErr := errors.New("claim boom")
	lister := &fakeActiveStateSnapshotScopeLister{scopes: []PendingConfigStateDriftScope{
		{ScopeID: "state_snapshot:s3:hash-1", GenerationID: "gen-1"},
	}}
	writer := &fakeCatchUpIntentWriter{result: runtime.IntentResult{Count: 1}}
	var buf bytes.Buffer
	sweeper := &ConfigStateDriftCatchUpSweeper{
		Active:             lister,
		Intents:            writer,
		PendingRepoReopens: &fakePendingRepoReopenDrainer{err: drainErr},
		Logger:             slog.New(slog.NewTextHandler(&buf, nil)),
	}

	got, err := sweeper.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v, want nil (drain failure must not fail the tick)", err)
	}
	if got != 1 {
		t.Fatalf("RunOnce() = %d, want 1", got)
	}
	if logged := buf.String(); !strings.Contains(logged, "pending repo reopen drain failed") {
		t.Fatalf("drain log = %q, want the drain failure line", logged)
	}
}

// TestConfigStateDriftCatchUpSweeperRunOnceSkipsDrainLogWhenNothingClaimed
// proves a quiet drain (no due markers) emits no drain log line, so the
// steady state stays log-quiet.
func TestConfigStateDriftCatchUpSweeperRunOnceSkipsDrainLogWhenNothingClaimed(t *testing.T) {
	t.Parallel()

	lister := &fakeActiveStateSnapshotScopeLister{scopes: []PendingConfigStateDriftScope{
		{ScopeID: "state_snapshot:s3:hash-1", GenerationID: "gen-1"},
	}}
	writer := &fakeCatchUpIntentWriter{result: runtime.IntentResult{Count: 0}}
	drainer := &fakePendingRepoReopenDrainer{}
	var buf bytes.Buffer
	sweeper := &ConfigStateDriftCatchUpSweeper{
		Active:             lister,
		Intents:            writer,
		PendingRepoReopens: drainer,
		Logger:             slog.New(slog.NewTextHandler(&buf, nil)),
	}

	if _, err := sweeper.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v, want nil", err)
	}
	if drainer.calls != 1 {
		t.Fatalf("drain calls = %d, want 1", drainer.calls)
	}
	if logged := buf.String(); strings.Contains(logged, "pending_reopens_claimed") {
		t.Fatalf("drain log = %q, want no drain counts line when nothing was claimed", logged)
	}
}

// TestConfigStateDriftCatchUpSweeperRunOnceDrainsOnEmptyPage proves the drain
// still runs when the state_snapshot page is empty: a repo-only fleet with
// zero state scopes must still recover its pending reopen markers.
func TestConfigStateDriftCatchUpSweeperRunOnceDrainsOnEmptyPage(t *testing.T) {
	t.Parallel()

	drainer := &fakePendingRepoReopenDrainer{counts: PendingRepoReopenDrainCounts{Claimed: 1, Recovered: 1}}
	sweeper := &ConfigStateDriftCatchUpSweeper{
		Active:             &fakeActiveStateSnapshotScopeLister{},
		Intents:            &fakeCatchUpIntentWriter{},
		PendingRepoReopens: drainer,
	}

	got, err := sweeper.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v, want nil", err)
	}
	if got != 0 {
		t.Fatalf("RunOnce() = %d, want 0", got)
	}
	if drainer.calls != 1 {
		t.Fatalf("drain calls = %d, want 1", drainer.calls)
	}
}

// TestConfigStateDriftCatchUpSweeperRunOnceDrainsOnStatePageError proves the
// drain still runs when the state_snapshot page fails, and the original
// page error (not a drain outcome) is what RunOnce returns.
func TestConfigStateDriftCatchUpSweeperRunOnceDrainsOnStatePageError(t *testing.T) {
	t.Parallel()

	listErr := errors.New("db list timeout")
	lister := &fakeActiveStateSnapshotScopeLister{err: listErr}
	drainer := &fakePendingRepoReopenDrainer{counts: PendingRepoReopenDrainCounts{Claimed: 1, Failed: 1}}
	sweeper := &ConfigStateDriftCatchUpSweeper{
		Active:             lister,
		Intents:            &fakeCatchUpIntentWriter{},
		PendingRepoReopens: drainer,
	}

	if _, err := sweeper.RunOnce(context.Background()); !errors.Is(err, listErr) {
		t.Fatalf("RunOnce() error = %v, want wrapped %v", err, listErr)
	}
	if drainer.calls != 1 {
		t.Fatalf("drain calls = %d, want 1", drainer.calls)
	}
}
