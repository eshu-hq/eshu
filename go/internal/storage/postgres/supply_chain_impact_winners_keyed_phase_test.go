// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// phaseFakeResult is the sql.Result of the fake transaction's Exec statements.
type phaseFakeResult struct{ rows int64 }

func (phaseFakeResult) LastInsertId() (int64, error)   { return 0, nil }
func (r phaseFakeResult) RowsAffected() (int64, error) { return r.rows, nil }

// phaseFakeRows is one scripted row (or none) for a QueryContext statement.
type phaseFakeRows struct {
	row    []any
	served bool
}

func (r *phaseFakeRows) Next() bool {
	if r.row == nil || r.served {
		return false
	}
	r.served = true
	return true
}

func (r *phaseFakeRows) Scan(dest ...any) error {
	if len(dest) != len(r.row) {
		return fmt.Errorf("scan: %d destinations for %d values", len(dest), len(r.row))
	}
	for i, d := range dest {
		switch p := d.(type) {
		case *bool:
			*p = r.row[i].(bool)
		case *string:
			*p = r.row[i].(string)
		case *int64:
			*p = r.row[i].(int64)
		case *sql.NullTime:
			*p = sql.NullTime{}
		case *time.Time:
			*p = r.row[i].(time.Time)
		case *sql.NullInt64:
			// The staging residual read (#11129) scans two NullInt64 depth
			// columns the phase fixtures do not script; they read as NULL.
			if v, ok := r.row[i].(sql.NullInt64); ok {
				*p = v
			} else {
				*p = sql.NullInt64{}
			}
		case *sql.NullString:
			*p = r.row[i].(sql.NullString)
		default:
			return fmt.Errorf("scan: unsupported destination %T", d)
		}
	}
	return nil
}

func (*phaseFakeRows) Err() error   { return nil }
func (*phaseFakeRows) Close() error { return nil }

// phaseFakeTx scripts the keyed tick's statements by their SQL text. delay
// slows one statement and failOn fails one, so a test can prove the time of a
// failed phase is still recorded. rollbacks counts Rollback calls, so a test
// can prove the tick never leaks the transaction that holds the resweep lock.
// queries records every statement the tick ran, in order, so a test can pin
// statement ordering (#10706 F1: the tick-clock read precedes admission).
type phaseFakeTx struct {
	claimed    bool
	consumed   int64
	identifier int64
	stored     int64
	scanned    int64
	// skippedNotInChunk and skippedMismatch script the #9975 settle skip
	// counts the applied drain reports after it deletes.
	skippedNotInChunk int64
	skippedMismatch   int64
	delay             map[string]time.Duration
	failOn            string
	commitErr         error
	rollbacks         int
	queries           []string
	// contract is the stored (version, hash) row the #11117 re-read sees;
	// nil reports a matching contract.
	contract []any
	// affected scripts RowsAffected per Exec statement (the convert count).
	affected map[string]int64
	// sweepPeek scripts the #11119 rule-A sweep-row read (running, target);
	// nil reads as no sweep row. startArgs records the sweep start's
	// arguments.
	sweepPeek []any
	startArgs []any
	// gateReady scripts the supports-ready gate read (#11119: the keyed-cap
	// start reads it under the lock); false reads as a closed gate.
	gateReady bool
}

func (tx *phaseFakeTx) step(query string) error {
	time.Sleep(tx.delay[query])
	if tx.failOn == query {
		return errors.New("scripted statement failure")
	}
	return nil
}

func (tx *phaseFakeTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	if err := tx.step(query); err != nil {
		return nil, err
	}
	tx.queries = append(tx.queries, query)
	return phaseFakeResult{rows: tx.affected[query]}, nil
}

