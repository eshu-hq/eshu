// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// funnelBatchClaimDB answers the batch claim with fixed claim rows and the
// funnel counts query with one fixed counts row (or scripted errors), so both
// ClaimBatch isolation and SampleClaimBatchFunnel recording are observable
// without a live database.
type funnelBatchClaimDB struct {
	claimRows [][]any
	counts    []int64
	seen      *funnelQueriesSeen
	lastArgs  *[]any
	queryErr  error
	rowsErr   error
	scanErr   error
	emptyRows bool
}

type funnelQueriesSeen struct {
	funnel atomic.Int64
	claim  atomic.Int64
	other  atomic.Int64
}

type funnelFakeRows struct {
	rows    [][]any
	idx     int
	scanErr error
	rowsErr error
}

func (r *funnelFakeRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *funnelFakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.rows[r.idx-1]
	for i := range dest {
		if ptr, ok := dest[i].(*int64); ok {
			*ptr = row[i].(int64)
		}
	}
	return nil
}

func (r *funnelFakeRows) Close() error { return nil }
func (r *funnelFakeRows) Err() error   { return r.rowsErr }

func (f funnelBatchClaimDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	if strings.Contains(query, "batch_claim_funnel_counts") {
		if f.seen != nil {
			f.seen.funnel.Add(1)
		}
		if f.lastArgs != nil {
			*f.lastArgs = append([]any(nil), args...)
		}
		if f.queryErr != nil {
			return nil, f.queryErr
		}
		if f.emptyRows {
			return &funnelFakeRows{rowsErr: f.rowsErr}, nil
		}
		row := make([]any, len(f.counts))
		for i, c := range f.counts {
			row[i] = c
		}
		return &funnelFakeRows{rows: [][]any{row}, scanErr: f.scanErr, rowsErr: f.rowsErr}, nil
	}
	if f.seen != nil {
		if strings.Contains(query, "fact_work_items AS lock_target") {
			f.seen.claim.Add(1)
		} else {
			f.seen.other.Add(1)
		}
	}
	return &fakeRows{rows: f.claimRows}, nil
}

// funnelClaimRow renders one batch-claim intent row for the funnel hermetic
// fake: the sixteen columns scanReducerIntent reads (eleven claim columns,
// the #11184 replay baseline, 0 here, the failure triple, the requeue
// reason, and the payload).
func funnelClaimRow(id string, now time.Time) []any {
	return []any{
		id, "scope-funnel", "gen-funnel", "code_call_materialization",
		int64(1), int64(0), int64(0), now, now, now, now,
		"", "", "",
		nil,
		[]byte(`{"entity_key":"` + id + `","reason":"funnel-proof","fact_id":"f1","source_system":"git"}`),
	}
}

func (f funnelBatchClaimDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, nil
}

func collectFunnelMetrics(t *testing.T, ctx context.Context, reader *sdkmetric.ManualReader) (
	candidates int64, candidatesOK bool,
	representatives int64, representativesOK bool,
	drops map[string]int64,
) {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &collected); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	drops = map[string]int64{}
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch data := m.Data.(type) {
			case metricdata.Histogram[int64]:
				if strings.HasSuffix(m.Name, "reducer_batch_claim_candidates") && len(data.DataPoints) == 1 {
					candidates, candidatesOK = int64(data.DataPoints[0].Sum), true
				}
				if strings.HasSuffix(m.Name, "reducer_batch_claim_representatives") && len(data.DataPoints) == 1 {
					representatives, representativesOK = int64(data.DataPoints[0].Sum), true
				}
			case metricdata.Sum[int64]:
				if !strings.HasSuffix(m.Name, "reducer_batch_claim_drops_total") {
					continue
				}
				for _, point := range data.DataPoints {
					value, ok := point.Attributes.Value("reason")
					if !ok {
						t.Fatalf("drops point without a reason attribute: %+v", point.Attributes)
					}
					drops[value.AsString()] = int64(point.Value)
				}
			}
		}
	}
	return candidates, candidatesOK, representatives, representativesOK, drops
}

