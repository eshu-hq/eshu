// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestRetractLegacyVulnIntelRefusesWithoutDatabase is the fail-closed unit
// proof: with no database the sweep reports an error and touches nothing.
func TestRetractLegacyVulnIntelRefusesWithoutDatabase(t *testing.T) {
	t.Parallel()

	store := supplychainindex.NewStore(nil)
	res, err := store.RetractLegacyVulnIntelSupportsBatch(context.Background(), 10, 100)
	if err == nil {
		t.Fatal("RetractLegacyVulnIntelSupportsBatch(nil DB) succeeded, want database-required error")
	}
	if !strings.Contains(err.Error(), "database is required") {
		t.Fatalf("error = %v, want database-required", err)
	}
	if res.RowsDeleted != 0 || res.ScopesDrained != 0 || res.Complete {
		t.Fatalf("result = %+v, want zero result on fail-closed refusal", res)
	}
}

var errLegacyRetractSentinel = errors.New("sentinel probe failure")

type legacyRetractQueryResp struct {
	rows    [][]any
	err     error
	scanErr error
	iterErr error
}

type legacyRetractFakeRows struct {
	rows     [][]any
	scanErr  error
	iterErr  error
	index    int
	scanned  int
	scanFail bool
}

func (r *legacyRetractFakeRows) Next() bool { return r.index < len(r.rows) }

func (r *legacyRetractFakeRows) Scan(dest ...any) error {
	if r.scanErr != nil && !r.scanFail {
		r.scanFail = true
		return r.scanErr
	}
	if r.index >= len(r.rows) {
		return errors.New("scan called without row")
	}
	row := r.rows[r.index]
	if len(dest) != len(row) {
		return errors.New("scan destination count mismatch")
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			value, ok := row[i].(string)
			if !ok {
				return errors.New("row type is not string")
			}
			*target = value
		case *bool:
			value, ok := row[i].(bool)
			if !ok {
				return errors.New("row type is not bool")
			}
			*target = value
		case *int:
			value, ok := row[i].(int64)
			if !ok {
				return errors.New("row type is not int64 for int target")
			}
			*target = int(value)
		case *int64:
			value, ok := row[i].(int64)
			if !ok {
				return errors.New("row type is not int64")
			}
			*target = value
		default:
			return errors.New("unsupported scan target")
		}
	}
	r.index++
	r.scanned++
	return nil
}

func (r *legacyRetractFakeRows) Err() error { return r.iterErr }

func (r *legacyRetractFakeRows) Close() error { return nil }

type legacyRetractFakeResult struct{ n int64 }

func (r legacyRetractFakeResult) LastInsertId() (int64, error) { return 0, nil }

func (r legacyRetractFakeResult) RowsAffected() (int64, error) { return r.n, nil }

type legacyRetractTxConfig struct {
	lockErr   error
	resp      legacyRetractQueryResp
	commitErr error
}

type legacyRetractFakeTx struct {
	cfg         legacyRetractTxConfig
	execQueries []string
	execArgs    [][]any
	queries     []string
	queryArgs   [][]any
	committed   bool
	rolledBack  bool
}

func (tx *legacyRetractFakeTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	tx.execQueries = append(tx.execQueries, query)
	tx.execArgs = append(tx.execArgs, args)
	if tx.cfg.lockErr != nil {
		return nil, tx.cfg.lockErr
	}
	return legacyRetractFakeResult{n: 1}, nil
}

func (tx *legacyRetractFakeTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	tx.queries = append(tx.queries, query)
	tx.queryArgs = append(tx.queryArgs, args)
	if tx.cfg.resp.err != nil {
		return nil, tx.cfg.resp.err
	}
	return &legacyRetractFakeRows{rows: tx.cfg.resp.rows, scanErr: tx.cfg.resp.scanErr, iterErr: tx.cfg.resp.iterErr}, nil
}

func (tx *legacyRetractFakeTx) Commit() error {
	tx.committed = true
	return tx.cfg.commitErr
}

func (tx *legacyRetractFakeTx) Rollback() error {
	tx.rolledBack = true
	return nil
}

// legacyRetractFakeDB scripts outer-DB query responses in call order and one
// transaction config per Begin call, in order.
type legacyRetractFakeDB struct {
	queries     []string
	args        [][]any
	queryScript []legacyRetractQueryResp
	txConfigs   []legacyRetractTxConfig
	txs         []*legacyRetractFakeTx
	beginErr    error
	execErr     error
}