func (tx *phaseFakeTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	if err := tx.step(query); err != nil {
		return nil, err
	}
	tx.queries = append(tx.queries, query)
	switch query {
	case peekWinnersFullSweepSQL:
		return &phaseFakeRows{row: tx.sweepPeek}, nil
	case selectWinnersFullSweepSQL:
		return &fullSweepRow{values: fullSweepRowValues(winnersFullSweep{FullID: 1})}, nil
	case startWinnersFullSweepSQL:
		tx.startArgs = args
		return &fullSweepRow{values: fullSweepRowValues(winnersFullSweep{
			FullID: 2, Running: true,
			TargetContract: SupplyChainImpactWinnersContractVersion, SupportsReady: true, SStart: phaseFakeNow,
			PrevWatermark: phaseFakeCommitted, StartedAt: phaseFakeNow, Reason: "keyed_cap",
		})}, nil
	case tryClaimSupplyChainImpactWinnersResweepSQL:
		return &phaseFakeRows{row: []any{tx.claimed}}, nil
	case countWinnersKeyedConsumedSQL:
		return &phaseFakeRows{row: []any{tx.consumed}}, nil
	case selectWinnersKeyedScopePairsSQL:
		// The scripted windows hold fact rows only (#11836): no scope pair
		// to expand.
		return &phaseFakeRows{}, nil
	case selectWinnersStagingCollapseBoundSQL:
		// The fake queue always holds two staged rows (seqs 1..7) under the
		// test default budget, so every tick exercises both merge arms.
		return &phaseFakeRows{row: []any{int64(2), int64(1), int64(7)}}, nil
	case readWinnersStagingWorkMemSQL, restoreWinnersStagingWorkMemSQL:
		return &phaseFakeRows{row: []any{"4MB"}}, nil
	case setWinnersStagingWorkMemSQL:
		return &phaseFakeRows{row: []any{winnersStagingCollapseWorkMem}}, nil
	case collapseWinnersStagingFactSQL:
		return &phaseFakeRows{row: []any{int64(2), int64(2)}}, nil
	case collapseWinnersStagingScopeSQL:
		return &phaseFakeRows{row: []any{int64(0), int64(0)}}, nil
	case selectWinnersStagingResidualSQL:
		return &phaseFakeRows{row: []any{int64(0), nil, nil, nil}}, nil
	case selectWinnersKeyedChunkIdentsSQL:
		return &phaseFakeRows{row: []any{"pkg:npm/fake", "repo-fake", "", "CVE-2026-1", ""}}, nil
	case countWinnersKeyedActiveFactsSQL:
		return &phaseFakeRows{row: []any{int64(1)}}, nil
	case countWinnersKeyedScannedCopiesSQL:
		return &phaseFakeRows{row: []any{tx.scanned}}, nil
	case deleteWinnersKeyedAppliedDirtySQL, deleteWinnersKeyedAllDirtySQL:
		return &phaseFakeRows{row: []any{telemetry.SupplyChainImpactWinnersSourceActivation, tx.consumed}}, nil
	case countWinnersKeyedSettleSkippedNotInChunkSQL:
		return &phaseFakeRows{row: []any{tx.skippedNotInChunk}}, nil
	case countWinnersKeyedSettleSkippedVersionMismatchSQL:
		return &phaseFakeRows{row: []any{tx.skippedMismatch}}, nil
	case countWinnersKeyedRemainingSQL:
		return &phaseFakeRows{row: []any{int64(0)}}, nil
	case countWinnersKeyedIdentsSQL:
		return &phaseFakeRows{row: []any{tx.identifier}}, nil
	case winnersKeyedStoredEstimateSQL:
		return &phaseFakeRows{row: []any{tx.stored}}, nil
	case stampWinnersWatermarkSQL:
		return &phaseFakeRows{row: []any{int64(0)}}, nil
	case wakeWinnersWatermarkQuery:
		// #10876: every committed keyed tick wakes the advisory waits its
		// stamp covers in-transaction. No waits are parked in these
		// fixtures, so the wake is a no-op (0, 0).
		return &phaseFakeRows{row: []any{int64(0), int64(0)}}, nil
	case selectSupplyChainImpactWinnersContractSQL:
		if tx.contract != nil {
			return &phaseFakeRows{row: tx.contract}, nil
		}
		return &phaseFakeRows{row: []any{sql.NullInt64{Int64: SupplyChainImpactWinnersContractVersion, Valid: true}, sql.NullString{String: supplyChainImpactWinnersContractHash, Valid: true}}}, nil
	case selectWinnersKeyedTickClockSQL:
		return &phaseFakeRows{row: []any{phaseFakeNow}}, nil
	case selectWinnersKeyedRemainingMinSQL:
		return &phaseFakeRows{row: []any{nil}}, nil
	case selectWinnersWatermarkSQL:
		return &phaseFakeRows{row: []any{phaseFakeCommitted}}, nil
	case applyWinnersKeyedSQL:
		return &phaseFakeRows{row: []any{int64(1), int64(0), int64(0), int64(0), int64(1), int64(0)}}, nil
	case applyWinnersFullChunkSQL:
		return &phaseFakeRows{row: []any{int64(1), int64(0), int64(0), int64(0)}}, nil
	case supplyChainImpactSupportsReadySQL:
		return &phaseFakeRows{row: []any{tx.gateReady}}, nil
	case selectWinnersFullChunkPageSQL:
		return &phaseFakeRows{}, nil
	case stampWinnersFullWatermarkSQL:
		return &phaseFakeRows{row: []any{phaseFakeNow}}, nil
	}
	return nil, fmt.Errorf("unscripted query %q", query)
}

