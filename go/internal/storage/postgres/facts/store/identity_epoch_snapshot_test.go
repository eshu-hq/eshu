// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness"

	"github.com/jackc/pgx/v5/pgconn"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func identitySnapshotFakeRow(idx int, observedAt time.Time) []any {
	return []any{
		fmt.Sprintf("fact-snap-%04d", idx),
		"scope-1",
		"gen-1",
		"oci_registry.image_tag_observation",
		fmt.Sprintf("stable-snap-%04d", idx),
		"1.0.0",
		"oci_registry",
		int64(0),
		"reported",
		"oci_registry",
		fmt.Sprintf("source-snap-%04d", idx),
		"uri://example",
		fmt.Sprintf("rec-%04d", idx),
		observedAt,
		false,
		[]byte(`{}`),
	}
}

// TestFactStoreLoadIdentityFactsUncachedUsesReadOnlyRepeatableReadSnapshot
// proves #12035 on the uncached path: the single streaming load (#13184)
// executes inside one BeginReadOnlyRepeatableRead transaction, commits once
// on success, rolls back on stream error, and routes through s.lsnReader
// when configured.
func TestFactStoreLoadIdentityFactsUncachedUsesReadOnlyRepeatableReadSnapshot(t *testing.T) {
	t.Parallel()

	baseTime := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	fullPage := make([][]any, pgshared.ListFactsByKindPageSize)
	for i := range pgshared.ListFactsByKindPageSize {
		fullPage[i] = identitySnapshotFakeRow(i, baseTime.Add(time.Duration(i)*time.Second))
	}
	streamedRows := append(slices.Clone(fullPage),
		identitySnapshotFakeRow(pgshared.ListFactsByKindPageSize, baseTime.Add(time.Hour)))

	t.Run("streaming load runs inside one repeatable-read snapshot", func(t *testing.T) {
		t.Parallel()
		database := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{rows: streamedRows},
			},
		}
		loaded, err := NewFactStore(database).ListActiveContainerImageIdentityFacts(context.Background())
		if err != nil {
			t.Fatalf("ListActiveContainerImageIdentityFacts() error = %v", err)
		}
		if got, want := len(loaded), pgshared.ListFactsByKindPageSize+1; got != want {
			t.Fatalf("loaded len = %d, want %d", got, want)
		}
		if database.beginReadOnlyRepeatableReadCalls != 1 {
			t.Fatalf("BeginReadOnlyRepeatableRead calls = %d, want 1", database.beginReadOnlyRepeatableReadCalls)
		}
		if database.transactionQueryCalls != 1 {
			t.Fatalf("transaction queries = %d, want 1 (one streaming statement)", database.transactionQueryCalls)
		}
		if database.transactionCommitCalls != 1 || database.transactionRollbackCalls != 0 {
			t.Fatalf("commit/rollback = %d/%d, want 1/0", database.transactionCommitCalls, database.transactionRollbackCalls)
		}
	})

	t.Run("stream error rolls back snapshot transaction", func(t *testing.T) {
		t.Parallel()
		database := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{err: errors.New("stream boom")},
			},
		}
		loaded, err := NewFactStore(database).ListActiveContainerImageIdentityFacts(context.Background())
		if err == nil || !strings.Contains(err.Error(), "stream boom") {
			t.Fatalf("error = %v, want stream boom", err)
		}
		if loaded != nil {
			t.Fatalf("loaded = %d rows, want nil", len(loaded))
		}
		if database.beginReadOnlyRepeatableReadCalls != 1 {
			t.Fatalf("BeginReadOnlyRepeatableRead calls = %d, want 1", database.beginReadOnlyRepeatableReadCalls)
		}
		if database.transactionCommitCalls != 0 || database.transactionRollbackCalls != 1 {
			t.Fatalf("commit/rollback = %d/%d, want 0/1", database.transactionCommitCalls, database.transactionRollbackCalls)
		}
	})

	t.Run("configured lsnReader routes uncached load and recovers from 40001", func(t *testing.T) {
		t.Parallel()
		conflict40001 := &pgconn.PgError{Code: "40001", Message: "canceling statement due to conflict with recovery"}
		primaryLSNDB := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{rows: [][]any{{sql.NullString{String: "0/ABCD1234", Valid: true}}}},
			},
		}
		standbyQ := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{err: conflict40001},
			},
		}
		primaryFallbackQ := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{rows: streamedRows},
			},
		}
		lsnReader := &fakeRetryLSNReader{queryers: []db.Queryer{standbyQ, primaryFallbackQ}}
		store := NewFactStore(primaryLSNDB).WithLSNFencedReader(lsnReader)
		loaded, err := store.ListActiveContainerImageIdentityFacts(context.Background())
		if err != nil {
			t.Fatalf("ListActiveContainerImageIdentityFacts() error = %v", err)
		}
		if got, want := len(loaded), pgshared.ListFactsByKindPageSize+1; got != want {
			t.Fatalf("loaded len = %d, want %d", got, want)
		}
		if lsnReader.attempts != 2 {
			t.Fatalf("lsnReader attempts = %d, want 2", lsnReader.attempts)
		}
		if primaryLSNDB.beginReadOnlyRepeatableReadCalls != 0 {
			t.Fatalf("primary BeginReadOnlyRepeatableRead calls = %d, want 0 (routed via lsnReader)", primaryLSNDB.beginReadOnlyRepeatableReadCalls)
		}
	})
}

