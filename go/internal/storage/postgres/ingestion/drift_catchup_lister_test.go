// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// TestIngestionStoreListActiveStateSnapshotScopesReturnsBoundedPendingScopes
// proves the issue #5593 / #12322 lister: it scans the SAME active
// state_snapshot:* set listActiveStateSnapshotScopes (bootstrap Phase 3.5)
// scans, translated into projector.PendingConfigStateDriftScope, using keyset
// pagination (`scope_id > $1`) bounded by `LIMIT $2`. Also proves the query
// repeats the migration-091 partial index predicate word for word with the
// scope_kind literal inlined (not bound, avoiding forced-generic-plan fallback)
// and without COLLATE "C".
func TestIngestionStoreListActiveStateSnapshotScopesReturnsBoundedPendingScopes(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{"state_snapshot:s3:hash-2", "gen-state-2"},
				{"state_snapshot:s3:hash-3", "gen-state-3"},
			}},
		},
	}
	store := NewIngestionStore(db)

	scopes, err := store.ListActiveStateSnapshotScopes(context.Background(), "state_snapshot:s3:hash-1", 500)
	if err != nil {
		t.Fatalf("ListActiveStateSnapshotScopes() error = %v, want nil", err)
	}

	want := []projector.PendingConfigStateDriftScope{
		{ScopeID: "state_snapshot:s3:hash-2", GenerationID: "gen-state-2"},
		{ScopeID: "state_snapshot:s3:hash-3", GenerationID: "gen-state-3"},
	}
	if len(scopes) != len(want) {
		t.Fatalf("ListActiveStateSnapshotScopes() = %#v, want %#v", scopes, want)
	}
	for i := range want {
		if scopes[i] != want[i] {
			t.Fatalf("scopes[%d] = %#v, want %#v", i, scopes[i], want[i])
		}
	}

	if len(db.queries) != 1 {
		t.Fatalf("query count = %d, want 1", len(db.queries))
	}
	if got := db.queries[0].args; len(got) != 2 || got[0] != "state_snapshot:s3:hash-1" || got[1] != 500 {
		t.Fatalf("query args = %#v, want [%q, 500]", got, "state_snapshot:s3:hash-1")
	}
	query := db.queries[0].query
	if strings.Contains(query, "LIKE") {
		t.Fatalf("query = %q, want no LIKE predicate -- must filter on the indexed scope_kind equality", query)
	}
	if strings.Contains(strings.ToUpper(query), "COLLATE") {
		t.Fatalf("query = %q, want no COLLATE clause (migration 091 index uses default collation)", query)
	}
	wantPredicate := "WHERE scope_kind = '" + string(scope.KindStateSnapshot) + "' AND active_generation_id IS NOT NULL"
	if !strings.Contains(query, wantPredicate) {
		t.Fatalf("query = %q, want migration-091 partial index predicate %q", query, wantPredicate)
	}
	for _, wantClause := range []string{"AND scope_id > $1", "ORDER BY scope_id ASC", "LIMIT $2"} {
		if !strings.Contains(query, wantClause) {
			t.Fatalf("query = %q, want clause %q", query, wantClause)
		}
	}
}

// TestIngestionStoreListActiveStateSnapshotScopesDefaultsNonPositiveLimit
// proves a caller-supplied zero/negative limit falls back to
// defaultCatchUpListLimit rather than sending an invalid or unbounded LIMIT.
func TestIngestionStoreListActiveStateSnapshotScopesDefaultsNonPositiveLimit(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{}}}
	store := NewIngestionStore(db)

	if _, err := store.ListActiveStateSnapshotScopes(context.Background(), "", 0); err != nil {
		t.Fatalf("ListActiveStateSnapshotScopes() error = %v, want nil", err)
	}
	if len(db.queries) != 1 {
		t.Fatalf("query count = %d, want 1", len(db.queries))
	}
	if got := db.queries[0].args; len(got) != 2 || got[0] != "" || got[1] != defaultCatchUpListLimit {
		t.Fatalf("query args = %#v, want [\"\", %d] (default limit)", got, defaultCatchUpListLimit)
	}
}

// TestIngestionStoreListActiveStateSnapshotScopesRequiresDatabase proves the
// lister fails closed instead of panicking when constructed without a DB.
func TestIngestionStoreListActiveStateSnapshotScopesRequiresDatabase(t *testing.T) {
	t.Parallel()

	var store IngestionStore
	if _, err := store.ListActiveStateSnapshotScopes(context.Background(), "", 500); err == nil {
		t.Fatal("nil DB: error = nil, want non-nil")
	}
}