func (tx *phaseFakeTx) Commit() error { return tx.commitErr }

func (tx *phaseFakeTx) Rollback() error {
	tx.rollbacks++
	return nil
}

// phaseFakeNow is the scripted DB clock every fake keyed tick reads, and
// phaseFakeCommitted is the committed watermark the re-read observes. They
// deliberately differ, the way GREATEST keeps a previous watermark ahead of
// the stamp input, so a test can prove the result reports the committed
// value rather than echoing the stamp (#10706 F4). The phase tests pin
// statement shape and phase samples, not stamp values.
var phaseFakeNow = time.Date(2026, 11, 2, 9, 1, 0, 0, time.UTC)

// phaseFakeCommitted is the scripted committed watermark: ahead of the tick
// clock, the way a GREATEST-kept previous watermark survives a stamp.
var phaseFakeCommitted = time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)

// phaseFakeDB hands the one scripted transaction to ResweepWinnersKeyed, or
// fails Begin with beginErr.
type phaseFakeDB struct {
	tx       *phaseFakeTx
	beginErr error
}

func (phaseFakeDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("keyed tick must read through its transaction")
}

func (d phaseFakeDB) Begin(context.Context) (db.Transaction, error) {
	if d.beginErr != nil {
		return nil, d.beginErr
	}
	return d.tx, nil
}

// tickPhaseSamples returns the tick-phase histogram's sample count and summed
// seconds by phase label.
func tickPhaseSamples(t *testing.T, reader *sdkmetric.ManualReader) (counts map[string]uint64, seconds map[string]float64) {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	counts, seconds = map[string]uint64{}, map[string]float64{}
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if !ok || m.Name != "eshu_dp_supply_chain_impact_winners_tick_phase_duration_seconds" {
				continue
			}
			for _, dp := range hist.DataPoints {
				phase, _ := dp.Attributes.Value("phase")
				counts[phase.AsString()] += dp.Count
				seconds[phase.AsString()] += dp.Sum
				if got := dp.Attributes.Len(); got != 1 {
					t.Errorf("tick phase sample has %d attributes, want only phase", got)
				}
			}
		}
	}
	return counts, seconds
}

func newPhaseStore(t *testing.T, tx *phaseFakeTx) (SupplyChainImpactWinnersStore, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return NewSupplyChainImpactWinnersStore(phaseFakeDB{tx: tx}).WithInstruments(inst), reader
}