func (f *legacyRetractFakeDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.queries = append(f.queries, query)
	f.args = append(f.args, args)
	if len(f.queryScript) == 0 {
		return nil, errors.New("unexpected query: " + query)
	}
	resp := f.queryScript[0]
	f.queryScript = f.queryScript[1:]
	if resp.err != nil {
		return nil, resp.err
	}
	return &legacyRetractFakeRows{rows: resp.rows, scanErr: resp.scanErr, iterErr: resp.iterErr}, nil
}

func (f *legacyRetractFakeDB) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	if f.execErr != nil {
		return nil, f.execErr
	}
	return nil, errors.New("unexpected exec: " + query)
}

func (f *legacyRetractFakeDB) Begin(_ context.Context) (db.Transaction, error) {
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	var cfg legacyRetractTxConfig
	if len(f.txConfigs) > 0 {
		cfg = f.txConfigs[0]
		f.txConfigs = f.txConfigs[1:]
	}
	tx := &legacyRetractFakeTx{cfg: cfg}
	f.txs = append(f.txs, tx)
	return tx, nil
}

// legacyRetractNoBeginDB implements ExecQueryer without Beginner: the chunk
// path must refuse instead of running lock-free.
type legacyRetractNoBeginDB struct{ inner *legacyRetractFakeDB }

func (f *legacyRetractNoBeginDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return f.inner.QueryContext(ctx, query, args...)
}

func (f *legacyRetractNoBeginDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return f.inner.ExecContext(ctx, query, args...)
}

// readyScript returns the two IsCutoverReady responses: three converged
// markers, then prerequisites ready.
func readyScript() []legacyRetractQueryResp {
	return []legacyRetractQueryResp{
		{rows: [][]any{{int64(3)}}},
		{rows: [][]any{{true}}},
	}
}

func pairsResp(pairs ...[]any) legacyRetractQueryResp {
	return legacyRetractQueryResp{rows: pairs}
}

func chunkResp(deleted, marked int64) legacyRetractQueryResp {
	return legacyRetractQueryResp{rows: [][]any{{deleted, marked}}}
}

// retractTestInstruments wires real instruments over a manual reader so the
// test can prove fact_retract capture rows were (or were not) recorded.
func retractTestInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return inst, reader
}

func retractCaptured(t *testing.T, reader *sdkmetric.ManualReader) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_winners_capture_rows_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				if v, ok := dp.Attributes.Value("source"); ok && v.AsString() == telemetry.SupplyChainImpactWinnersSourceFactRetract {
					total += dp.Value
				}
			}
		}
	}
	return total
}

// TestRetractLegacyVulnIntelRangeUsesCollationSafeUpperBound pins the P0
// collation fix at the bind-argument level: the range upper bound must be
// "vuln-intem" (primary 'l' < 'm' in C and en_US.UTF-8), never the
// punctuation upper "vuln-intel::" that glibc primary-ignores out of range.
func TestRetractLegacyVulnIntelRangeUsesCollationSafeUpperBound(t *testing.T) {
	t.Parallel()

	fake := &legacyRetractFakeDB{
		queryScript: append(append(readyScript(),
			pairsResp([]any{"vuln-intel://nvd/cve", "gen-1"}),
		), legacyRetractQueryResp{rows: [][]any{{false}}}),
		txConfigs: []legacyRetractTxConfig{{resp: chunkResp(1, 1)}},
	}
	store := supplychainindex.NewStore(fake)
	if _, err := store.RetractLegacyVulnIntelSupportsBatch(context.Background(), 50, 1000); err != nil {
		t.Fatalf("RetractLegacyVulnIntelSupportsBatch() error = %v", err)
	}
	if len(fake.args) < 4 {
		t.Fatalf("recorded %d query arg sets, want at least 4 (readiness, pairs, remain)", len(fake.args))
	}
	// args[0] markers, args[1] prereqs, args[2] pairs, args[3] remain.
	for _, i := range []int{2, 3} {
		if len(fake.args[i]) < 2 {
			t.Fatalf("query %d args = %v, want lower+upper bounds", i, fake.args[i])
		}
		lower, _ := fake.args[i][0].(string)
		upper, _ := fake.args[i][1].(string)
		if lower != "vuln-intel://" || upper != "vuln-intem" {
			t.Fatalf("query %d bounds = (%q, %q), want (vuln-intel://, vuln-intem)", i, lower, upper)
		}
	}
}

