// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplanestore

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	reducercrossplane "github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/crossplane"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type nonTransactionalDB struct {
	execCalls []string
	execErr   error
}

func (d *nonTransactionalDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("unexpected query")
}

func (d *nonTransactionalDB) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	d.execCalls = append(d.execCalls, query)
	return nil, d.execErr
}

type fakeCompositionTargetTx struct {
	activeGen      string
	activeNull     bool
	activeNoRows   bool
	activeScanErr  error
	activeIterErr  error
	upsertScanErr  error
	upsertIterErr  error
	commitErr      error
	insertedFlags  []bool
	calls          []string
	committed      bool
	rolledBack     bool
	failOnContains string
	injectedErr    error
}

func (tx *fakeCompositionTargetTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	tx.calls = append(tx.calls, query)
	if tx.failOnContains != "" && strings.Contains(query, tx.failOnContains) {
		if tx.injectedErr != nil {
			return nil, tx.injectedErr
		}
		return nil, errors.New("injected exec error")
	}
	return nil, nil
}

func (tx *fakeCompositionTargetTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	tx.calls = append(tx.calls, query)
	if tx.failOnContains != "" && strings.Contains(query, tx.failOnContains) {
		if tx.injectedErr != nil {
			return nil, tx.injectedErr
		}
		return nil, errors.New("injected query error")
	}
	switch query {
	case compositionTargetsActiveGenerationSQL:
		if tx.activeNoRows {
			return &fakeNullStringRows{iterErr: tx.activeIterErr}, nil
		}
		if tx.activeNull {
			return &fakeNullStringRows{vals: []sql.NullString{{Valid: false}}, scanErr: tx.activeScanErr, iterErr: tx.activeIterErr}, nil
		}
		return &fakeNullStringRows{vals: []sql.NullString{{String: tx.activeGen, Valid: true}}, scanErr: tx.activeScanErr, iterErr: tx.activeIterErr}, nil
	case upsertCompositionTargetsSQL:
		rows := make([][]any, 0, len(tx.insertedFlags))
		for _, flag := range tx.insertedFlags {
			rows = append(rows, []any{flag})
		}
		return &fakeUpsertRows{rows: rows, scanErr: tx.upsertScanErr, iterErr: tx.upsertIterErr}, nil
	default:
		return nil, errors.New("unexpected tx query")
	}
}

func (tx *fakeCompositionTargetTx) Commit() error {
	if tx.commitErr != nil {
		return tx.commitErr
	}
	tx.committed = true
	return nil
}

func (tx *fakeCompositionTargetTx) Rollback() error {
	tx.rolledBack = true
	return nil
}

type fakeNullStringRows struct {
	vals    []sql.NullString
	at      int
	scanErr error
	iterErr error
}

func (r *fakeNullStringRows) Next() bool   { r.at++; return r.at <= len(r.vals) }
func (r *fakeNullStringRows) Err() error   { return r.iterErr }
func (r *fakeNullStringRows) Close() error { return nil }
func (r *fakeNullStringRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	target := dest[0].(*sql.NullString)
	*target = r.vals[r.at-1]
	return nil
}

type fakeUpsertRows struct {
	rows    [][]any
	at      int
	scanErr error
	iterErr error
}

func (r *fakeUpsertRows) Next() bool   { r.at++; return r.at <= len(r.rows) }
func (r *fakeUpsertRows) Err() error   { return r.iterErr }
func (r *fakeUpsertRows) Close() error { return nil }
func (r *fakeUpsertRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	target := dest[0].(*bool)
	*target = r.rows[r.at-1][0].(bool)
	return nil
}

type fakeTransactionalDB struct {
	nonTransactionalDB
	tx       *fakeCompositionTargetTx
	beginErr error
}

func (d *fakeTransactionalDB) Begin(context.Context) (db.Transaction, error) {
	if d.beginErr != nil {
		return nil, d.beginErr
	}
	return d.tx, nil
}