// TestIdentityEpochCacheSnapshotLoadAndProbeShareOneTransaction proves #12035
// on the cached path: when the database implements ReadOnlyRepeatableReadBeginner,
// the streaming load and epoch probe execute inside ONE repeatable-read
// transaction, commit once, cache under that snapshot's epoch (even when a
// commit landed between the pre-load probe and BEGIN REPEATABLE READ) with zero
// retries and zero identity_epoch_unstable errors.
func TestIdentityEpochCacheSnapshotLoadAndProbeShareOneTransaction(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)
	row1 := identitySnapshotFakeRow(1, t1)
	row2 := identitySnapshotFakeRow(2, t2)

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("identity-snapshot-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	cache, err := liveness.NewIdentityEpochCache(inst, 0)
	if err != nil {
		t.Fatalf("liveness.NewIdentityEpochCache: %v", err)
	}

	database := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			// Call 1 pre-load probe sees epoch 1.
			probeQueryRow(1, t1, "fp-1"),
			// Before BEGIN REPEATABLE READ, a commit lands moving the DB to epoch 2.
			// Inside the single RR snapshot tx: load returns epoch 2's 2 rows and
			// the snapshot epoch probe returns epoch 2.
			{rows: [][]any{row1, row2}},
			probeQueryRow(2, t2, "fp-2"),
			// Call 2 pre-load probe sees epoch 2 -> must hit the cache stored under snapshot epoch 2.
			probeQueryRow(2, t2, "fp-2"),
		},
	}
	store := &FactStore{database: database, identityCache: cache}

	loaded1, err := store.ListActiveContainerImageIdentityFacts(context.Background())
	if err != nil {
		t.Fatalf("first call error = %v, want nil", err)
	}
	if len(loaded1) != 2 {
		t.Fatalf("first call len = %d, want 2", len(loaded1))
	}
	if database.beginReadOnlyRepeatableReadCalls != 1 {
		t.Fatalf("BeginReadOnlyRepeatableRead calls = %d, want 1", database.beginReadOnlyRepeatableReadCalls)
	}
	if database.transactionQueryCalls != 2 {
		t.Fatalf("transaction queries = %d, want 2 (streamed load + epoch probe in same tx)", database.transactionQueryCalls)
	}
	if database.transactionCommitCalls != 1 || database.transactionRollbackCalls != 0 {
		t.Fatalf("commit/rollback = %d/%d, want 1/0", database.transactionCommitCalls, database.transactionRollbackCalls)
	}

	loaded2, err := store.ListActiveContainerImageIdentityFacts(context.Background())
	if err != nil {
		t.Fatalf("second call error = %v, want nil", err)
	}
	if len(loaded2) != 2 {
		t.Fatalf("second call len = %d, want 2", len(loaded2))
	}
	if database.beginReadOnlyRepeatableReadCalls != 1 {
		t.Fatalf("BeginReadOnlyRepeatableRead after cache hit = %d, want 1", database.beginReadOnlyRepeatableReadCalls)
	}
	if got := sumByAttribute(t, reader, "eshu_dp_identity_cache_reload_total", "")[""]; got != 1 {
		t.Fatalf("reload_total = %d, want 1 (zero retries on snapshot epoch advance)", got)
	}
	if got := sumByAttribute(t, reader, "eshu_dp_identity_cache_load_retry_total", "")[""]; got != 0 {
		t.Fatalf("load_retry_total = %d, want 0", got)
	}
	if got := sumByAttribute(t, reader, "eshu_dp_identity_cache_hit_total", "")[""]; got != 1 {
		t.Fatalf("hit_total = %d, want 1", got)
	}
}