// TestIngestionStoreListActiveStateSnapshotScopesWrapsScanError proves a scan
// failure is surfaced, not swallowed.
func TestIngestionStoreListActiveStateSnapshotScopesWrapsScanError(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{err: errors.New("scan boom")}},
	}
	store := NewIngestionStore(db)

	if _, err := store.ListActiveStateSnapshotScopes(context.Background(), "", 500); err == nil {
		t.Fatal("error = nil, want non-nil")
	}
}

// stubRepoReopenTrigger records TriggerConfigStateDriftForRepository calls
// for the #12248 Wave 2A drainer tests.
type stubRepoReopenTrigger struct {
	mu    sync.Mutex
	calls [][2]string
	err   error
}

func (s *stubRepoReopenTrigger) TriggerConfigStateDriftForRepository(_ context.Context, scopeID, generationID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, [2]string{scopeID, generationID})
	return s.err
}

func (s *stubRepoReopenTrigger) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

// claimAndActiveGenDB stages one claim response plus one active-generation
// response for RepoReopenPendingDrainer tests.
func claimAndActiveGenDB(claim queueFakeRows, activeGen queueFakeRows) *fakeExecQueryer {
	return &fakeExecQueryer{queryResponses: []queueFakeRows{claim, activeGen}}
}

// TestRepoReopenPendingDrainerRecoversClaimedRows proves the drain's happy
// path: a claimed row whose generation is still active is retried through
// the repository trigger, and a successful retry clears the exact
// (scope_id, generation_id) marker.
func TestRepoReopenPendingDrainerRecoversClaimedRows(t *testing.T) {
	t.Parallel()

	db := claimAndActiveGenDB(
		queueFakeRows{rows: [][]any{{"repo:a", "gen-1", 1}}},
		queueFakeRows{rows: [][]any{{sql.NullString{String: "gen-1", Valid: true}}}},
	)
	trigger := &stubRepoReopenTrigger{}
	drainer := RepoReopenPendingDrainer{Database: db, Trigger: trigger}

	counts, err := drainer.DrainPendingRepoReopens(context.Background(), 10)
	if err != nil {
		t.Fatalf("DrainPendingRepoReopens() error = %v, want nil", err)
	}
	if want := (projector.PendingRepoReopenDrainCounts{Claimed: 1, Recovered: 1}); counts != want {
		t.Fatalf("DrainPendingRepoReopens() counts = %+v, want %+v", counts, want)
	}
	if got := trigger.callCount(); got != 1 {
		t.Fatalf("trigger calls = %d, want 1", got)
	}
	if len(db.execs) != 1 {
		t.Fatalf("exec count = %d, want 1 (the generation-guarded clear)", len(db.execs))
	}
	clear := db.execs[0]
	if !strings.Contains(clear.query, "DELETE FROM config_state_drift_repo_reopen_pending") {
		t.Fatalf("clear query = %q, want the pending-marker delete", clear.query)
	}
	if len(clear.args) != 2 || clear.args[0] != "repo:a" || clear.args[1] != "gen-1" {
		t.Fatalf("clear args = %#v, want [repo:a gen-1]", clear.args)
	}
}

// TestRepoReopenPendingDrainerSkipsSupersededWithoutTriggering proves a
// claimed row whose scope moved to a newer generation is cleared without
// calling the trigger: retrying a stale generation would reopen drift the
// newer generation already owns.
func TestRepoReopenPendingDrainerSkipsSupersededWithoutTriggering(t *testing.T) {
	t.Parallel()

	db := claimAndActiveGenDB(
		queueFakeRows{rows: [][]any{{"repo:a", "gen-1", 2}}},
		queueFakeRows{rows: [][]any{{sql.NullString{String: "gen-2", Valid: true}}}},
	)
	trigger := &stubRepoReopenTrigger{}
	drainer := RepoReopenPendingDrainer{Database: db, Trigger: trigger}

	counts, err := drainer.DrainPendingRepoReopens(context.Background(), 10)
	if err != nil {
		t.Fatalf("DrainPendingRepoReopens() error = %v, want nil", err)
	}
	if want := (projector.PendingRepoReopenDrainCounts{Claimed: 1, Superseded: 1}); counts != want {
		t.Fatalf("DrainPendingRepoReopens() counts = %+v, want %+v", counts, want)
	}
	if got := trigger.callCount(); got != 0 {
		t.Fatalf("trigger calls = %d, want 0 (superseded rows never retry)", got)
	}
	if len(db.execs) != 1 {
		t.Fatalf("exec count = %d, want 1 (clear the superseded row)", len(db.execs))
	}
	if args := db.execs[0].args; len(args) != 2 || args[0] != "repo:a" || args[1] != "gen-1" {
		t.Fatalf("clear args = %#v, want [repo:a gen-1]", args)
	}
}