// TestResweepWinnersKeyedRecordsOneSamplePerPhase pins #9975: a keyed tick
// records one duration sample for each phase it ran, under a closed phase label,
// so an operator can tell a slow read from a slow write. The phases a tick did
// not reach record nothing.
func TestResweepWinnersKeyedRecordsOneSamplePerPhase(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		tx            phaseFakeTx
		want          []string
		wantRollbacks int
	}{
		{
			name: "keyed apply",
			tx:   phaseFakeTx{claimed: true, consumed: 3, identifier: 3, stored: 100},
			want: []string{"claim", "collapse", "consume", "build_idents", "build_active_facts", "apply", "commit"},
		},
		{
			name: "idle tick stamps the watermark",
			tx:   phaseFakeTx{claimed: true},
			want: []string{"claim", "collapse", "consume", "stamp", "commit"},
		},
		{
			// #11119 rule B: the tick starts the bounded full sweep and
			// commits; the continued sweep's step transaction (closed gate
			// in this fake) adds the second rollback.
			name:          "over the cap starts the bounded full sweep",
			tx:            phaseFakeTx{claimed: true, consumed: 3, identifier: defaultWinnersKeyedMaxIdentifiers + 1, stored: 1000000, gateReady: true},
			want:          []string{"claim", "collapse", "consume", "build_idents", "sweep_start", "commit"},
			wantRollbacks: 2,
		},
		{
			name: "lock held by another resweep",
			tx:   phaseFakeTx{claimed: false},
			want: []string{"claim"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tx := tt.tx
			store, reader := newPhaseStore(t, &tx)
			if _, err := store.ResweepWinnersKeyed(context.Background()); err != nil {
				t.Fatalf("ResweepWinnersKeyed() error = %v", err)
			}
			counts, _ := tickPhaseSamples(t, reader)
			want := map[string]uint64{}
			for _, phase := range tt.want {
				want[phase] = 1
			}
			if !reflect.DeepEqual(counts, want) {
				t.Errorf("tick phase samples = %v, want %v", counts, want)
			}
			// A tick that began a transaction rolls it back exactly once: after
			// a commit it is a no-op, and on a held lock it releases the claim.
			wantRollbacks := max(tt.wantRollbacks, 1)
			if tx.rollbacks != wantRollbacks {
				t.Errorf("Rollback calls = %d, want %d", tx.rollbacks, wantRollbacks)
			}
		})
	}
}

// TestResweepWinnersKeyedRecordsScannedCopies pins #11308: a keyed tick
// records how many pre-filter copies the identifier probe scanned, beside the
// kept rows, so the tick log alone attributes cost-per-copy against
// kept-rows-per-identifier.
func TestResweepWinnersKeyedRecordsScannedCopies(t *testing.T) {
	t.Parallel()

	tx := &phaseFakeTx{claimed: true, consumed: 3, identifier: 3, stored: 100, scanned: 187}
	store, _ := newPhaseStore(t, tx)
	res, err := store.ResweepWinnersKeyed(context.Background())
	if err != nil {
		t.Fatalf("ResweepWinnersKeyed() error = %v", err)
	}
	if res.ChunkScannedCopies != 187 {
		t.Errorf("ChunkScannedCopies = %d, want 187 pre-filter copies the probe scanned", res.ChunkScannedCopies)
	}
	if res.ChunkKeptRows != 1 {
		t.Errorf("ChunkKeptRows = %d, want 1: recording the scan must not change the kept count", res.ChunkKeptRows)
	}
}