// TestRetractLegacyVulnIntelChunkHoldsLockAndBoundedDelete pins the P1 #3
// contract per chunk: the transaction locks the pair conflict domain before
// deleting, the delete carries the remaining row budget as its LIMIT, and
// the staged statement carries no TOAST payload columns.
func TestRetractLegacyVulnIntelChunkHoldsLockAndBoundedDelete(t *testing.T) {
	t.Parallel()

	fake := &legacyRetractFakeDB{
		queryScript: append(append(readyScript(),
			pairsResp([]any{"vuln-intel://nvd/cve", "gen-9"}),
		), legacyRetractQueryResp{rows: [][]any{{false}}}),
		txConfigs: []legacyRetractTxConfig{{resp: chunkResp(7, 3)}},
	}
	store := supplychainindex.NewStore(fake)
	res, err := store.RetractLegacyVulnIntelSupportsBatch(context.Background(), 50, 1000)
	if err != nil {
		t.Fatalf("RetractLegacyVulnIntelSupportsBatch() error = %v", err)
	}
	if res.RowsDeleted != 7 || res.KeysMarked != 3 || res.ScopesDrained != 1 || !res.Complete {
		t.Fatalf("result = %+v, want {ScopesDrained:1 RowsDeleted:7 KeysMarked:3 Complete:true}", res)
	}
	if len(fake.txs) != 1 {
		t.Fatalf("transactions = %d, want 1", len(fake.txs))
	}
	tx := fake.txs[0]
	if !tx.committed || tx.rolledBack {
		t.Fatalf("tx committed=%v rolledBack=%v, want committed once", tx.committed, tx.rolledBack)
	}
	if len(tx.execQueries) != 1 || !strings.Contains(tx.execQueries[0], "pg_advisory_xact_lock") {
		t.Fatalf("lock statements = %v, want one pg_advisory_xact_lock", tx.execQueries)
	}
	if len(tx.execArgs) != 1 || len(tx.execArgs[0]) != 1 {
		t.Fatalf("lock args = %v, want one conflict-domain key", tx.execArgs)
	}
	key, _ := tx.execArgs[0][0].(string)
	if key != supplychaincore.SupplyChainImpactConflictDomainKey("vuln-intel://nvd/cve", "gen-9") {
		t.Fatalf("lock key = %q, want the pair conflict-domain key", key)
	}
	if len(tx.queryArgs) != 1 || len(tx.queryArgs[0]) != 3 {
		t.Fatalf("chunk args = %v, want (scope, generation, limit)", tx.queryArgs)
	}
	if limit, _ := tx.queryArgs[0][2].(int); limit != 1000 {
		t.Fatalf("chunk limit = %v, want remaining budget 1000", tx.queryArgs[0][2])
	}
	chunkSQL := tx.queries[0]
	for _, want := range []string{"LIMIT $3", "USING target", "ORDER BY fact_id"} {
		if !strings.Contains(chunkSQL, want) {
			t.Fatalf("chunk SQL missing %q:\n%s", want, chunkSQL)
		}
	}
	// The staging key c0 derives from cve_id inside COALESCE, but the
	// standalone cve_id output column and the payload member-set
	// expression are dead weight (TOAST JSONB decompression per row).
	for _, dropped := range []string{"COALESCE(payload", "advisory_group_members", "\n                cve_id,"} {
		if strings.Contains(chunkSQL, dropped) {
			t.Fatalf("chunk RETURNING still carries dead column %q:\n%s", dropped, chunkSQL)
		}
	}
}

