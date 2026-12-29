// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/facts/supply/impact"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type stubRowSet struct {
	rows [][]any
	err  error
}

type stubRows struct {
	rows [][]any
	pos  int
	err  error
}

func (r *stubRows) Next() bool {
	if r.pos < len(r.rows) {
		r.pos++
		return true
	}
	return false
}

func stubAssign(dest, v any) error {
	d := reflect.ValueOf(dest)
	if d.Kind() != reflect.Pointer || d.IsNil() {
		return fmt.Errorf("stubRows: destination is not a pointer")
	}
	if v == nil {
		d.Elem().Set(reflect.Zero(d.Elem().Type()))
		return nil
	}
	rv := reflect.ValueOf(v)
	if rv.Type().AssignableTo(d.Elem().Type()) {
		d.Elem().Set(rv)
		return nil
	}
	if rv.Type().ConvertibleTo(d.Elem().Type()) {
		d.Elem().Set(rv.Convert(d.Elem().Type()))
		return nil
	}
	return fmt.Errorf("stubRows: cannot assign %T", v)
}

func (r *stubRows) Scan(dest ...any) error {
	row := r.rows[r.pos-1]
	if len(dest) != len(row) {
		return fmt.Errorf("stubRows: column count mismatch")
	}
	for i := range dest {
		if err := stubAssign(dest[i], row[i]); err != nil {
			return err
		}
	}
	return nil
}

func (r *stubRows) Err() error { return r.err }

func (r *stubRows) Close() error { return nil }

type stubResult struct{}

func (stubResult) LastInsertId() (int64, error) { return 0, nil }

func (stubResult) RowsAffected() (int64, error) { return 0, nil }

// stubDB is a scripted db.ExecQueryer + db.Beginner: each query string maps
// to a queue of row sets consumed in call order, and every call is logged.
type stubDB struct {
	sets     map[string][]stubRowSet
	queryLog []string
	execs    int
	beginErr error
}

func (s *stubDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	s.queryLog = append(s.queryLog, query)
	q := s.sets[query]
	if len(q) == 0 {
		return &stubRows{}, nil
	}
	set := q[0]
	s.sets[query] = q[1:]
	if set.err != nil {
		return nil, set.err
	}
	return &stubRows{rows: set.rows}, nil
}

func (s *stubDB) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	s.queryLog = append(s.queryLog, query)
	s.execs++
	return stubResult{}, nil
}

func (s *stubDB) Begin(context.Context) (db.Transaction, error) {
	if s.beginErr != nil {
		return nil, s.beginErr
	}
	return &stubTx{db: s}, nil
}

type stubTx struct {
	db *stubDB
}

func (t *stubTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.db.QueryContext(ctx, query, args...)
}

func (t *stubTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.db.ExecContext(ctx, query, args...)
}

func (t *stubTx) Commit() error { return nil }

func (t *stubTx) Rollback() error { return nil }

// rowSets scripts one canned result per query: each inner slice is one row.
func rowSets(rows ...[]any) []stubRowSet {
	if len(rows) == 0 {
		return nil
	}
	return []stubRowSet{{rows: rows}}
}

// noBeginStub promotes only Query/Exec, so the transaction-beginner
// assertion in the sync paths fails closed.
type noBeginStub struct {
	db.ExecQueryer
}

func stubInstruments(t *testing.T) *telemetry.Instruments {
	t.Helper()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider().Meter("backfill-unit"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	return inst
}

func queried(t *testing.T, log []string, query string) bool {
	t.Helper()
	for _, q := range log {
		if q == query {
			return true
		}
	}
	return false
}

func TestStepVulnCatalogNilExtractorFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dirtyScope := scope.GitRepositoryScopePrefix + "r1"
	sets := map[string][]stubRowSet{}
	sets[listActiveVulnIntelScopesSQL] = rowSets([]any{dirtyScope, "g1"})
	stub := &stubDB{sets: sets}
	r := BackfillRunner{Store: Store{DB: stub, Instruments: stubInstruments(t)}}
	_, err := r.stepVulnCatalog(ctx, "")
	if err == nil || !strings.Contains(err.Error(), "vuln catalog extractor is not wired") {
		t.Fatalf("stepVulnCatalog() error = %v, want wired-extractor error", err)
	}
}