// TestWinnersScannedCopiesProbeMatchesActiveFactsProbe pins that the
// pre-filter scan count attributes the same copies as the keyed active-facts
// build (#11308, single-probe 2026-11-24): the five index equalities must
// read byte-identical in the narrow probe, and the scanned-copies count must
// read the narrow table the build persisted — never a second probe — so a
// later edit to the probe cannot silently split what the tick builds from
// what it attributes. Since #10880 PR-C1 the production probe reads the
// finding supports instead of fact_records, so the supports-swapped shapes
// carry no finding-kind or tombstone filter (a support exists only for a
// live finding); the legacy base keeps both filters for the audit shapes
// that still read fact_records.
func TestWinnersScannedCopiesProbeMatchesActiveFactsProbe(t *testing.T) {
	t.Parallel()

	// The production narrow shapes — the whole-chunk supports build and the
	// budgeted per-identifier probes — must carry the same five index
	// equalities over the supports table, so the tick cannot silently split
	// from the whole-chunk build the audit and the contract pin run.
	for _, stmt := range map[string]string{
		"whole-chunk supports build": buildWinnersKeyedNarrowFromSupportsSQL,
		"budgeted probe":             insertWinnersKeyedNarrowBatchSQL,
	} {
		for _, frag := range []string{
			"FROM " + winnersSupportsTable + " AS f",
			"(f.payload->>'package_id' = ident.package_id OR (ident.package_id = '' AND (f.payload->>'package_id') IS NULL))",
			"(f.payload->>'repository_id' = ident.repository_id OR (ident.repository_id = '' AND (f.payload->>'repository_id') IS NULL))",
			"(f.payload->>'subject_digest' = ident.subject_digest OR (ident.subject_digest = '' AND (f.payload->>'subject_digest') IS NULL))",
			"COALESCE(NULLIF(f.payload->>'cve_id', ''), NULLIF(f.payload->>'advisory_id', ''), '') = ident.c0",
			"COALESCE(f.payload->>'advisory_id', '') = ident.advisory_id",
		} {
			if !strings.Contains(stmt, frag) {
				t.Errorf("narrow probe lost the probe fragment %q", frag)
			}
		}
		if strings.Contains(stmt, "f.fact_kind") || strings.Contains(stmt, "f.is_tombstone") {
			t.Errorf("supports narrow probe carries a fact_records-only filter")
		}
	}
	// The budgeted probe derives from the same legacy body as the
	// whole-chunk build: reversing the supports swaps must restore every
	// legacy fragment, so a later edit cannot silently split the two shapes.
	// The triple legs carry the ruled leniency arms (Refs #11691).
	for _, frag := range []string{
		"FROM fact_records AS f",
		"(f.payload->>'package_id' = ident.package_id OR (ident.package_id = '' AND (f.payload->>'package_id') IS NULL))",
		"(f.payload->>'repository_id' = ident.repository_id OR (ident.repository_id = '' AND (f.payload->>'repository_id') IS NULL))",
		"(f.payload->>'subject_digest' = ident.subject_digest OR (ident.subject_digest = '' AND (f.payload->>'subject_digest') IS NULL))",
		"COALESCE(NULLIF(f.payload->>'cve_id', ''), NULLIF(f.payload->>'advisory_id', ''), '') = ident.c0",
		"COALESCE(f.payload->>'advisory_id', '') = ident.advisory_id",
		"f.fact_kind = 'reducer_supply_chain_impact_finding'",
		"f.is_tombstone = FALSE",
	} {
		if reversed := reverseWinnersSupportsInput(insertWinnersKeyedNarrowBatchSQL); !strings.Contains(reversed, frag) {
			t.Errorf("budgeted probe reversed to legacy lost the probe fragment %q", frag)
		}
	}
	if !strings.Contains(buildWinnersKeyedNarrowSQL, winnersKeyedIdentsTable) {
		t.Errorf("whole-chunk build does not read the identifier table %q", winnersKeyedIdentsTable)
	}
	if !strings.Contains(insertWinnersKeyedNarrowBatchSQL, winnersKeyedBatchIdentsTable) {
		t.Errorf("budgeted probe does not read the staging table %q", winnersKeyedBatchIdentsTable)
	}
	// The budgeted CREATE is literal SQL (the DDL parity scan reads only
	// literals), so its columns are pinned to the probe output list here:
	// each probe output column is declared with its fact_records type, and
	// the probe selects each declared column from the copy side.
	for _, col := range strings.Split(winnersKeyedNarrowColumns, ", ") {
		if !strings.Contains(createWinnersKeyedNarrowSQL, col+" text") {
			t.Errorf("narrow CREATE does not declare probe output column %q", col)
		}
		if !strings.Contains(insertWinnersKeyedNarrowBatchSQL, "fact."+col) {
			t.Errorf("budgeted probe does not select probe output column %q", col)
		}
	}
	if strings.Contains(countWinnersKeyedScannedCopiesSQL, "CROSS JOIN LATERAL") {
		t.Errorf("scanned-copies count re-runs the lateral probe instead of reading the narrow table")
	}
	if !strings.Contains(countWinnersKeyedScannedCopiesSQL, winnersKeyedNarrowTable) {
		t.Errorf("scanned-copies count does not read the narrow table %q", winnersKeyedNarrowTable)
	}
	if !strings.Contains(buildWinnersKeyedActiveFactsSQL, winnersKeyedNarrowTable) {
		t.Errorf("active-facts build does not read the narrow table %q", winnersKeyedNarrowTable)
	}
}