// TestRetractLegacyVulnIntelClampsLimits pins defaulting and clamping at the
// bind-argument level: non-positive limits select defaults, oversized limits
// clamp to the maxima.
func TestRetractLegacyVulnIntelClampsLimits(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name                  string
		scopeLimit, rowLimit  int
		wantScope, wantRowCap int
	}{
		{"non-positive selects defaults", 0, 0, 50, 1000},
		{"negative selects defaults", -3, -9, 50, 1000},
		{"oversized clamps to maxima", 10000, 90000, 200, 5000},
		{"in-range passes through", 10, 20, 10, 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &legacyRetractFakeDB{}
			fake.queryScript = append(append(readyScript(),
				pairsResp([]any{"vuln-intel://nvd/cve", "gen-1"}),
			), legacyRetractQueryResp{rows: [][]any{{false}}})
			fake.txConfigs = []legacyRetractTxConfig{{resp: chunkResp(1, 1)}}
			store := supplychainindex.NewStore(fake)
			if _, err := store.RetractLegacyVulnIntelSupportsBatch(context.Background(), tc.scopeLimit, tc.rowLimit); err != nil {
				t.Fatalf("RetractLegacyVulnIntelSupportsBatch() error = %v", err)
			}
			if len(fake.args) < 3 {
				t.Fatalf("recorded %d query arg sets, want pairs args", len(fake.args))
			}
			if limit, _ := fake.args[2][2].(int); limit != tc.wantScope {
				t.Fatalf("pairs limit = %v, want %d", fake.args[2][2], tc.wantScope)
			}
			if len(fake.txs) != 1 || len(fake.txs[0].queryArgs) != 1 {
				t.Fatalf("want one chunk statement, got %+v", fake.txs)
			}
			// The single pair deletes one row, under budget, so the chunk
			// limit is the full clamped row cap.
			if limit, _ := fake.txs[0].queryArgs[0][2].(int); limit != tc.wantRowCap {
				t.Fatalf("chunk limit = %v, want %d", fake.txs[0].queryArgs[0][2], tc.wantRowCap)
			}
		})
	}
}

// TestRetractLegacyVulnIntelPairReadErrors proves every pair-list failure is
// wrapped (errors.Is sees the probe failure): query, scan, and iteration.
func TestRetractLegacyVulnIntelPairReadErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		pairs legacyRetractQueryResp
	}{
		{"query", legacyRetractQueryResp{err: errLegacyRetractSentinel}},
		{"scan", legacyRetractQueryResp{rows: [][]any{{"vuln-intel://nvd/cve", "gen-1"}}, scanErr: errLegacyRetractSentinel}},
		{"iterate", legacyRetractQueryResp{rows: [][]any{{"vuln-intel://nvd/cve", "gen-1"}}, iterErr: errLegacyRetractSentinel}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &legacyRetractFakeDB{queryScript: append(readyScript(), tc.pairs)}
			store := supplychainindex.NewStore(fake)
			_, err := store.RetractLegacyVulnIntelSupportsBatch(context.Background(), 50, 1000)
			if !errors.Is(err, errLegacyRetractSentinel) {
				t.Fatalf("error = %v, want wrapped %v", err, errLegacyRetractSentinel)
			}
		})
	}
}

// TestRetractLegacyVulnIntelRefusesWhenNotReady proves the fail-closed gate:
// converged markers with unfinished prerequisites refuse with the typed
// sentinel and delete nothing.
func TestRetractLegacyVulnIntelRefusesWhenNotReady(t *testing.T) {
	t.Parallel()

	fake := &legacyRetractFakeDB{queryScript: []legacyRetractQueryResp{
		{rows: [][]any{{int64(3)}}},
		{rows: [][]any{{false}}},
	}}
	store := supplychainindex.NewStore(fake)
	res, err := store.RetractLegacyVulnIntelSupportsBatch(context.Background(), 50, 1000)
	if !errors.Is(err, supplychainindex.ErrLegacyVulnIntelRetractNotReady) {
		t.Fatalf("error = %v, want %v", err, supplychainindex.ErrLegacyVulnIntelRetractNotReady)
	}
	if res.RowsDeleted != 0 || res.ScopesDrained != 0 || res.Complete {
		t.Fatalf("result = %+v, want zero result on not-ready refusal", res)
	}
	if len(fake.txs) != 0 {
		t.Fatalf("transactions = %d, want 0 before cutover readiness", len(fake.txs))
	}
}

// TestRetractLegacyVulnIntelReadinessErrorWrapped proves a readiness probe
// failure is wrapped, not swallowed or mistaken for not-ready.
func TestRetractLegacyVulnIntelReadinessErrorWrapped(t *testing.T) {
	t.Parallel()

	fake := &legacyRetractFakeDB{queryScript: []legacyRetractQueryResp{{err: errLegacyRetractSentinel}}}
	store := supplychainindex.NewStore(fake)
	_, err := store.RetractLegacyVulnIntelSupportsBatch(context.Background(), 50, 1000)
	if !errors.Is(err, errLegacyRetractSentinel) {
		t.Fatalf("error = %v, want wrapped %v", err, errLegacyRetractSentinel)
	}
}