// TestRepoReopenPendingDrainerSkipsMissingScopeWithoutTriggering proves a
// claimed row whose scope no longer has an active generation is cleared
// without calling the trigger.
func TestRepoReopenPendingDrainerSkipsMissingScopeWithoutTriggering(t *testing.T) {
	t.Parallel()

	db := claimAndActiveGenDB(
		queueFakeRows{rows: [][]any{{"repo:gone", "gen-1", 1}}},
		queueFakeRows{},
	)
	trigger := &stubRepoReopenTrigger{}
	drainer := RepoReopenPendingDrainer{Database: db, Trigger: trigger}

	counts, err := drainer.DrainPendingRepoReopens(context.Background(), 10)
	if err != nil {
		t.Fatalf("DrainPendingRepoReopens() error = %v, want nil", err)
	}
	if want := (projector.PendingRepoReopenDrainCounts{Claimed: 1, Superseded: 1}); counts != want {
		t.Fatalf("DrainPendingRepoReopens() counts = %+v, want %+v", counts, want)
	}
	if got := trigger.callCount(); got != 0 {
		t.Fatalf("trigger calls = %d, want 0", got)
	}
}

// TestRepoReopenPendingDrainerRecordsFailureOnTriggerError proves a retry
// that still fails refreshes the row's last_error (the claim already
// restamped its backoff), counts the failure, and advances the shared
// runtime-trigger failure counter so a systematically failing repository is
// visible on a dashboard instead of only in logs.
func TestRepoReopenPendingDrainerRecordsFailureOnTriggerError(t *testing.T) {
	t.Parallel()

	db := claimAndActiveGenDB(
		queueFakeRows{rows: [][]any{{"repo:a", "gen-1", 4}}},
		queueFakeRows{rows: [][]any{{sql.NullString{String: "gen-1", Valid: true}}}},
	)
	trigger := &stubRepoReopenTrigger{err: errors.New("reopen tx conflict")}
	inst, reader := newEnqueueInstruments(t)
	drainer := RepoReopenPendingDrainer{Database: db, Trigger: trigger, Instruments: inst}

	counts, err := drainer.DrainPendingRepoReopens(context.Background(), 10)
	if err != nil {
		t.Fatalf("DrainPendingRepoReopens() error = %v, want nil (per-row failures count, not fail)", err)
	}
	if want := (projector.PendingRepoReopenDrainCounts{Claimed: 1, Failed: 1}); counts != want {
		t.Fatalf("DrainPendingRepoReopens() counts = %+v, want %+v", counts, want)
	}
	if len(db.execs) != 1 {
		t.Fatalf("exec count = %d, want 1 (the last_error refresh)", len(db.execs))
	}
	update := db.execs[0]
	if !strings.Contains(update.query, "last_error = $3") {
		t.Fatalf("update query = %q, want the last_error refresh", update.query)
	}
	if len(update.args) != 3 || update.args[0] != "repo:a" || update.args[1] != "gen-1" || update.args[2] != "reopen tx conflict" {
		t.Fatalf("update args = %#v, want [repo:a gen-1 <error>]", update.args)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if got := counterByOutcome(rm, "eshu_dp_config_state_drift_runtime_trigger_failures_total", "trigger_error"); got != 1 {
		t.Fatalf("runtime trigger failures{outcome=trigger_error} = %d, want 1", got)
	}
}

// TestRepoReopenPendingDrainerSurfacesClaimError proves a claim failure is
// returned (with zero counts) instead of swallowed: the sweeper logs it and
// the next tick retries.
func TestRepoReopenPendingDrainerSurfacesClaimError(t *testing.T) {
	t.Parallel()

	claimErr := errors.New("claim boom")
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{err: claimErr}}}
	drainer := RepoReopenPendingDrainer{Database: db, Trigger: &stubRepoReopenTrigger{}}

	counts, err := drainer.DrainPendingRepoReopens(context.Background(), 10)
	if !errors.Is(err, claimErr) {
		t.Fatalf("DrainPendingRepoReopens() error = %v, want wrapped %v", err, claimErr)
	}
	if counts != (projector.PendingRepoReopenDrainCounts{}) {
		t.Fatalf("DrainPendingRepoReopens() counts = %+v, want zero", counts)
	}
}

// TestRepoReopenPendingDrainerIsNilSafe proves the drainer is a pure no-op
// when either dependency is unwired.
func TestRepoReopenPendingDrainerIsNilSafe(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	for _, drainer := range []RepoReopenPendingDrainer{
		{},
		{Database: &fakeExecQueryer{}},
		{Trigger: &stubRepoReopenTrigger{}},
	} {
		counts, err := drainer.DrainPendingRepoReopens(ctx, 10)
		if err != nil {
			t.Fatalf("DrainPendingRepoReopens() error = %v, want nil", err)
		}
		if counts != (projector.PendingRepoReopenDrainCounts{}) {
			t.Fatalf("DrainPendingRepoReopens() counts = %+v, want zero", counts)
		}
	}
}