// TestResweepWinnersKeyedRecordsTheTimeOfAFailedPhase pins that a statement
// that fails still leaves its phase sample, with the time it spent, and that
// no later phase records anything. A tick that dies in the apply is the slow
// one an operator most needs to see.
func TestResweepWinnersKeyedRecordsTheTimeOfAFailedPhase(t *testing.T) {
	t.Parallel()

	const spent = 30 * time.Millisecond
	tests := []struct {
		name   string
		failOn string
		phase  string
		want   []string
		// idle scripts a tick that consumed nothing, so it stamps the
		// watermark; overCap scripts one whose identifier set is over the cap,
		// so it starts the bounded full sweep (#11119 rule B).
		idle, overCap bool
	}{
		{"claim", tryClaimSupplyChainImpactWinnersResweepSQL, "claim", []string{"claim"}, false, false},
		{"collapse", selectWinnersStagingCollapseBoundSQL, "collapse", []string{"claim", "collapse"}, false, false},
		{"consume", admitWinnersKeyedWindowSQL, "consume", []string{"claim", "collapse", "consume"}, false, false},
		{"build_idents", buildWinnersKeyedIdentsSQL, "build_idents", []string{"claim", "collapse", "consume", "build_idents"}, false, false},
		{"build_active_facts", addWinnersKeyedOperatorFactsNarrowFromSupportsSQL, "build_active_facts", []string{"claim", "collapse", "consume", "build_idents", "build_active_facts"}, false, false},
		{"scanned copies count", countWinnersKeyedScannedCopiesSQL, "build_active_facts", []string{"claim", "collapse", "consume", "build_idents", "build_active_facts"}, false, false},
		{"apply", applyWinnersKeyedSQL, "apply", []string{"claim", "collapse", "consume", "build_idents", "build_active_facts", "apply"}, false, false},
		{"stamp", stampWinnersWatermarkSQL, "stamp", []string{"claim", "collapse", "consume", "stamp"}, true, false},
		{"sweep_start", startWinnersFullSweepSQL, "sweep_start", []string{"claim", "collapse", "consume", "build_idents", "sweep_start"}, false, true},
		{"commit", "", "commit", []string{"claim", "collapse", "consume", "build_idents", "build_active_facts", "apply", "commit"}, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tx := &phaseFakeTx{claimed: true, consumed: 2, identifier: 2, stored: 100, failOn: tt.failOn}
			if tt.idle {
				tx.consumed = 0
			}
			if tt.overCap {
				tx.identifier, tx.stored, tx.gateReady = defaultWinnersKeyedMaxIdentifiers+1, 1000000, true
			}
			if tt.name == "commit" {
				tx.commitErr = errors.New("commit failed")
			}
			if tt.failOn != "" {
				tx.delay = map[string]time.Duration{tt.failOn: spent}
			}
			store, reader := newPhaseStore(t, tx)
			if _, err := store.ResweepWinnersKeyed(context.Background()); err == nil {
				t.Fatal("ResweepWinnersKeyed() error = nil, want the scripted failure")
			}
			counts, seconds := tickPhaseSamples(t, reader)
			want := map[string]uint64{}
			for _, phase := range tt.want {
				want[phase] = 1
			}
			if !reflect.DeepEqual(counts, want) {
				t.Errorf("tick phase samples = %v, want %v", counts, want)
			}
			if tt.failOn != "" && seconds[tt.phase] < spent.Seconds() {
				t.Errorf("failed phase %s recorded %.4f s, want at least %.4f s", tt.phase, seconds[tt.phase], spent.Seconds())
			}
			// A failure in any phase must still release the transaction, or it
			// would hold the resweep try-lock and a pooled connection.
			if tx.rollbacks != 1 {
				t.Errorf("Rollback calls = %d, want 1", tx.rollbacks)
			}
		})
	}
}

// TestResweepWinnersKeyedBeginFailureRollsBackNothing pins that a tick whose
// Begin fails owns no transaction: it records the claim time, returns the
// begin error, and never calls Rollback.
func TestResweepWinnersKeyedBeginFailureRollsBackNothing(t *testing.T) {
	t.Parallel()

	tx := &phaseFakeTx{claimed: true}
	beginErr := errors.New("begin refused")
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	store := NewSupplyChainImpactWinnersStore(phaseFakeDB{tx: tx, beginErr: beginErr}).WithInstruments(inst)
	if _, err := store.ResweepWinnersKeyed(context.Background()); !errors.Is(err, beginErr) {
		t.Fatalf("ResweepWinnersKeyed() error = %v, want %v", err, beginErr)
	}
	if tx.rollbacks != 0 {
		t.Errorf("Rollback calls = %d, want 0 when Begin failed", tx.rollbacks)
	}
	counts, _ := tickPhaseSamples(t, reader)
	if want := map[string]uint64{"claim": 1}; !reflect.DeepEqual(counts, want) {
		t.Errorf("tick phase samples = %v, want %v", counts, want)
	}
}