// TestRetractLegacyVulnIntelRequiresBeginner proves the chunk path refuses
// when the database cannot open a transaction, instead of running lock-free.
func TestRetractLegacyVulnIntelRequiresBeginner(t *testing.T) {
	t.Parallel()

	inner := &legacyRetractFakeDB{queryScript: append(readyScript(),
		pairsResp([]any{"vuln-intel://nvd/cve", "gen-1"}))}
	store := supplychainindex.NewStore(&legacyRetractNoBeginDB{inner: inner})
	_, err := store.RetractLegacyVulnIntelSupportsBatch(context.Background(), 50, 1000)
	if err == nil || !strings.Contains(err.Error(), "transaction beginner") {
		t.Fatalf("error = %v, want transaction-beginner refusal", err)
	}
}

// TestRetractLegacyVulnIntelChunkErrors proves every per-chunk failure is
// wrapped (begin, lock, query, scan, iterate, commit) and that a missing
// count row is an error, not a silent zero.
func TestRetractLegacyVulnIntelChunkErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		beginErr error
		tx       legacyRetractTxConfig
		sentinel bool
	}{
		{"begin", errLegacyRetractSentinel, legacyRetractTxConfig{}, true},
		{"lock", nil, legacyRetractTxConfig{lockErr: errLegacyRetractSentinel}, true},
		{"query", nil, legacyRetractTxConfig{resp: legacyRetractQueryResp{err: errLegacyRetractSentinel}}, true},
		{"scan", nil, legacyRetractTxConfig{resp: legacyRetractQueryResp{rows: [][]any{{int64(1), int64(1)}}, scanErr: errLegacyRetractSentinel}}, true},
		{"iterate", nil, legacyRetractTxConfig{resp: legacyRetractQueryResp{rows: [][]any{{int64(1), int64(1)}}, iterErr: errLegacyRetractSentinel}}, true},
		{"commit", nil, legacyRetractTxConfig{resp: chunkResp(1, 1), commitErr: errLegacyRetractSentinel}, true},
		{"no count row", nil, legacyRetractTxConfig{resp: legacyRetractQueryResp{}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &legacyRetractFakeDB{
				queryScript: append(readyScript(), pairsResp([]any{"vuln-intel://nvd/cve", "gen-1"})),
				beginErr:    tc.beginErr,
				txConfigs:   []legacyRetractTxConfig{tc.tx},
			}
			store := supplychainindex.NewStore(fake)
			_, err := store.RetractLegacyVulnIntelSupportsBatch(context.Background(), 50, 1000)
			if tc.sentinel {
				if !errors.Is(err, errLegacyRetractSentinel) {
					t.Fatalf("error = %v, want wrapped %v", err, errLegacyRetractSentinel)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "no count row") {
				t.Fatalf("error = %v, want no-count-row error", err)
			}
		})
	}
}

// TestRetractLegacyVulnIntelStopsAtRowLimit proves the row budget is a hard
// cap: a first pair filling it exactly leaves the second pair untouched and
// the sweep incomplete.
func TestRetractLegacyVulnIntelStopsAtRowLimit(t *testing.T) {
	t.Parallel()

	fake := &legacyRetractFakeDB{
		queryScript: append(append(readyScript(),
			pairsResp([]any{"vuln-intel://nvd/cve", "gen-1"}, []any{"vuln-intel://osv/alpine", "gen-2"}),
		), legacyRetractQueryResp{rows: [][]any{{true}}}),
		txConfigs: []legacyRetractTxConfig{{resp: chunkResp(10, 4)}},
	}
	store := supplychainindex.NewStore(fake).WithInstruments(nil)
	res, err := store.RetractLegacyVulnIntelSupportsBatch(context.Background(), 50, 10)
	if err != nil {
		t.Fatalf("RetractLegacyVulnIntelSupportsBatch() error = %v", err)
	}
	if res.RowsDeleted != 10 || res.KeysMarked != 4 {
		t.Fatalf("result = %+v, want {RowsDeleted:10 KeysMarked:4}", res)
	}
	if res.ScopesDrained != 0 {
		t.Fatalf("ScopesDrained = %d, want 0: the exact-fill pair is not proven drained", res.ScopesDrained)
	}
	if res.Complete {
		t.Fatal("Complete = true, want false while legacy rows remain")
	}
	if len(fake.txs) != 1 {
		t.Fatalf("transactions = %d, want 1: the second pair must not run under a spent budget", len(fake.txs))
	}
}