// TestClaimBatchNeverRunsFunnelQuery proves the #12919 PR 2 hot-path gate:
// ClaimBatch executes exactly one query (claimReducerWorkBatchQuery) and zero
// funnel queries — emitting zero funnel telemetry — even when
// FunnelTelemetryEnabled is true and all funnel instruments are wired.
func TestClaimBatchNeverRunsFunnelQuery(t *testing.T) {
	t.Parallel()

	for _, enabled := range []bool{false, true} {
		ctx := context.Background()
		reader := sdkmetric.NewManualReader()
		instruments, err := telemetry.NewInstruments(
			sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("batch-claim-hotpath-proof"))
		if err != nil {
			t.Fatalf("NewInstruments: %v", err)
		}

		now := time.Date(2026, time.November, 12, 12, 0, 0, 0, time.UTC)
		seen := &funnelQueriesSeen{}
		queue := ReducerQueue{
			database: funnelBatchClaimDB{
				claimRows: [][]any{
					funnelClaimRow("funnel-hotpath-1", now),
					funnelClaimRow("funnel-hotpath-2", now),
				},
				counts: []int64{16, 2, 1, 11, 10},
				seen:   seen,
			},
			LeaseOwner:             "batch-claim-hotpath-proof",
			LeaseDuration:          time.Minute,
			Now:                    func() time.Time { return now },
			Instruments:            instruments,
			FunnelTelemetryEnabled: enabled,
		}
		intents, err := queue.ClaimBatch(ctx, 8)
		if err != nil {
			t.Fatalf("ClaimBatch(enabled=%v): %v", enabled, err)
		}
		if len(intents) != 2 {
			t.Fatalf("ClaimBatch(enabled=%v) = %d intents, want 2", enabled, len(intents))
		}
		if got := seen.claim.Load(); got != 1 {
			t.Fatalf("ClaimBatch(enabled=%v) issued %d claim queries, want 1", enabled, got)
		}
		if got := seen.funnel.Load(); got != 0 {
			t.Fatalf("ClaimBatch(enabled=%v) issued %d funnel queries, want 0", enabled, got)
		}
		if got := seen.other.Load(); got != 0 {
			t.Fatalf("ClaimBatch(enabled=%v) issued %d unexpected queries, want 0", enabled, got)
		}
		_, candOK, _, repOK, drops := collectFunnelMetrics(t, ctx, reader)
		if candOK || repOK || len(drops) != 0 {
			t.Fatalf("ClaimBatch(enabled=%v) emitted funnel metrics (cand=%v rep=%v drops=%v), want none", enabled, candOK, repOK, drops)
		}
	}
}