type scriptedLSNReader struct {
	calls    [][]db.Queryer
	callIdx  int
	attempts int
}

func (r *scriptedLSNReader) ReadAtOrAfterLSN(ctx context.Context, _ string, fn func(context.Context, db.Queryer) error) error {
	if r.callIdx >= len(r.calls) {
		return fmt.Errorf("scriptedLSNReader: unexpected call %d", r.callIdx+1)
	}
	queryers := r.calls[r.callIdx]
	r.callIdx++
	for i, q := range queryers {
		r.attempts++
		err := fn(ctx, q)
		if err == nil {
			return nil
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "40001" || i == len(queryers)-1 {
			return err
		}
	}
	return nil
}

// TestIdentityEpochCacheSnapshotLSNFencedStandbyAnd40001Fallback proves that
// when s.lsnReader is configured with liveness.IdentityEpochCache, both the epoch probe
// and the snapshot load+probe route through ReadAtOrAfterLSN and transparently
// recover from standby SQLSTATE 40001 on the primary.
func TestIdentityEpochCacheSnapshotLSNFencedStandbyAnd40001Fallback(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	conflict40001 := &pgconn.PgError{Code: "40001", Message: "canceling statement due to conflict with recovery"}

	primaryLSNDB := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			// 1. Pre-load probe WAL LSN capture.
			{rows: [][]any{{sql.NullString{String: "0/100", Valid: true}}}},
			// 2. Snapshot load+probe WAL LSN capture.
			{rows: [][]any{{sql.NullString{String: "0/200", Valid: true}}}},
			// 3. Second call (cache hit) pre-load probe WAL LSN capture.
			{rows: [][]any{{sql.NullString{String: "0/200", Valid: true}}}},
		},
	}
	// Call 1 pre-load probe -> epoch 1.
	probe1Q := &fakeExecQueryer{queryResponses: []queueFakeRows{probeQueryRow(1, t1, "fp-1")}}
	// Call 1 snapshot load attempt 1 (standby) -> hits 40001 during snapshot epoch probe.
	standby40001Q := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{identitySnapshotFakeRow(1, t1)}},
			{err: conflict40001},
		},
	}
	// Call 1 snapshot load attempt 2 (primary fallback) -> succeeds with 1 row + epoch 1.
	primaryFallbackQ := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{identitySnapshotFakeRow(1, t1)}},
			probeQueryRow(1, t1, "fp-1"),
		},
	}
	// Call 2 pre-load probe -> epoch 1 -> cache hit!
	probe2Q := &fakeExecQueryer{queryResponses: []queueFakeRows{probeQueryRow(1, t1, "fp-1")}}

	lsnReader := &scriptedLSNReader{
		calls: [][]db.Queryer{
			{probe1Q},
			{standby40001Q, primaryFallbackQ},
			{probe2Q},
		},
	}
	store := newFactStoreWithCache(primaryLSNDB, 0).WithLSNFencedReader(lsnReader)

	loaded1, err := store.ListActiveContainerImageIdentityFacts(context.Background())
	if err != nil {
		t.Fatalf("first call error = %v", err)
	}
	if len(loaded1) != 1 {
		t.Fatalf("first call len = %d, want 1", len(loaded1))
	}
	loaded2, err := store.ListActiveContainerImageIdentityFacts(context.Background())
	if err != nil {
		t.Fatalf("second call error = %v", err)
	}
	if len(loaded2) != 1 {
		t.Fatalf("second call len = %d, want 1", len(loaded2))
	}
	if lsnReader.callIdx != 3 || lsnReader.attempts != 4 {
		t.Fatalf("lsnReader calls/attempts = %d/%d, want 3/4 (probe1 + standby40001 + primaryFallback + probe2)", lsnReader.callIdx, lsnReader.attempts)
	}
}