// TestRetractLegacyVulnIntelDrainsPairsRecordsCaptureAndCompletes proves the
// happy path end to end: under-budget pairs count drained, staged marks are
// recorded through the fact_retract capture counter, and an empty remainder
// reports Complete.
func TestRetractLegacyVulnIntelDrainsPairsRecordsCaptureAndCompletes(t *testing.T) {
	t.Parallel()

	inst, reader := retractTestInstruments(t)
	fake := &legacyRetractFakeDB{
		queryScript: append(append(readyScript(),
			pairsResp([]any{"vuln-intel://nvd/cve", "gen-1"}, []any{"vuln-intel://osv/alpine", "gen-2"}),
		), legacyRetractQueryResp{rows: [][]any{{false}}}),
		txConfigs: []legacyRetractTxConfig{{resp: chunkResp(3, 2)}, {resp: chunkResp(4, 5)}},
	}
	store := supplychainindex.NewStore(fake).WithInstruments(inst)
	res, err := store.RetractLegacyVulnIntelSupportsBatch(context.Background(), 50, 1000)
	if err != nil {
		t.Fatalf("RetractLegacyVulnIntelSupportsBatch() error = %v", err)
	}
	if res.RowsDeleted != 7 || res.KeysMarked != 7 || res.ScopesDrained != 2 || !res.Complete {
		t.Fatalf("result = %+v, want {ScopesDrained:2 RowsDeleted:7 KeysMarked:7 Complete:true}", res)
	}
	if got := retractCaptured(t, reader); got != 7 {
		t.Fatalf("fact_retract capture rows = %d, want 7 staged marks", got)
	}
	// The second pair's chunk carries the reduced budget: the first pair
	// deleted 3 of the 1,000-row cap, so the second chunk is LIMIT 997.
	// A budget that grew instead of shrinking would over-delete here.
	if len(fake.txs) != 2 || len(fake.txs[1].queryArgs) != 1 {
		t.Fatalf("want two chunk statements, got %+v", fake.txs)
	}
	if limit, _ := fake.txs[1].queryArgs[0][2].(int); limit != 997 {
		t.Fatalf("second chunk limit = %v, want remaining budget 997", fake.txs[1].queryArgs[0][2])
	}
	for _, tx := range fake.txs {
		if !tx.committed {
			t.Fatal("a chunk transaction did not commit")
		}
	}
}

// TestRetractLegacyVulnIntelSkipsCaptureWhenNothingMarked proves a chunk that
// stages zero keys records nothing, keeping the source counter flat.
func TestRetractLegacyVulnIntelSkipsCaptureWhenNothingMarked(t *testing.T) {
	t.Parallel()

	inst, reader := retractTestInstruments(t)
	fake := &legacyRetractFakeDB{
		queryScript: append(append(readyScript(),
			pairsResp([]any{"vuln-intel://nvd/cve", "gen-1"}),
		), legacyRetractQueryResp{rows: [][]any{{false}}}),
		txConfigs: []legacyRetractTxConfig{{resp: chunkResp(2, 0)}},
	}
	store := supplychainindex.NewStore(fake).WithInstruments(inst)
	res, err := store.RetractLegacyVulnIntelSupportsBatch(context.Background(), 50, 1000)
	if err != nil {
		t.Fatalf("RetractLegacyVulnIntelSupportsBatch() error = %v", err)
	}
	if res.RowsDeleted != 2 || res.KeysMarked != 0 || res.ScopesDrained != 1 {
		t.Fatalf("result = %+v, want {ScopesDrained:1 RowsDeleted:2 KeysMarked:0}", res)
	}
	if got := retractCaptured(t, reader); got != 0 {
		t.Fatalf("fact_retract capture rows = %d, want 0 for zero staged marks", got)
	}
}