func TestStepAssetKeysDirtyScopeMatrix(t *testing.T) {
	t.Parallel()
	dirtyScope := contractsupply.SbomScopePrefix + "r1"
	gitScope := scope.GitRepositoryScopePrefix + "r1"
	nonDerivedScope := contractsupply.ScannerWorkerDashPrefix + "w1"
	loadedGen := supplyimpact.ManifestDependencyGeneration{Activation: contractsupply.ManifestGenerationActive}
	tests := []struct {
		name      string
		scope     string
		engaged   bool
		processed bool
	}{
		{name: "dirty disengaged processes", scope: dirtyScope, engaged: false, processed: true},
		{name: "non-dirty disengaged skips", scope: "other:x", engaged: false, processed: false},
		{name: "derived disengaged skips", scope: "image://derived/x", engaged: false, processed: false},
		{name: "non-derived engaged skips", scope: nonDerivedScope, engaged: true, processed: false},
		{name: "dirty engaged processes", scope: dirtyScope, engaged: true, processed: true},
		{name: "git scope loads manifest then processes", scope: gitScope, engaged: false, processed: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			probe := []stubRowSet{}
			if tc.engaged {
				probe = []stubRowSet{{rows: [][]any{{true}}}}
			}
			sets := map[string][]stubRowSet{}
			sets[protectionEngagedProbeSQL] = probe
			sets[listActiveAssetScopesSQL] = rowSets([]any{tc.scope, "g1"})
			// Fence reports the pair's generation as the active one.
			sets[checkAssetScopeActiveGenSQL] = rowSets([]any{"g1", "active"})
			stub := &stubDB{sets: sets}
			r := BackfillRunner{
				Store: Store{DB: stub, Instruments: stubInstruments(t), ManifestReader: stubManifestReader{gen: loadedGen}},
				ExtractAssetKeys: func([]facts.Envelope) ([]contractsupply.AssetDependencyKey, []contractsupply.AssetCPEKey) {
					return nil, nil
				},
			}
			rep, err := r.stepAssetKeys(ctx, "")
			if err != nil {
				t.Fatalf("stepAssetKeys() error = %v, want nil", err)
			}
			wantScopes := int64(0)
			if tc.processed {
				wantScopes = 1
			}
			if rep.ScopesProcessed != wantScopes {
				t.Fatalf("ScopesProcessed = %d, want %d", rep.ScopesProcessed, wantScopes)
			}
			if got := queried(t, stub.queryLog, loadScopeFactsByKindsSQL); got != tc.processed {
				t.Fatalf("envelope load queried = %v, want %v", got, tc.processed)
			}
		})
	}
}

func TestStepAssetOwnedEvalScopesFilter(t *testing.T) {
	t.Parallel()
	dirtyScope := scope.GitRepositoryScopePrefix + "r1"
	nonDerivedScope := contractsupply.ScannerWorkerDashPrefix + "w1"
	tests := []struct {
		name      string
		engaged   bool
		scopes    []string
		wantCount int64
	}{
		{"disengaged keeps only dirty", false, []string{dirtyScope, "other:x"}, 1},
		{"engaged drops non-derived", true, []string{nonDerivedScope, dirtyScope}, 1},
		{"engaged keeps dirty repo", true, []string{dirtyScope}, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			pairs := make([][]any, 0, len(tc.scopes))
			for _, s := range tc.scopes {
				pairs = append(pairs, []any{s, "g1"})
			}
			probe := []stubRowSet{}
			if tc.engaged {
				probe = []stubRowSet{{rows: [][]any{{true}}}}
			}
			stub := &stubDB{sets: map[string][]stubRowSet{
				protectionEngagedProbeSQL:         probe,
				listActiveAssetScopesSQL:          {{rows: pairs}},
				coalesceAssetDirtyTriggersSQL:     {{rows: [][]any{}}},
				hasPendingStage2B1BackfillWorkSQL: {{rows: [][]any{{false}}}},
			}}
			r := BackfillRunner{Store: Store{DB: stub, Instruments: stubInstruments(t)}}
			rep, err := r.stepAssetOwnedEval(ctx, "")
			if err != nil {
				t.Fatalf("stepAssetOwnedEval() error = %v, want nil", err)
			}
			if rep.ScopesProcessed != tc.wantCount {
				t.Fatalf("ScopesProcessed = %d, want %d", rep.ScopesProcessed, tc.wantCount)
			}
			if !rep.Complete {
				t.Fatal("Complete = false, want true for a drained chunk")
			}
		})
	}
}

