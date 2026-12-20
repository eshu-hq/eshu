// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package consumption

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// fakeScope scripts the statements a rebuild sends. Each Begin opens one
// transaction; lockErrAt fails the scope lock of that transaction number
// (1-based), scopeGoneAt makes the scope row missing for that transaction
// number (the lock query returns no row), dirtyAbsent reports the dirty row as
// already cleared, and clearAffected is what the compare-and-delete reports.
type fakeScope struct {
	lockErrAt     int
	lockErr       error
	scopeGoneAt   int
	dirtyAbsent   bool
	clearAffected int64
	begins        int
	commits       int
	rollbacks     int
	statements    []string
}

func (f *fakeScope) Begin(context.Context) (db.Transaction, error) {
	f.begins++
	return &fakeTx{scope: f, number: f.begins}, nil
}

type fakeTx struct {
	scope  *fakeScope
	number int
	done   bool
}

func (tx *fakeTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	tx.scope.statements = append(tx.scope.statements, query)
	switch query {
	case lockScopeSQL:
		if tx.number == tx.scope.lockErrAt {
			return nil, tx.scope.lockErr
		}
		if tx.number == tx.scope.scopeGoneAt {
			return &fakeRows{}, nil
		}
		return &fakeRows{values: []any{"scope-a"}}, nil
	case dirtyScopePresentSQL:
		return &fakeRows{values: []any{!tx.scope.dirtyAbsent}}, nil
	case fenceDirtyScopeSQL:
		return &fakeRows{values: []any{"4242"}}, nil
	default:
		return nil, fmt.Errorf("unexpected query %q", query)
	}
}

func (tx *fakeTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	tx.scope.statements = append(tx.scope.statements, query)
	if query == clearDirtyScopeIfUnchangedSQL {
		return fakeResult(tx.scope.clearAffected), nil
	}
	return fakeResult(1), nil
}

func (tx *fakeTx) Commit() error {
	tx.done = true
	tx.scope.commits++
	return nil
}

func (tx *fakeTx) Rollback() error {
	if !tx.done {
		tx.scope.rollbacks++
	}
	tx.done = true
	return nil
}

type fakeRows struct {
	values []any
	read   bool
}

func (r *fakeRows) Next() bool {
	if r.read || len(r.values) == 0 {
		return false
	}
	r.read = true
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	switch target := dest[0].(type) {
	case *string:
		*target = r.values[0].(string)
	case *bool:
		*target = r.values[0].(bool)
	default:
		return fmt.Errorf("unsupported scan target %T", dest[0])
	}
	return nil
}

func (r *fakeRows) Err() error   { return nil }
func (r *fakeRows) Close() error { return nil }

type fakeResult int64

func (fakeResult) LastInsertId() (int64, error)   { return 0, nil }
func (r fakeResult) RowsAffected() (int64, error) { return int64(r), nil }

// pagedLoader serves full pages until total facts are handed out.
func pagedLoader(pageSize, total int) PageLoader {
	return func(_ context.Context, _ db.Queryer, scopeID, after string) ([]facts.Envelope, error) {
		start := 0
		if after != "" {
			if _, err := fmt.Sscanf(after, "fact-%06d", &start); err != nil {
				return nil, err
			}
			start++
		}
		var page []facts.Envelope
		for i := start; i < total && len(page) < pageSize; i++ {
			page = append(page, facts.Envelope{FactID: fmt.Sprintf("fact-%06d", i), ScopeID: scopeID})
		}
		return page, nil
	}
}

func newTestRebuilder(t *testing.T, scope *fakeScope, total int) (Rebuilder, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	return Rebuilder{
		Beginner:    scope,
		LoadPage:    pagedLoader(3, total),
		Refresh:     func(context.Context, db.ExecQueryer, []facts.Envelope) error { return nil },
		PageSize:    3,
		Instruments: instruments,
	}, reader
}

func TestRebuildScopeCommitsOneTransactionPerPageAndClearsUnchangedFence(t *testing.T) {
	scope := &fakeScope{clearAffected: 1}
	rebuilder, reader := newTestRebuilder(t, scope, 7)

	result, err := rebuilder.RebuildScope(context.Background(), "scope-a", PhaseInitial)
	if err != nil {
		t.Fatalf("RebuildScope() error = %v", err)
	}
	if result.Outcome != OutcomeCleared || result.Pages != 3 || result.Facts != 7 || result.Transactions != 4 {
		t.Fatalf("RebuildScope() = %+v, want cleared, 3 pages, 7 facts, 4 transactions", result)
	}
	if scope.begins != 4 || scope.commits != 4 || scope.rollbacks != 0 {
		t.Fatalf("transactions begun/committed/rolled back = %d/%d/%d, want 4/4/0", scope.begins, scope.commits, scope.rollbacks)
	}
	metrics := collectMetrics(t, reader)
	if got := metrics["eshu_dp_package_manifest_backfill_page_duration_seconds|outcome=committed"]; got != 4 {
		t.Fatalf("committed transaction observations = %d, want 4", got)
	}
	if got := metrics["eshu_dp_package_manifest_backfill_scope_lock_wait_seconds|"]; got != 4 {
		t.Fatalf("scope lock wait observations = %d, want 4", got)
	}
	if got := metrics["eshu_dp_package_manifest_backfill_scope_rebuilds_total|outcome=cleared,phase=initial"]; got != 1 {
		t.Fatalf("cleared initial rebuilds = %d, want 1 (metrics %v)", got, metrics)
	}
}