// TestResweepWinnersKeyedWithoutInstrumentsRunsUnchanged pins that a store
// with no instruments (every existing caller and test) behaves as before.
func TestResweepWinnersKeyedWithoutInstrumentsRunsUnchanged(t *testing.T) {
	t.Parallel()

	tx := &phaseFakeTx{claimed: true, consumed: 3, identifier: 3, stored: 100}
	got, err := NewSupplyChainImpactWinnersStore(phaseFakeDB{tx: tx}).ResweepWinnersKeyed(context.Background())
	if err != nil {
		t.Fatalf("ResweepWinnersKeyed() error = %v", err)
	}
	if got.Path != telemetry.SupplyChainImpactWinnersPathKeyed || got.Identifiers != 3 || got.Inserted != 1 || got.Keys != 1 {
		t.Errorf("result = %+v, want a keyed apply of 3 identifiers", got)
	}
}

// TestResweepWinnersKeyedReadsTickClockBeforeAdmission pins the #10706 stamp
// ordering: one tick reads the DB-clock tick stamp exactly once, before it
// admits the dirty window, on the idle, drained-keyed and over-cap sweep-start
// paths alike (the sweep start's S_start is this same stamp, #11119 rule B). A row that commits mid-tick carries a later captured_at than any
// stamp the tick can write, so the stamp never covers a capture the tick did
// not see.
func TestResweepWinnersKeyedReadsTickClockBeforeAdmission(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		tx   phaseFakeTx
	}{
		{"idle tick stamps S", phaseFakeTx{claimed: true}},
		{"drained keyed tick stamps S", phaseFakeTx{claimed: true, consumed: 3, identifier: 3, stored: 100}},
		{"over-cap sweep start reads S once", phaseFakeTx{claimed: true, consumed: 3, identifier: defaultWinnersKeyedMaxIdentifiers + 1, stored: 1000000, gateReady: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tx := tt.tx
			store, _ := newPhaseStore(t, &tx)
			if _, err := store.ResweepWinnersKeyed(context.Background()); err != nil {
				t.Fatalf("ResweepWinnersKeyed() error = %v", err)
			}
			var clockIdx, admitIdx, clockCount int
			clockIdx, admitIdx = -1, -1
			for i, q := range tx.queries {
				switch q {
				case selectWinnersKeyedTickClockSQL:
					clockCount++
					if clockIdx < 0 {
						clockIdx = i
					}
				case admitWinnersKeyedWindowSQL:
					if admitIdx < 0 {
						admitIdx = i
					}
				}
			}
			if clockCount != 1 {
				t.Errorf("tick clock reads = %d, want exactly one per tick", clockCount)
			}
			if clockIdx < 0 || admitIdx < 0 || clockIdx > admitIdx {
				t.Errorf("tick clock index = %d, admission index = %d, want the single stamp read before admission", clockIdx, admitIdx)
			}
		})
	}
}

// TestResweepWinnersKeyedReportsCommittedWatermark pins the #10706 F4
// contract: every branch reports the re-read committed watermark, never the
// stamp input. The fake scripts the committed watermark ahead of the tick
// clock, the way GREATEST keeps a previous watermark past a stamp, so a
// branch that echoes its stamp input disagrees with the database.
func TestResweepWinnersKeyedReportsCommittedWatermark(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		tx   phaseFakeTx
	}{
		{"idle tick", phaseFakeTx{claimed: true}},
		{"drained keyed tick", phaseFakeTx{claimed: true, consumed: 3, identifier: 3, stored: 100}},
		// The over-cap tick stamps nothing since #11119 rule B: it starts the
		// bounded sweep, whose final transaction reports the committed
		// watermark (TestFinishWinnersFullSweepDrainsRecordedScopeMarksBeforeTheStamp).
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tx := tt.tx
			store, _ := newPhaseStore(t, &tx)
			got, err := store.ResweepWinnersKeyed(context.Background())
			if err != nil {
				t.Fatalf("ResweepWinnersKeyed() error = %v", err)
			}
			if !got.Watermark.Equal(phaseFakeCommitted) {
				t.Errorf("result watermark = %v, want the re-read committed watermark %v", got.Watermark, phaseFakeCommitted)
			}
		})
	}
}