func TestSyncAssetKeysScopeGate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dirtyScope := scope.GitRepositoryScopePrefix + "r1"
	store := Store{DB: noBeginStub{&stubDB{}}, Instruments: stubInstruments(t)}
	for _, tc := range []struct {
		name    string
		scope   string
		wantErr string
	}{
		{"empty scope fails closed", "", "not an owned non-derived asset scope"},
		{"blank scope fails closed", "   ", "not an owned non-derived asset scope"},
		{"derived scope fails closed", "image://derived/x", "not an owned non-derived asset scope"},
		{"non-dirty scope fails closed", "other:x", "not an owned non-derived asset scope"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, _, _, err := store.syncAssetKeys(ctx, tc.scope, "g1", nil, nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("syncAssetKeys(%q) error = %v, want %q", tc.scope, err, tc.wantErr)
			}
		})
	}
	t.Run("dirty scope requires beginner", func(t *testing.T) {
		t.Parallel()
		_, _, _, err := store.syncAssetKeys(ctx, dirtyScope, "g1", nil, nil)
		if err == nil || !strings.Contains(err.Error(), "transaction beginner") {
			t.Fatalf("syncAssetKeys(dirty) error = %v, want beginner error", err)
		}
	})
}

func TestLoadEffectiveAssetManifestRefusal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	newStore := func(reader supplyimpact.ManifestDependencyReader, active bool) Store {
		return Store{
			DB:             &stubDB{sets: map[string][]stubRowSet{isActiveAssetScopeGenSQL: {{rows: [][]any{{active}}}}}},
			ManifestReader: reader,
			Instruments:    stubInstruments(t),
		}
	}
	activeGen := supplyimpact.ManifestDependencyGeneration{Activation: contractsupply.ManifestGenerationActive}
	t.Run("base missing refuses", func(t *testing.T) {
		t.Parallel()
		gen := activeGen
		gen.Current.BaseMissing = true
		_, status, err := newStore(stubManifestReader{gen: gen}, true).loadEffectiveAssetManifestEnvelopes(ctx, "s", "g")
		if err != nil {
			t.Fatalf("error = %v, want nil", err)
		}
		if status != effectiveManifestRefused {
			t.Fatalf("status = %v, want refused", status)
		}
	})
	t.Run("degraded refuses", func(t *testing.T) {
		t.Parallel()
		gen := activeGen
		gen.Degraded = true
		_, status, err := newStore(stubManifestReader{gen: gen}, true).loadEffectiveAssetManifestEnvelopes(ctx, "s", "g")
		if err != nil {
			t.Fatalf("error = %v, want nil", err)
		}
		if status != effectiveManifestRefused {
			t.Fatalf("status = %v, want refused", status)
		}
	})
	t.Run("clean loads", func(t *testing.T) {
		t.Parallel()
		envs, status, err := newStore(stubManifestReader{gen: activeGen}, true).loadEffectiveAssetManifestEnvelopes(ctx, "s", "g")
		if err != nil {
			t.Fatalf("error = %v, want nil", err)
		}
		if status != effectiveManifestLoaded {
			t.Fatalf("status = %v, want loaded", status)
		}
		if len(envs) != 0 {
			t.Fatalf("envs = %+v, want empty", envs)
		}
	})
}

type stubManifestReader struct {
	gen supplyimpact.ManifestDependencyGeneration
	err error
}

func (s stubManifestReader) ReadManifestDependencyGeneration(context.Context, string, string) (supplyimpact.ManifestDependencyGeneration, error) {
	return s.gen, s.err
}