// TestRetractLegacyVulnIntelZeroDeleteCountsDrained proves a pair racing a
// concurrent drain (zero rows deleted) counts drained instead of spinning.
func TestRetractLegacyVulnIntelZeroDeleteCountsDrained(t *testing.T) {
	t.Parallel()

	fake := &legacyRetractFakeDB{
		queryScript: append(append(readyScript(),
			pairsResp([]any{"vuln-intel://nvd/cve", "gen-1"}),
		), legacyRetractQueryResp{rows: [][]any{{false}}}),
		txConfigs: []legacyRetractTxConfig{{resp: chunkResp(0, 0)}},
	}
	store := supplychainindex.NewStore(fake)
	res, err := store.RetractLegacyVulnIntelSupportsBatch(context.Background(), 50, 1000)
	if err != nil {
		t.Fatalf("RetractLegacyVulnIntelSupportsBatch() error = %v", err)
	}
	if res.RowsDeleted != 0 || res.ScopesDrained != 1 || !res.Complete {
		t.Fatalf("result = %+v, want {ScopesDrained:1 Complete:true}", res)
	}
}

// TestRetractLegacyVulnIntelDrainsOversizedPairAcrossCalls proves the P1 #3
// chunk cap at the unit level: a pair holding more rows than the call budget
// drains across repeated bounded calls, never more than rowLimit per call.
func TestRetractLegacyVulnIntelDrainsOversizedPairAcrossCalls(t *testing.T) {
	t.Parallel()

	call := func(deleted int64, remain bool) (supplychainindex.RetractLegacyVulnIntelResult, *legacyRetractFakeDB) {
		fake := &legacyRetractFakeDB{
			queryScript: append(append(readyScript(),
				pairsResp([]any{"vuln-intel://nvd/cve", "gen-big"}),
			), legacyRetractQueryResp{rows: [][]any{{remain}}}),
			txConfigs: []legacyRetractTxConfig{{resp: chunkResp(deleted, 1)}},
		}
		res, err := supplychainindex.NewStore(fake).RetractLegacyVulnIntelSupportsBatch(context.Background(), 50, 10)
		if err != nil {
			t.Fatalf("RetractLegacyVulnIntelSupportsBatch() error = %v", err)
		}
		return res, fake
	}
	first, fake1 := call(10, true)
	if first.RowsDeleted != 10 || first.ScopesDrained != 0 || first.Complete {
		t.Fatalf("first call = %+v, want {RowsDeleted:10 ScopesDrained:0 Complete:false}", first)
	}
	if len(fake1.txs) != 1 {
		t.Fatalf("first call transactions = %d, want 1 bounded chunk", len(fake1.txs))
	}
	second, _ := call(10, true)
	if second.RowsDeleted != 10 || second.ScopesDrained != 0 || second.Complete {
		t.Fatalf("second call = %+v, want {RowsDeleted:10 ScopesDrained:0 Complete:false}", second)
	}
	third, fake3 := call(5, false)
	if third.RowsDeleted != 5 || third.ScopesDrained != 1 || !third.Complete {
		t.Fatalf("third call = %+v, want {RowsDeleted:5 ScopesDrained:1 Complete:true}", third)
	}
	if limit, _ := fake3.txs[0].queryArgs[0][2].(int); limit != 10 {
		t.Fatalf("third call chunk limit = %v, want remaining budget 10", fake3.txs[0].queryArgs[0][2])
	}
}

// TestRetractLegacyVulnIntelRemainErrors proves every remainder-probe failure
// is wrapped: query, scan, and iteration.
func TestRetractLegacyVulnIntelRemainErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		remain legacyRetractQueryResp
	}{
		{"query", legacyRetractQueryResp{err: errLegacyRetractSentinel}},
		{"scan", legacyRetractQueryResp{rows: [][]any{{true}}, scanErr: errLegacyRetractSentinel}},
		{"iterate", legacyRetractQueryResp{rows: [][]any{{true}}, iterErr: errLegacyRetractSentinel}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &legacyRetractFakeDB{
				queryScript: append(append(readyScript(),
					pairsResp([]any{"vuln-intel://nvd/cve", "gen-1"}),
				), tc.remain),
				txConfigs: []legacyRetractTxConfig{{resp: chunkResp(1, 1)}},
			}
			store := supplychainindex.NewStore(fake)
			_, err := store.RetractLegacyVulnIntelSupportsBatch(context.Background(), 50, 1000)
			if !errors.Is(err, errLegacyRetractSentinel) {
				t.Fatalf("error = %v, want wrapped %v", err, errLegacyRetractSentinel)
			}
		})
	}
}