func TestCrossplaneCompositionTargetStoreValidationAndFencing(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	key := reducercrossplane.CompositionTargetKey{CompositeGroup: "db.example.org", CompositeKind: "XPostgres"}

	// Nil receiver / nil DB fail closed.
	var nilStore *CrossplaneCompositionTargetStore
	if hasNew, err := nilStore.ReplaceScopeTargets(ctx, "s", "g", nil); err == nil || hasNew {
		t.Fatalf("nil store ReplaceScopeTargets() = (%v, %v), want (false, error)", hasNew, err)
	}
	if err := nilStore.UpdateConfirmedXRD(ctx, "s", "g", key, "xrd:1"); err == nil {
		t.Fatal("nil store UpdateConfirmedXRD() = nil, want error")
	}

	// Non-transactional DB MUST fail closed on ReplaceScopeTargets.
	nonTx := &nonTransactionalDB{}
	storeNonTx := NewCrossplaneCompositionTargetStore(nonTx)
	if hasNew, err := storeNonTx.ReplaceScopeTargets(ctx, "scope-a", "gen-1", []reducercrossplane.CompositionTargetKey{key}); err == nil || hasNew || !strings.Contains(err.Error(), "transactional") {
		t.Fatalf("non-tx ReplaceScopeTargets() = (%v, %v), want (false, transactional error)", hasNew, err)
	}

	// Empty scope/generation validation.
	txDB := &fakeTransactionalDB{tx: &fakeCompositionTargetTx{activeGen: "gen-1"}}
	store := NewCrossplaneCompositionTargetStore(txDB)
	store.Now = func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }
	if hasNew, err := store.ReplaceScopeTargets(ctx, "", "gen-1", nil); err == nil || hasNew {
		t.Fatalf("empty scope ReplaceScopeTargets() = (%v, %v), want (false, error)", hasNew, err)
	}
	if hasNew, err := store.ReplaceScopeTargets(ctx, "scope-a", "", nil); err == nil || hasNew {
		t.Fatalf("empty gen ReplaceScopeTargets() = (%v, %v), want (false, error)", hasNew, err)
	}
	if err := store.UpdateConfirmedXRD(ctx, "scope-a", "gen-1", reducercrossplane.CompositionTargetKey{CompositeGroup: "", CompositeKind: "X"}, ""); err == nil {
		t.Fatal("empty group UpdateConfirmedXRD() = nil, want error")
	}

	// Superseded generation returns (false, nil) without mutating or committing.
	supTx := &fakeCompositionTargetTx{activeGen: "gen-2"}
	supStore := NewCrossplaneCompositionTargetStore(&fakeTransactionalDB{tx: supTx})
	hasNew, err := supStore.ReplaceScopeTargets(ctx, "scope-a", "gen-1", []reducercrossplane.CompositionTargetKey{key})
	if err != nil || hasNew {
		t.Fatalf("superseded ReplaceScopeTargets() = (%v, %v), want (false, nil)", hasNew, err)
	}
	if supTx.committed || !supTx.rolledBack {
		t.Fatalf("superseded tx committed=%v rolledBack=%v, want false/true", supTx.committed, supTx.rolledBack)
	}
	if len(supTx.calls) != 2 {
		t.Fatalf("superseded tx calls = %d, want 2 (lock + active_generation check only)", len(supTx.calls))
	}

	// Empty targets deletes all scope rows and commits.
	emptyTx := &fakeCompositionTargetTx{activeGen: "gen-1"}
	emptyStore := NewCrossplaneCompositionTargetStore(&fakeTransactionalDB{tx: emptyTx})
	hasNew, err = emptyStore.ReplaceScopeTargets(ctx, "scope-a", "gen-1", nil)
	if err != nil || hasNew || !emptyTx.committed {
		t.Fatalf("empty ReplaceScopeTargets() = (%v, %v, committed=%v), want (false, nil, true)", hasNew, err, emptyTx.committed)
	}
	if !slices.Contains(emptyTx.calls, deleteAllCompositionTargetsForScopeSQL) {
		t.Fatalf("empty replace calls = %v, want deleteAll", emptyTx.calls)
	}

	// Non-empty targets with inserted=true returns hasNewKey=true.
	insTx := &fakeCompositionTargetTx{activeGen: "gen-1", insertedFlags: []bool{false, true}}
	insStore := NewCrossplaneCompositionTargetStore(&fakeTransactionalDB{tx: insTx})
	hasNew, err = insStore.ReplaceScopeTargets(ctx, "scope-a", "gen-1", []reducercrossplane.CompositionTargetKey{
		key,
		{CompositeGroup: "cache.example.org", CompositeKind: "XRedis"},
	})
	if err != nil || !hasNew || !insTx.committed {
		t.Fatalf("insert ReplaceScopeTargets() = (%v, %v, committed=%v), want (true, nil, true)", hasNew, err, insTx.committed)
	}

	// UpdateConfirmedXRD executes update query and wraps errors.
	if err := storeNonTx.UpdateConfirmedXRD(ctx, "scope-a", "gen-1", key, "xrd:1"); err != nil {
		t.Fatalf("UpdateConfirmedXRD() error = %v", err)
	}
	if len(nonTx.execCalls) != 1 || nonTx.execCalls[0] != updateConfirmedCompositionXRDSQL {
		t.Fatalf("UpdateConfirmedXRD execCalls = %v, want updateConfirmedCompositionXRDSQL", nonTx.execCalls)
	}
	writeBoom := errors.New("write boom")
	nonTx.execErr = writeBoom
	if err := storeNonTx.UpdateConfirmedXRD(ctx, "scope-a", "gen-1", key, ""); !errors.Is(err, writeBoom) {
		t.Fatalf("UpdateConfirmedXRD(err) = %v, want errors.Is(writeBoom)", err)
	}

	// Missing scope row / NULL active_generation_id allows replace to proceed.
	for _, tc := range []struct {
		name string
		tx   *fakeCompositionTargetTx
	}{
		{"no active row", &fakeCompositionTargetTx{activeNoRows: true, insertedFlags: []bool{false}}},
		{"null active gen", &fakeCompositionTargetTx{activeNull: true, insertedFlags: []bool{false}}},
	} {
		s := NewCrossplaneCompositionTargetStore(&fakeTransactionalDB{tx: tc.tx})
		hasNew, err := s.ReplaceScopeTargets(ctx, "scope-a", "gen-1", []reducercrossplane.CompositionTargetKey{key})
		if err != nil || hasNew || !tc.tx.committed {
			t.Fatalf("%s: ReplaceScopeTargets = (%v, %v, committed=%v), want (false, nil, true)", tc.name, hasNew, err, tc.tx.committed)
		}
	}

	// Every error path wraps the underlying cause (%w) and returns hasNew=false.
	sentinel := errors.New("pg sentinel")
	if hasNew, err := NewCrossplaneCompositionTargetStore(&fakeTransactionalDB{beginErr: sentinel}).
		ReplaceScopeTargets(ctx, "scope-a", "gen-1", []reducercrossplane.CompositionTargetKey{key}); hasNew || !errors.Is(err, sentinel) {
		t.Fatalf("begin error = (%v, %v), want (false, errors.Is(sentinel))", hasNew, err)
	}
	errCases := []struct {
		name    string
		targets []reducercrossplane.CompositionTargetKey
		tx      *fakeCompositionTargetTx
	}{
		{"lock error", []reducercrossplane.CompositionTargetKey{key}, &fakeCompositionTargetTx{failOnContains: "pg_advisory_xact_lock", injectedErr: sentinel}},
		{"active query error", []reducercrossplane.CompositionTargetKey{key}, &fakeCompositionTargetTx{failOnContains: "active_generation_id", injectedErr: sentinel}},
		{"active no-rows iter error", []reducercrossplane.CompositionTargetKey{key}, &fakeCompositionTargetTx{activeNoRows: true, activeIterErr: sentinel}},
		{"active scan error", []reducercrossplane.CompositionTargetKey{key}, &fakeCompositionTargetTx{activeGen: "gen-1", activeScanErr: sentinel}},
		{"active iter error", []reducercrossplane.CompositionTargetKey{key}, &fakeCompositionTargetTx{activeGen: "gen-1", activeIterErr: sentinel}},
		{"delete all error", nil, &fakeCompositionTargetTx{activeGen: "gen-1", failOnContains: "DELETE FROM", injectedErr: sentinel}},
		{"delete all commit error", nil, &fakeCompositionTargetTx{activeGen: "gen-1", commitErr: sentinel}},
		{"delete removed error", []reducercrossplane.CompositionTargetKey{key}, &fakeCompositionTargetTx{activeGen: "gen-1", failOnContains: "NOT EXISTS", injectedErr: sentinel}},
		{"upsert query error", []reducercrossplane.CompositionTargetKey{key}, &fakeCompositionTargetTx{activeGen: "gen-1", failOnContains: "INSERT INTO", injectedErr: sentinel}},
		{"upsert scan error", []reducercrossplane.CompositionTargetKey{key}, &fakeCompositionTargetTx{activeGen: "gen-1", insertedFlags: []bool{true}, upsertScanErr: sentinel}},
		{"upsert iter error", []reducercrossplane.CompositionTargetKey{key}, &fakeCompositionTargetTx{activeGen: "gen-1", insertedFlags: []bool{true}, upsertIterErr: sentinel}},
		{"commit error", []reducercrossplane.CompositionTargetKey{key}, &fakeCompositionTargetTx{activeGen: "gen-1", insertedFlags: []bool{false}, commitErr: sentinel}},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			s := NewCrossplaneCompositionTargetStore(&fakeTransactionalDB{tx: tc.tx})
			if hasNew, err := s.ReplaceScopeTargets(ctx, "scope-a", "gen-1", tc.targets); hasNew || !errors.Is(err, sentinel) {
				t.Fatalf("%s: = (%v, %v), want (false, errors.Is(sentinel))", tc.name, hasNew, err)
			}
		})
	}
}