func TestRebuildScopeLeavesFenceWhenDirtyRowChanged(t *testing.T) {
	scope := &fakeScope{clearAffected: 0}
	rebuilder, reader := newTestRebuilder(t, scope, 2)

	result, err := rebuilder.RebuildScope(context.Background(), "scope-a", PhaseDirtyRepair)
	if err != nil {
		t.Fatalf("RebuildScope() error = %v", err)
	}
	if result.Outcome != OutcomeLeftDirty {
		t.Fatalf("RebuildScope() outcome = %q, want %q", result.Outcome, OutcomeLeftDirty)
	}
	if got := collectMetrics(t, reader)["eshu_dp_package_manifest_backfill_scope_rebuilds_total|outcome=left_dirty,phase=dirty_repair"]; got != 1 {
		t.Fatalf("left_dirty repair rebuilds = %d, want 1", got)
	}
}

func TestRebuildScopeLockTimeoutRollsBackOnlyThatPage(t *testing.T) {
	lockTimeout := &pgconn.PgError{Code: "55P03", Message: "canceling statement due to lock timeout"}
	scope := &fakeScope{lockErrAt: 3, lockErr: lockTimeout, clearAffected: 1}
	rebuilder, reader := newTestRebuilder(t, scope, 7)

	result, err := rebuilder.RebuildScope(context.Background(), "scope-a", PhaseInitial)
	if !errors.Is(err, lockTimeout) {
		t.Fatalf("RebuildScope() error = %v, want the 55P03 error", err)
	}
	if result.Outcome != OutcomeLockTimeout || result.Pages != 1 || result.Facts != 3 {
		t.Fatalf("RebuildScope() = %+v, want lock_timeout after 1 committed page of 3 facts", result)
	}
	if scope.commits != 2 || scope.rollbacks != 1 {
		t.Fatalf("committed/rolled back = %d/%d, want start and page 1 committed, page 2 rolled back", scope.commits, scope.rollbacks)
	}
	metrics := collectMetrics(t, reader)
	if got := metrics["eshu_dp_package_manifest_backfill_page_duration_seconds|outcome=lock_timeout"]; got != 1 {
		t.Fatalf("lock_timeout transaction observations = %d, want 1 (metrics %v)", got, metrics)
	}
	if got := metrics["eshu_dp_package_manifest_backfill_scope_rebuilds_total|outcome=lock_timeout,phase=initial"]; got != 1 {
		t.Fatalf("lock_timeout rebuilds = %d, want 1", got)
	}
}

func TestRebuildScopeDisappearedMidRebuildCountsNoCommittedPage(t *testing.T) {
	scope := &fakeScope{scopeGoneAt: 3, clearAffected: 1}
	rebuilder, reader := newTestRebuilder(t, scope, 7)

	result, err := rebuilder.RebuildScope(context.Background(), "scope-a", PhaseInitial)
	if err != nil {
		t.Fatalf("RebuildScope() error = %v", err)
	}
	if result.Outcome != OutcomeDisappeared || result.Pages != 1 || result.Facts != 3 || result.Transactions != 3 {
		t.Fatalf("RebuildScope() = %+v, want disappeared after 1 committed page of 3 facts in 3 transactions (the cleanup transaction is not a page)", result)
	}
	if scope.commits != 3 || scope.rollbacks != 0 {
		t.Fatalf("committed/rolled back = %d/%d, want 3/0", scope.commits, scope.rollbacks)
	}
	if got := collectMetrics(t, reader)["eshu_dp_package_manifest_backfill_scope_rebuilds_total|outcome=disappeared,phase=initial"]; got != 1 {
		t.Fatalf("disappeared rebuilds = %d, want 1", got)
	}
}

func TestRebuildScopeRepairSkipsAScopeWhoseDirtyRowIsAlreadyGone(t *testing.T) {
	scope := &fakeScope{dirtyAbsent: true, clearAffected: 1}
	rebuilder, reader := newTestRebuilder(t, scope, 7)

	result, err := rebuilder.RebuildScope(context.Background(), "scope-a", PhaseDirtyRepair)
	if err != nil {
		t.Fatalf("RebuildScope() error = %v", err)
	}
	if result.Outcome != OutcomeSkipped || result.Pages != 0 || result.Facts != 0 || result.Transactions != 1 {
		t.Fatalf("RebuildScope() = %+v, want skipped with 0 pages, 0 facts and only the start transaction", result)
	}
	for _, statement := range scope.statements {
		switch statement {
		case deleteManifestKeysSQL, deleteRegistryKeysSQL, fenceDirtyScopeSQL, clearDirtyScopeIfUnchangedSQL, deleteDirtyScopeSQL:
			t.Fatalf("skipped repair sent a rebuild statement: %q", statement)
		}
	}
	if scope.begins != 1 || scope.commits != 1 || scope.rollbacks != 0 {
		t.Fatalf("transactions begun/committed/rolled back = %d/%d/%d, want 1/1/0", scope.begins, scope.commits, scope.rollbacks)
	}
	if got := collectMetrics(t, reader)["eshu_dp_package_manifest_backfill_scope_rebuilds_total|outcome=skipped,phase=dirty_repair"]; got != 1 {
		t.Fatalf("skipped repair rebuilds = %d, want 1", got)
	}
}