// TestIdentityEpochCacheSnapshotProbeErrorFailsClosedWithUnstableClass proves
// that a snapshot epoch-probe failure rolls back the transaction, caches
// nothing, and returns a retryable identity_epoch_unstable error.
func TestIdentityEpochCacheSnapshotProbeErrorFailsClosedWithUnstableClass(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("identity-snapshot-probe-err"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	cache, err := liveness.NewIdentityEpochCache(inst, 0)
	if err != nil {
		t.Fatalf("liveness.NewIdentityEpochCache: %v", err)
	}
	database := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			probeQueryRow(1, t1, "fp-1"),
			{rows: [][]any{identitySnapshotFakeRow(1, t1)}},
			{err: errors.New("snapshot probe failed")},
		},
	}
	store := &FactStore{database: database, identityCache: cache}

	loaded, err := store.ListActiveContainerImageIdentityFacts(context.Background())
	if err == nil || len(loaded) != 0 {
		t.Fatalf("result = (len=%d, err=%v), want empty + retryable unstable error", len(loaded), err)
	}
	var retryable interface{ Retryable() bool }
	if !errors.As(err, &retryable) || !retryable.Retryable() {
		t.Fatalf("err %v is not retryable", err)
	}
	var classified interface{ FailureClass() string }
	if !errors.As(err, &classified) || classified.FailureClass() != liveness.IdentityEpochUnstableFailureClass {
		t.Fatalf("err %v lacks failure class %q", err, liveness.IdentityEpochUnstableFailureClass)
	}
	if database.beginReadOnlyRepeatableReadCalls != 1 || database.transactionCommitCalls != 0 || database.transactionRollbackCalls != 1 {
		t.Fatalf("tx lifecycle begin/commit/rollback = %d/%d/%d, want 1/0/1",
			database.beginReadOnlyRepeatableReadCalls, database.transactionCommitCalls, database.transactionRollbackCalls)
	}
	if got := sumByAttribute(t, reader, "eshu_dp_identity_cache_passthrough_total", "reason")[identityDiscardProbeError]; got != 1 {
		t.Fatalf("passthrough_total{reason=probe_error} = %d, want 1", got)
	}
}