func TestNormalizeCompositionTargetKeys(t *testing.T) {
	t.Parallel()

	got := normalizeCompositionTargetKeys([]reducercrossplane.CompositionTargetKey{
		{CompositeGroup: " ", CompositeKind: "XEmpty"},
		{CompositeGroup: "b.example.org", CompositeKind: " "},
		{CompositeGroup: "b.example.org", CompositeKind: "XTwo"},
		{CompositeGroup: "b.example.org", CompositeKind: "XAlpha"},
		{CompositeGroup: "a.example.org", CompositeKind: "XOne"},
		{CompositeGroup: "b.example.org", CompositeKind: "XTwo"},
	})
	want := []reducercrossplane.CompositionTargetKey{
		{CompositeGroup: "a.example.org", CompositeKind: "XOne"},
		{CompositeGroup: "b.example.org", CompositeKind: "XAlpha"},
		{CompositeGroup: "b.example.org", CompositeKind: "XTwo"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("normalizeCompositionTargetKeys() = %+v, want %+v", got, want)
	}
	if gotEmpty := normalizeCompositionTargetKeys(nil); gotEmpty != nil {
		t.Fatalf("normalizeCompositionTargetKeys(nil) = %+v, want nil", gotEmpty)
	}
}

func TestRecordTargetsAndPagesEmitsCompositionReadLabel(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	instruments, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments(): %v", err)
	}

	sweeper := CrossplaneSatisfiedByRedriveSweeper{Instruments: instruments}
	sweeper.recordTargetsAndPages(context.Background(), CrossplaneRedriveSweepResult{
		TargetsEnqueued:            6,
		PagesProcessed:             5,
		DeltaBaseTargetsEnqueued:   2,
		DeltaBasePagesProcessed:    1,
		CompositionTargetsEnqueued: 3,
		CompositionPagesProcessed:  2,
	})

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect(): %v", err)
	}

	gotTargets := map[string]int64{}
	gotPages := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				readVal, _ := dp.Attributes.Value(attribute.Key("read"))
				switch m.Name {
				case "eshu_dp_crossplane_redrive_targets_enqueued_total":
					gotTargets[readVal.AsString()] = dp.Value
				case "eshu_dp_crossplane_redrive_pages_processed_total":
					gotPages[readVal.AsString()] = dp.Value
				}
			}
		}
	}
	if gotTargets["active"] != 1 || gotTargets["delta_base"] != 2 || gotTargets["composition"] != 3 {
		t.Fatalf("targets metric = %v, want active=1 delta_base=2 composition=3", gotTargets)
	}
	if gotPages["active"] != 2 || gotPages["delta_base"] != 1 || gotPages["composition"] != 2 {
		t.Fatalf("pages metric = %v, want active=2 delta_base=1 composition=2", gotPages)
	}
}