// TestSampleClaimBatchFunnelRecordsStageTelemetry proves SampleClaimBatchFunnel
// runs the read-only census query with the queue's lane state, records the
// candidate/representative histograms and three stage drop reasons, omits zero
// drops and batch-limit/lock reasons, and reconciles candidates ==
// representatives + sum(stage_drops).
func TestSampleClaimBatchFunnelRecordsStageTelemetry(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(
		sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("batch-claim-funnel-sampler-proof"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	now := time.Date(2026, time.November, 12, 12, 0, 0, 0, time.UTC)
	seen := &funnelQueriesSeen{}
	var gotArgs []any
	queue := ReducerQueue{
		database: funnelBatchClaimDB{
			counts: []int64{
				14, // candidates in (base rows)
				2,  // not_ready
				1,  // not_representative
				11, // pre_fence
				10, // representatives after fence (live_lease_fence = 1)
			},
			seen:     seen,
			lastArgs: &gotArgs,
		},
		LeaseOwner:    "batch-claim-funnel-sampler",
		LeaseDuration: 2 * time.Minute,
		ClaimDomains:  []reducercontract.Domain{reducercontract.DomainCodeCallMaterialization},
		Now:           func() time.Time { return now },
		Instruments:   instruments,
	}
	sample, err := queue.SampleClaimBatchFunnel(ctx)
	if err != nil {
		t.Fatalf("SampleClaimBatchFunnel: %v", err)
	}
	wantSample := ClaimBatchFunnelSample{
		Candidates:        14,
		NotReady:          2,
		NotRepresentative: 1,
		LiveLeaseFence:    1,
		Representatives:   10,
	}
	if sample != wantSample {
		t.Fatalf("sample = %+v, want %+v", sample, wantSample)
	}
	if seen.funnel.Load() != 1 || seen.claim.Load() != 0 || seen.other.Load() != 0 {
		t.Fatalf("queries seen = funnel:%d claim:%d other:%d, want 1/0/0", seen.funnel.Load(), seen.claim.Load(), seen.other.Load())
	}
	if len(gotArgs) != 4 {
		t.Fatalf("funnel query args len = %d, want 4", len(gotArgs))
	}
	if gotNow, ok := gotArgs[0].(time.Time); !ok || !gotNow.Equal(now) {
		t.Fatalf("arg $1 (now) = %v, want %v", gotArgs[0], now)
	}
	if gotDomains, ok := gotArgs[1].([]string); !ok || !slices.Equal(gotDomains, []string{"code_call_materialization"}) {
		t.Fatalf("arg $2 (domains) = %#v, want [code_call_materialization]", gotArgs[1])
	}
	if gotOwner, ok := gotArgs[2].(string); !ok || gotOwner != "batch-claim-funnel-sampler" {
		t.Fatalf("arg $3 (lease_owner) = %v, want batch-claim-funnel-sampler", gotArgs[2])
	}
	if gotUntil, ok := gotArgs[3].(time.Time); !ok || !gotUntil.Equal(now.Add(2*time.Minute)) {
		t.Fatalf("arg $4 (claim_until) = %v, want %v", gotArgs[3], now.Add(2*time.Minute))
	}

	cand, candOK, rep, repOK, drops := collectFunnelMetrics(t, ctx, reader)
	if !candOK || cand != 14 {
		t.Fatalf("candidates histogram = (%d, %v), want (14, true)", cand, candOK)
	}
	if !repOK || rep != 10 {
		t.Fatalf("representatives histogram = (%d, %v), want (10, true)", rep, repOK)
	}
	wantDrops := map[string]int64{
		telemetry.BatchClaimDropNotReady:          2,
		telemetry.BatchClaimDropNotRepresentative: 1,
		telemetry.BatchClaimDropLiveLeaseFence:    1,
	}
	if len(drops) != len(wantDrops) {
		t.Fatalf("drop reasons = %v, want %v", drops, wantDrops)
	}
	var stageDrops int64
	for reason, want := range wantDrops {
		if got := drops[reason]; got != want {
			t.Fatalf("drop reason %q = %d, want %d", reason, got, want)
		}
		stageDrops += drops[reason]
	}
	if rep+stageDrops != cand {
		t.Fatalf("representatives %d + stage drops %d = %d, want candidates %d", rep, stageDrops, rep+stageDrops, cand)
	}
}

// TestSampleClaimBatchFunnelOmitsZeroDropsAndHandlesNilInstruments pins zero
// drop filtering (only positive drops emit counter points), fence clamping when
// representatives >= preFence, and nil/partial Instruments safety.
func TestSampleClaimBatchFunnelOmitsZeroDropsAndHandlesNilInstruments(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, time.November, 12, 12, 0, 0, 0, time.UTC)

	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(
		sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("batch-claim-funnel-zero-drops"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	queue := ReducerQueue{
		database:      funnelBatchClaimDB{counts: []int64{7, 2, 0, 5, 5}},
		LeaseOwner:    "batch-claim-funnel-zero-drops",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now },
		Instruments:   instruments,
	}
	sample, err := queue.SampleClaimBatchFunnel(ctx)
	if err != nil {
		t.Fatalf("SampleClaimBatchFunnel: %v", err)
	}
	if sample.LiveLeaseFence != 0 {
		t.Fatalf("LiveLeaseFence = %d, want 0", sample.LiveLeaseFence)
	}
	_, _, _, _, drops := collectFunnelMetrics(t, ctx, reader)
	if len(drops) != 1 || drops[telemetry.BatchClaimDropNotReady] != 2 {
		t.Fatalf("zero-drop sample emitted %v, want only not_ready=2", drops)
	}

	// Nil and empty Instruments structs still return the sampled counts cleanly.
	for _, inst := range []*telemetry.Instruments{nil, {}} {
		q := ReducerQueue{
			database:      funnelBatchClaimDB{counts: []int64{4, 1, 0, 3, 3}},
			LeaseOwner:    "batch-claim-funnel-no-inst",
			LeaseDuration: time.Minute,
			Now:           func() time.Time { return now },
			Instruments:   inst,
		}
		got, err := q.SampleClaimBatchFunnel(ctx)
		if err != nil {
			t.Fatalf("SampleClaimBatchFunnel(inst=%v): %v", inst != nil, err)
		}
		if got.Candidates != 4 || got.Representatives != 3 || got.NotReady != 1 {
			t.Fatalf("SampleClaimBatchFunnel(inst=%v) = %+v, want candidates=4 rep=3 not_ready=1", inst != nil, got)
		}
	}
}

// TestSampleClaimBatchFunnelErrorPaths pins error wrapping and nil-DB /
// empty-row failure contracts so every error path surfaces typed causes to the
// snapshot refresher.
func TestSampleClaimBatchFunnelErrorPaths(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, time.November, 12, 12, 0, 0, 0, time.UTC)
	sentinel := errors.New("funnel sentinel failure")

	if _, err := (ReducerQueue{}).SampleClaimBatchFunnel(ctx); err == nil {
		t.Fatal("nil database SampleClaimBatchFunnel error = nil, want error")
	}

	cases := []struct {
		name      string
		db        funnelBatchClaimDB
		wantIsErr bool
	}{
		{name: "query_error", db: funnelBatchClaimDB{queryErr: sentinel}, wantIsErr: true},
		{name: "empty_rows_with_err", db: funnelBatchClaimDB{emptyRows: true, rowsErr: sentinel}, wantIsErr: true},
		{name: "empty_rows_no_err", db: funnelBatchClaimDB{emptyRows: true}, wantIsErr: false},
		{name: "scan_error", db: funnelBatchClaimDB{counts: []int64{1, 0, 0, 1, 1}, scanErr: sentinel}, wantIsErr: true},
		{name: "rows_err_after_scan", db: funnelBatchClaimDB{counts: []int64{1, 0, 0, 1, 1}, rowsErr: sentinel}, wantIsErr: true},
	}
	for _, tc := range cases {
		queue := ReducerQueue{
			database:      tc.db,
			LeaseOwner:    "funnel-err-test",
			LeaseDuration: time.Minute,
			Now:           func() time.Time { return now },
		}
		_, err := queue.SampleClaimBatchFunnel(ctx)
		if err == nil {
			t.Fatalf("%s: SampleClaimBatchFunnel error = nil, want error", tc.name)
		}
		if tc.wantIsErr && !errors.Is(err, sentinel) {
			t.Fatalf("%s: error %v does not wrap sentinel", tc.name, err)
		}
	}
}

// TestClaimBatchFunnelQueryReusesShippedChain pins the box-6 single-source
// contract: the funnel counts query composes the candidate chain and the
// active-work scan from the same Go sources as the shipped claim, so a
// future gate edit lands in both. A hand-copied funnel that drifts from
// admission fails here instead of silently misattributing drops.
func TestClaimBatchFunnelQueryReusesShippedChain(t *testing.T) {
	t.Parallel()

	chain := reducerClaimBatchCandidateChainCTEs()
	if !strings.Contains(claimReducerWorkBatchQuery, chain) {
		t.Fatal("shipped batch claim does not contain reducerClaimBatchCandidateChainCTEs() verbatim: " +
			"the funnel chain must generate from the same Go source as the claim")
	}
	for _, half := range []string{
		reducerClaimBatchUpstreamCTEs(),
		reducerClaimBatchRepresentativeCTEs(),
	} {
		if !strings.Contains(claimReducerWorkBatchQuery, half) {
			t.Fatal("shipped batch claim does not contain a chain half verbatim: " +
				"the funlen split must rejoin without changing the claim text")
		}
		if !strings.Contains(reducerClaimBatchFunnelQuery, half) {
			t.Fatal("funnel counts query does not contain a chain half verbatim")
		}
	}
	for name, query := range map[string]string{
		"batch": claimReducerWorkBatchQuery, "funnel": reducerClaimBatchFunnelQuery,
	} {
		if !strings.Contains(query, reducerClaimActiveReducerWorkCTE()) {
			t.Fatalf("%s does not contain reducerClaimActiveReducerWorkCTE() verbatim", name)
		}
		if strings.Index(query, reducerClaimActiveReducerWorkCTE()) > strings.Index(query, reducerClaimStaleGateCTEs()) {
			t.Fatalf("%s declares the stale gate ahead of active_reducer_work", name)
		}
	}
	if !strings.Contains(reducerClaimBatchFunnelQuery, chain) {
		t.Fatal("funnel counts query does not contain the candidate chain verbatim")
	}
	for _, cte := range []string{
		"base AS MATERIALIZED (",
		"reps_ranked AS MATERIALIZED (",
		"reps AS MATERIALIZED (",
		"source_heads AS MATERIALIZED (",
		"candidate AS (",
	} {
		if !strings.Contains(chain, cte) {
			t.Fatalf("funnel chain missing %q: the funnel must count the stages the claim admits", cte)
		}
	}
}

// TestClaimBatchFunnelQueryIsReadOnly is the F1 hermetic guard for #10565:
// the funnel census must replay the claim's stale fence without executing
// any write. A data-modifying CTE runs on every claim even when nothing
// reads it, so any data-modifying statement in this text reintroduces a
// write pass F1 removes. Since #10863 the fence itself is read-only in
// both statements, so the census composes the claim's gate CTEs verbatim;
// the final assertion keeps the guard non-vacuous: the standalone periodic
// sweep still carries the terminalizing UPDATE, so a guard that cannot
// see one proves nothing.
func TestClaimBatchFunnelQueryIsReadOnly(t *testing.T) {
	t.Parallel()

	stripped := stripSQLComments(reducerClaimBatchFunnelQuery)
	for _, banned := range []string{
		"UPDATE",
		"DELETE FROM",
		"INSERT INTO",
		"FOR NO KEY UPDATE",
		"FOR UPDATE OF",
		"FOR UPDATE",
		"FOR SHARE",
		"FOR KEY SHARE",
		"SKIP LOCKED",
	} {
		if strings.Contains(stripped, banned) {
			t.Fatalf("funnel counts query contains data-modifying %q: it must stay a pure SELECT census", banned)
		}
	}
	for _, want := range []string{
		reducerClaimStaleGateCTEs(),
		"stale_gate_rows AS MATERIALIZED (",
		"stale_reducer_candidates AS MATERIALIZED (",
	} {
		if !strings.Contains(reducerClaimBatchFunnelQuery, want) {
			t.Fatalf("funnel counts query missing stale-gate piece %q: the exclusion set must be the claim's gate verbatim", want)
		}
	}
	if strings.Contains(reducerClaimBatchFunnelQuery, "UPDATE fact_work_items AS stale") {
		t.Fatal("funnel counts query contains the sweep UPDATE: it must stay a pure SELECT census")
	}
	if strings.Contains(claimReducerWorkBatchQuery, "UPDATE fact_work_items AS stale") {
		t.Fatal("shipped claim regained the in-claim sweep UPDATE: #10863 keeps terminalization in the periodic sweep only")
	}
	if !strings.Contains(supersedeStaleReducerGenerationsQuery, "UPDATE fact_work_items AS stale") {
		t.Fatal("standalone sweep lost its terminalizing UPDATE: the read-only guard above is vacuous without a mutating reference")
	}
}