// TestFactStoreIdentitySnapshotInstrumentedDBCapabilityUnwrap proves #12035
// handles *InstrumentedDB wrapping cleanly: typed-nil does not panic, a wrapped
// non-beginner falls back to direct reads instead of failing with a capability
// error, and a wrapped beginner executes the RR snapshot via
// instrumentedTransaction with Postgres query duration observability.
func TestFactStoreIdentitySnapshotInstrumentedDBCapabilityUnwrap(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)

	t.Run("typed nil InstrumentedDB returns false without panicking", func(t *testing.T) {
		t.Parallel()
		var typedNil *postgres.InstrumentedDB
		if databaseSupportsReadOnlyRepeatableRead(typedNil) {
			t.Fatal("databaseSupportsReadOnlyRepeatableRead((*InstrumentedDB)(nil)) = true, want false")
		}
	})

	t.Run("InstrumentedDB wrapping non-beginner falls back without capability error", func(t *testing.T) {
		t.Parallel()
		innerUncached := &fakeExecQueryer{
			queryResponses: []queueFakeRows{{rows: [][]any{identitySnapshotFakeRow(1, t1)}}},
		}
		wrappedUncached := &postgres.InstrumentedDB{
			Inner:     execQueryerWithoutReadSnapshot{ExecQueryer: innerUncached},
			StoreName: "facts",
		}
		if databaseSupportsReadOnlyRepeatableRead(wrappedUncached) {
			t.Fatal("databaseSupportsReadOnlyRepeatableRead(non-beginner) = true, want false")
		}
		rows, err := NewFactStore(wrappedUncached).ListActiveContainerImageIdentityFacts(context.Background())
		if err != nil {
			t.Fatalf("uncached ListActiveContainerImageIdentityFacts() error = %v, want fallback success", err)
		}
		if len(rows) != 1 || innerUncached.beginReadOnlyRepeatableReadCalls != 0 {
			t.Fatalf("uncached rows=%d rrBegins=%d, want 1/0", len(rows), innerUncached.beginReadOnlyRepeatableReadCalls)
		}

		innerCached := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				probeQueryRow(1, t1, "fp-1"),
				{rows: [][]any{identitySnapshotFakeRow(1, t1)}},
				probeQueryRow(1, t1, "fp-1"),
			},
		}
		wrappedCached := &postgres.InstrumentedDB{
			Inner:     execQueryerWithoutReadSnapshot{ExecQueryer: innerCached},
			StoreName: "facts",
		}
		rows, err = newFactStoreWithCache(wrappedCached, 0).ListActiveContainerImageIdentityFacts(context.Background())
		if err != nil {
			t.Fatalf("cached ListActiveContainerImageIdentityFacts() error = %v, want fallback success", err)
		}
		if len(rows) != 1 || innerCached.beginReadOnlyRepeatableReadCalls != 0 {
			t.Fatalf("cached rows=%d rrBegins=%d, want 1/0", len(rows), innerCached.beginReadOnlyRepeatableReadCalls)
		}
	})

	t.Run("InstrumentedDB wrapping beginner executes RR snapshot via instrumentedTransaction", func(t *testing.T) {
		t.Parallel()
		reader := sdkmetric.NewManualReader()
		inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("identity-rr-inst"))
		if err != nil {
			t.Fatalf("NewInstruments: %v", err)
		}
		cache, err := liveness.NewIdentityEpochCache(inst, 0)
		if err != nil {
			t.Fatalf("liveness.NewIdentityEpochCache: %v", err)
		}
		inner := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				probeQueryRow(1, t1, "fp-1"),
				{rows: [][]any{identitySnapshotFakeRow(1, t1)}},
				probeQueryRow(1, t1, "fp-1"),
			},
		}
		wrapped := &postgres.InstrumentedDB{Inner: inner, Instruments: inst, StoreName: "facts"}
		if !databaseSupportsReadOnlyRepeatableRead(wrapped) {
			t.Fatal("databaseSupportsReadOnlyRepeatableRead(beginner) = false, want true")
		}
		rows, err := NewFactStoreWithIdentityCache(wrapped, cache).ListActiveContainerImageIdentityFacts(context.Background())
		if err != nil {
			t.Fatalf("ListActiveContainerImageIdentityFacts() error = %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("rows len = %d, want 1", len(rows))
		}
		if inner.beginReadOnlyRepeatableReadCalls != 1 || inner.transactionQueryCalls != 2 ||
			inner.transactionCommitCalls != 1 || inner.transactionRollbackCalls != 0 {
			t.Fatalf("tx counts begin/queries/commit/rollback = %d/%d/%d/%d, want 1/2/1/0",
				inner.beginReadOnlyRepeatableReadCalls, inner.transactionQueryCalls,
				inner.transactionCommitCalls, inner.transactionRollbackCalls)
		}
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("Collect: %v", err)
		}
		var readObs uint64
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name != "eshu_dp_postgres_query_duration_seconds" {
					continue
				}
				hist, ok := m.Data.(metricdata.Histogram[float64])
				if !ok {
					t.Fatalf("expected Histogram, got %T", m.Data)
				}
				for _, pt := range hist.DataPoints {
					readObs += pt.Count
				}
			}
		}
		// 1 pre-load probe + 2 queries inside instrumentedTransaction (streamed load + snapshot probe).
		if readObs != 3 {
			t.Fatalf("eshu_dp_postgres_query_duration_seconds count = %d, want 3", readObs)
		}
	})
}