func TestRebuildScopeRequiresSeams(t *testing.T) {
	if _, err := (Rebuilder{}).RebuildScope(context.Background(), "scope-a", PhaseInitial); err == nil {
		t.Fatal("RebuildScope() with no seams = nil error, want a configuration error")
	}
}

func TestRebuildStatementsPreserveSurvivingContracts(t *testing.T) {
	t.Parallel()

	checks := []struct {
		name     string
		sqlText  string
		contains []string
		forbids  []string
	}{
		{
			name:    "beginRebuildTransactionSQL",
			sqlText: beginRebuildTransactionSQL,
			contains: []string{
				"set_config('lock_timeout', $1, true)",
				"set_config('eshu.package_manifest_consumption_keys_writer', 'sidecar', true)",
			},
		},
		{
			name:     "lockScopeSQL",
			sqlText:  lockScopeSQL,
			contains: []string{"FROM ingestion_scopes WHERE scope_id = $1 FOR NO KEY UPDATE"},
			forbids:  []string{"FOR UPDATE"},
		},
		{
			name:     "dirtyScopePresentSQL",
			sqlText:  dirtyScopePresentSQL,
			contains: []string{"FROM package_manifest_consumption_key_dirty_scopes WHERE scope_id = $1"},
		},
		{
			name:    "fenceDirtyScopeSQL",
			sqlText: fenceDirtyScopeSQL,
			contains: []string{
				"INSERT INTO package_manifest_consumption_key_dirty_scopes AS dirty (scope_id)",
				"ON CONFLICT (scope_id) DO UPDATE SET marked_at = dirty.marked_at",
				"RETURNING xmin::text",
			},
		},
		{
			name:    "clearDirtyScopeIfUnchangedSQL",
			sqlText: clearDirtyScopeIfUnchangedSQL,
			contains: []string{
				"DELETE FROM package_manifest_consumption_key_dirty_scopes",
				"WHERE scope_id = $1 AND xmin::text = $2",
			},
		},
		{
			name:     "deleteDirtyScopeSQL",
			sqlText:  deleteDirtyScopeSQL,
			contains: []string{"DELETE FROM package_manifest_consumption_key_dirty_scopes WHERE scope_id = $1"},
		},
		{
			name:     "deleteManifestKeysSQL",
			sqlText:  deleteManifestKeysSQL,
			contains: []string{"DELETE FROM package_manifest_consumption_keys WHERE scope_id = $1"},
		},
		{
			name:     "deleteRegistryKeysSQL",
			sqlText:  deleteRegistryKeysSQL,
			contains: []string{"DELETE FROM package_registry_identity_keys WHERE scope_id = $1"},
		},
	}

	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, "statements.go", nil, 0)
	if err != nil {
		t.Fatalf("parse statements.go: %v", err)
	}
	var sqlConsts []string
	for _, decl := range parsed.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for _, ident := range vs.Names {
				if strings.HasSuffix(ident.Name, "SQL") {
					sqlConsts = append(sqlConsts, ident.Name)
				}
			}
		}
	}
	if len(checks) != len(sqlConsts) {
		t.Fatalf("TestRebuildStatementsPreserveSurvivingContracts pins %d statements, but statements.go defines %d *SQL constants (%v); update checks together with statements.go",
			len(checks), len(sqlConsts), sqlConsts)
	}

	for _, tc := range checks {
		for _, want := range tc.contains {
			if !strings.Contains(tc.sqlText, want) {
				t.Errorf("%s missing %q in:\n%s", tc.name, want, tc.sqlText)
			}
		}
		for _, bad := range tc.forbids {
			if strings.Contains(tc.sqlText, bad) {
				t.Errorf("%s must not contain %q in:\n%s", tc.name, bad, tc.sqlText)
			}
		}
	}
}

// collectMetrics flattens histogram counts and counter sums into
// "name|sorted attrs" keys.
func collectMetrics(t *testing.T, reader *sdkmetric.ManualReader) map[string]uint64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	out := make(map[string]uint64)
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch data := m.Data.(type) {
			case metricdata.Histogram[float64]:
				for _, point := range data.DataPoints {
					out[m.Name+"|"+point.Attributes.Encoded(attribute.DefaultEncoder())] += point.Count
				}
			case metricdata.Sum[int64]:
				for _, point := range data.DataPoints {
					out[m.Name+"|"+point.Attributes.Encoded(attribute.DefaultEncoder())] += uint64(point.Value) // #nosec G115 -- Value is a test-scale Sum count from the in-test metric reader, non-negative and far below MaxUint64
				}
			}
		}
	}
	return out
}