// TestRepoReopenPendingDrainerDefaultsNonPositiveLimit proves a zero limit
// reaches the claim as the bounded default instead of an invalid LIMIT.
func TestRepoReopenPendingDrainerDefaultsNonPositiveLimit(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{}}}
	drainer := RepoReopenPendingDrainer{Database: db, Trigger: &stubRepoReopenTrigger{}}

	if _, err := drainer.DrainPendingRepoReopens(context.Background(), 0); err != nil {
		t.Fatalf("DrainPendingRepoReopens() error = %v, want nil", err)
	}
	if len(db.queries) != 1 {
		t.Fatalf("query count = %d, want 1", len(db.queries))
	}
	if got := db.queries[0].args; len(got) != 1 || got[0] != tfstate.DefaultPendingRepoReopenClaimLimit {
		t.Fatalf("claim args = %#v, want [%d] (default limit)", got, tfstate.DefaultPendingRepoReopenClaimLimit)
	}
}

// TestRepoReopenPendingDrainerLogsDistinctMessageWhenLastErrorUpdateFails
// proves the retry-failure helper distinguishes a clean last_error refresh
// from a double failure where updating last_error also fails, and tolerates a
// non-nil Instruments struct with a nil counter without panicking.
func TestRepoReopenPendingDrainerLogsDistinctMessageWhenLastErrorUpdateFails(t *testing.T) {
	run := func(t *testing.T, updateErr error) string {
		t.Helper()
		buf := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
			return slog.NewTextHandler(w, nil)
		})

		db := claimAndActiveGenDB(
			queueFakeRows{rows: [][]any{{"repo:a", "gen-1", 2}}},
			queueFakeRows{rows: [][]any{{sql.NullString{String: "gen-1", Valid: true}}}},
		)
		if updateErr != nil {
			db.execErrors = []error{updateErr}
		}
		drainer := RepoReopenPendingDrainer{
			Database:    db,
			Trigger:     &stubRepoReopenTrigger{err: errors.New("reopen conflict")},
			Instruments: &telemetry.Instruments{},
		}
		counts, err := drainer.DrainPendingRepoReopens(context.Background(), 10)
		if err != nil {
			t.Fatalf("DrainPendingRepoReopens() error = %v, want nil", err)
		}
		if want := (projector.PendingRepoReopenDrainCounts{Claimed: 1, Failed: 1}); counts != want {
			t.Fatalf("DrainPendingRepoReopens() counts = %+v, want %+v", counts, want)
		}
		return buf.String()
	}

	okLog := run(t, nil)
	if !strings.Contains(okLog, "config state drift pending repo reopen retry failed") {
		t.Fatalf("success update log = %q, want retry-failed message", okLog)
	}
	if strings.Contains(okLog, "last_error update failed") {
		t.Fatalf("success update log = %q, must not report last_error update failure", okLog)
	}

	failLog := run(t, errors.New("update boom"))
	if !strings.Contains(failLog, "config state drift pending repo reopen retry failed and last_error update failed") {
		t.Fatalf("failed update log = %q, want double-failure message", failLog)
	}
}

type cancelingRepoReopenTrigger struct {
	cancel context.CancelFunc
	calls  int
}

func (c *cancelingRepoReopenTrigger) TriggerConfigStateDrift(context.Context, string, string) error {
	return nil
}

func (c *cancelingRepoReopenTrigger) TriggerConfigStateDriftForRepository(context.Context, string, string) error {
	c.calls++
	c.cancel()
	return nil
}

// TestRepoReopenPendingDrainerStopsOnCanceledContext proves a context
// cancellation mid-batch stops processing further claimed markers instead of
// emitting spurious retry failures during shutdown.
func TestRepoReopenPendingDrainerStopsOnCanceledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	db := claimAndActiveGenDB(
		queueFakeRows{rows: [][]any{
			{"repo:a", "gen-1", 1},
			{"repo:b", "gen-2", 1},
		}},
		queueFakeRows{rows: [][]any{{sql.NullString{String: "gen-1", Valid: true}}}},
	)
	trigger := &cancelingRepoReopenTrigger{cancel: cancel}
	drainer := RepoReopenPendingDrainer{Database: db, Trigger: trigger}

	counts, err := drainer.DrainPendingRepoReopens(ctx, 10)
	if err != nil {
		t.Fatalf("DrainPendingRepoReopens() error = %v, want nil", err)
	}
	if want := (projector.PendingRepoReopenDrainCounts{Claimed: 2, Recovered: 1}); counts != want {
		t.Fatalf("DrainPendingRepoReopens() counts = %+v, want %+v", counts, want)
	}
	if trigger.calls != 1 {
		t.Fatalf("trigger calls = %d, want 1 (second row skipped after cancel)", trigger.calls)
	}
}
