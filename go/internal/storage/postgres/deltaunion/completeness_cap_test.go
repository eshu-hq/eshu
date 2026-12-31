// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deltaunion

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fixtures"
)

// deltaUnionCapCall records one QueryContext call against the cap fake.
type deltaUnionCapCall struct {
	query string
	args  []any
}

// deltaUnionCapRows is a db.Rows cursor over staged cells. Unlike the
// shared queueFakeRows it supports the **string repo_id destination the
// ACTIVE facts read scans into.
type deltaUnionCapRows struct {
	rows    [][]any
	index   int
	scans   *int
	scanErr error
	rowsErr error
}

// Next reports whether one more staged row is available.
func (r *deltaUnionCapRows) Next() bool { return r.index < len(r.rows) }

// Scan copies the current staged row into the destinations.
func (r *deltaUnionCapRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	if r.index >= len(r.rows) {
		return errors.New("scan called without row")
	}
	row := fixtures.PadQueueFakeRow(r.rows[r.index], len(dest))
	if len(dest) != len(row) {
		return fmt.Errorf("scan destination count = %d, want %d", len(dest), len(row))
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			value, ok := row[i].(string)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want string", i, row[i])
			}
			*target = value
		case **string:
			switch value := row[i].(type) {
			case nil:
				*target = nil
			case string:
				text := value
				*target = &text
			case *string:
				*target = value
			default:
				return fmt.Errorf("row[%d] type = %T, want string or nil", i, row[i])
			}
		case *bool:
			value, ok := row[i].(bool)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want bool", i, row[i])
			}
			*target = value
		case *[]byte:
			value, _ := row[i].([]byte)
			*target = value
		default:
			return fmt.Errorf("unsupported scan target %T", dest[i])
		}
	}
	r.index++
	if r.scans != nil {
		*r.scans++
	}
	return nil
}

// Err reports any staged iteration error.
func (r *deltaUnionCapRows) Err() error { return r.rowsErr }

// Close is a no-op for the fake.
func (r *deltaUnionCapRows) Close() error { return nil }

// deltaUnionCapDB routes the four ACTIVE-side statements to staged rows and
// records every call so the cap tests can pin the LIMIT argument.
type deltaUnionCapDB struct {
	calls       []deltaUnionCapCall
	generations [][]any
	bases       [][]any
	facts       [][]any
	deltas      [][]any
	genScans    int
	factScans   int
	genQueryErr error
	genScanErr  error
	genRowsErr  error
}

// QueryContext records the call and serves the staged rows for its statement.
func (d *deltaUnionCapDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	d.calls = append(d.calls, deltaUnionCapCall{query: query, args: append([]any(nil), args...)})
	switch query {
	case deltaUnionActiveGenerationsQuery:
		if d.genQueryErr != nil {
			return nil, d.genQueryErr
		}
		return &deltaUnionCapRows{
			rows:    d.generations,
			scans:   &d.genScans,
			scanErr: d.genScanErr,
			rowsErr: d.genRowsErr,
		}, nil
	case deltaUnionActiveBaseQuery:
		return &deltaUnionCapRows{rows: d.bases}, nil
	case deltaUnionActiveFactsQuery:
		return &deltaUnionCapRows{rows: d.facts, scans: &d.factScans}, nil
	case deltaUnionActiveDeltaRepoQuery:
		return &deltaUnionCapRows{rows: d.deltas}, nil
	default:
		return nil, fmt.Errorf("unexpected query %q", query)
	}
}

// ExecContext fails: the ACTIVE read never executes.
func (d *deltaUnionCapDB) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	return nil, errors.New("exec not expected on the delta-union ACTIVE read")
}

// deltaUnionCapFactRow builds one ACTIVE facts row in the read's scan order.
func deltaUnionCapFactRow(repoID, key string) []any {
	var repo any
	if repoID != "" {
		repo = repoID
	}
	return []any{
		"scope-1",
		repo,
		"gen-delta",
		"active",
		true,
		"file",
		key,
		"keep.go",
		false,
		false,
	}
}

// newDeltaUnionCapDB stages one delta-active generation plus its base and
// len(factRows) fact rows.
func newDeltaUnionCapDB(factRows [][]any) *deltaUnionCapDB {
	return &deltaUnionCapDB{
		generations: [][]any{{"scope-1", "gen-delta", true, "commit-a"}},
		bases:       [][]any{{"scope-1", "gen-base"}},
		facts:       factRows,
	}
}

// factsCall returns the recorded ACTIVE facts query call.
func (d *deltaUnionCapDB) factsCall(t *testing.T) deltaUnionCapCall {
	t.Helper()
	for _, call := range d.calls {
		if call.query == deltaUnionActiveFactsQuery {
			return call
		}
	}
	t.Fatal("ACTIVE facts query was never issued")
	return deltaUnionCapCall{}
}

// shrinkDeltaUnionFactCap lowers the package cap for one test and restores it.
func shrinkDeltaUnionFactCap(t *testing.T, capRows int) {
	t.Helper()
	prior := maxDeltaUnionActiveFactRows
	maxDeltaUnionActiveFactRows = capRows
	t.Cleanup(func() { maxDeltaUnionActiveFactRows = prior })
}

// TestFactStoreReadDeltaUnionActiveOverCapFailsClosed pins #11734: the ACTIVE
// facts read is bounded in SQL at cap+1, and serving more than the cap fails
// closed with a fact-rows cap error instead of accumulating rows unbounded
// in memory (the pod-OOM acceptance).
func TestFactStoreReadDeltaUnionActiveOverCapFailsClosed(t *testing.T) {
	shrinkDeltaUnionFactCap(t, 3)

	database := newDeltaUnionCapDB([][]any{
		deltaUnionCapFactRow("repo-1", "file:repo-1:a.go"),
		deltaUnionCapFactRow("repo-1", "file:repo-1:b.go"),
		deltaUnionCapFactRow("repo-1", "file:repo-1:c.go"),
		deltaUnionCapFactRow("repo-1", "file:repo-1:d.go"),
	})
	store := NewCompletenessStore(database)

	snapshot, err := store.ReadActive(context.Background(), []string{"scope-1"})
	var overCap *CapError
	if !errors.As(err, &overCap) {
		t.Fatalf("ReadDeltaUnionActive() error = %v, want *CapError", err)
	}
	if overCap.Count != 4 || overCap.Limit != 3 || overCap.Unit != "fact rows" || !overCap.AtLeast {
		t.Fatalf("cap error = %+v, want Count=4 Limit=3 Unit=fact rows AtLeast=true", overCap)
	}
	if len(snapshot.Rows) != 0 || len(snapshot.Deltas) != 0 {
		t.Fatalf("snapshot = %+v, want discarded on cap refusal", snapshot)
	}
	if got := database.factScans; got > 4 {
		t.Fatalf("fact rows scanned = %d, want at most cap+1 (4)", got)
	}
	call := database.factsCall(t)
	if len(call.args) != 3 {
		t.Fatalf("facts query args = %v, want (scopes, generations, limit)", call.args)
	}
	if got, want := call.args[2], 4; got != want {
		t.Fatalf("facts query LIMIT arg = %v, want cap+1 (%d)", got, want)
	}
}

// TestFactStoreReadDeltaUnionActiveOverCapCountsDroppedRows pins that rows
// dropped for an empty repo_id still count toward the cap: they were read
// into process memory to be dropped, so they are part of the bound.
func TestFactStoreReadDeltaUnionActiveOverCapCountsDroppedRows(t *testing.T) {
	shrinkDeltaUnionFactCap(t, 3)

	database := newDeltaUnionCapDB([][]any{
		deltaUnionCapFactRow("", "file::a.go"),
		deltaUnionCapFactRow("", "file::b.go"),
		deltaUnionCapFactRow("", "file::c.go"),
		deltaUnionCapFactRow("", "file::d.go"),
	})
	store := NewCompletenessStore(database)

	_, err := store.ReadActive(context.Background(), []string{"scope-1"})
	var overCap *CapError
	if !errors.As(err, &overCap) {
		t.Fatalf("ReadDeltaUnionActive() error = %v, want *CapError (drops count)", err)
	}
	if overCap.Count != 4 || overCap.Limit != 3 || !overCap.AtLeast {
		t.Fatalf("cap error = %+v, want Count=4 Limit=3 AtLeast=true", overCap)
	}
}

// TestFactStoreReadDeltaUnionActiveAtCapSucceeds pins the boundary: exactly
// the cap is a snapshot, not a refusal, and a dropped empty-repo row rides
// inside the cap without appearing in the snapshot.
func TestFactStoreReadDeltaUnionActiveAtCapSucceeds(t *testing.T) {
	shrinkDeltaUnionFactCap(t, 3)

	database := newDeltaUnionCapDB([][]any{
		deltaUnionCapFactRow("repo-1", "file:repo-1:a.go"),
		deltaUnionCapFactRow("", "file::dropped.go"),
		deltaUnionCapFactRow("repo-1", "file:repo-1:b.go"),
	})
	store := NewCompletenessStore(database)

	snapshot, err := store.ReadActive(context.Background(), []string{"scope-1"})
	if err != nil {
		t.Fatalf("ReadDeltaUnionActive() error = %v, want nil at the cap", err)
	}
	if got, want := len(snapshot.Rows), 2; got != want {
		t.Fatalf("snapshot rows = %d, want %d (empty-repo row dropped)", got, want)
	}
}

// TestDeltaUnionActiveFactsQueryIsBoundedWithoutOrdering pins the SQL shape:
// bounded by a parameterized LIMIT and never sorted (an ORDER BY would force
// Postgres to sort the whole wanted set before the bound applies).
func TestDeltaUnionActiveFactsQueryIsBoundedWithoutOrdering(t *testing.T) {
	t.Parallel()

	if !strings.Contains(deltaUnionActiveFactsQuery, "LIMIT $3") {
		t.Fatalf("deltaUnionActiveFactsQuery is missing the parameterized bound:\n%s", deltaUnionActiveFactsQuery)
	}
	if strings.Contains(deltaUnionActiveFactsQuery, "ORDER BY") {
		t.Fatalf("deltaUnionActiveFactsQuery must not order before the bound:\n%s", deltaUnionActiveFactsQuery)
	}
}

// generationsCall returns the recorded ACTIVE generations query call.
func (d *deltaUnionCapDB) generationsCall(t *testing.T) deltaUnionCapCall {
	t.Helper()
	for _, call := range d.calls {
		if call.query == deltaUnionActiveGenerationsQuery {
			return call
		}
	}
	t.Fatal("ACTIVE generations query was never issued")
	return deltaUnionCapCall{}
}

func stagedActiveGenerations(n int) [][]any {
	rows := make([][]any, n)
	for i := range n {
		rows[i] = []any{
			fmt.Sprintf("scope-%04d", i+1),
			fmt.Sprintf("gen-%04d", i+1),
			false,
			"",
		}
	}
	return rows
}

// TestFactStoreReadDeltaUnionActiveOverScopeCapFailsClosed pins #12300: the
// unfiltered ACTIVE generations read queries cap+1 (2001) rows and fails closed
// with *CapError (Unit: "scopes", AtLeast: true) past
// 2000 active scopes instead of silently truncating at LIMIT 2000.
func TestFactStoreReadDeltaUnionActiveOverScopeCapFailsClosed(t *testing.T) {
	database := &deltaUnionCapDB{
		generations: stagedActiveGenerations(2001),
		facts:       [][]any{deltaUnionCapFactRow("repo-1", "file:repo-1:a.go")},
	}
	store := NewCompletenessStore(database)

	snapshot, err := store.ReadActive(context.Background(), nil)
	var overCap *CapError
	if !errors.As(err, &overCap) {
		t.Fatalf("ReadDeltaUnionActive() error = %v, want *CapError", err)
	}
	if overCap.Count != 2001 || overCap.Limit != 2000 || overCap.Unit != "scopes" || !overCap.AtLeast {
		t.Fatalf("cap error = %+v, want Count=2001 Limit=2000 Unit=scopes AtLeast=true", overCap)
	}
	if len(snapshot.Rows) != 0 || len(snapshot.Deltas) != 0 {
		t.Fatalf("snapshot = %+v, want discarded on scope cap refusal", snapshot)
	}
	if got := database.genScans; got != 2001 {
		t.Fatalf("generation rows scanned = %d, want cap+1 (2001)", got)
	}
	if len(database.calls) != 1 {
		t.Fatalf("query calls = %d, want 1 (must refuse before base/facts/delta queries)", len(database.calls))
	}
	call := database.generationsCall(t)
	if len(call.args) != 3 {
		t.Fatalf("generations query args = %v, want (unfiltered, scopes, limit)", call.args)
	}
	if got, want := call.args[2], 2001; got != want {
		t.Fatalf("generations query LIMIT arg = %v, want cap+1 (%d)", got, want)
	}
}

// TestFactStoreReadDeltaUnionActiveAtScopeCapSucceeds pins the #12300 boundary:
// exactly 2000 active scopes succeeds without truncation.
func TestFactStoreReadDeltaUnionActiveAtScopeCapSucceeds(t *testing.T) {
	gens := stagedActiveGenerations(2000)
	gens[1999] = []any{"scope-2000", "gen-delta-2000", true, "commit-a"}
	database := &deltaUnionCapDB{
		generations: gens,
		bases:       [][]any{{"scope-2000", "gen-base-2000"}},
		facts: [][]any{
			{"scope-2000", "repo-2000", "gen-delta-2000", "active", true, "file", "file:repo-2000:a.go", "a.go", false, false},
		},
		deltas: [][]any{{"scope-2000", "gen-delta-2000", []byte(`["a.go"]`), []byte(`[]`)}},
	}
	store := NewCompletenessStore(database)

	snapshot, err := store.ReadActive(context.Background(), nil)
	if err != nil {
		t.Fatalf("ReadDeltaUnionActive() error = %v, want nil at the 2000-scope cap", err)
	}
	if len(snapshot.Rows) != 1 || snapshot.Rows[0].ScopeID != "scope-2000" {
		t.Fatalf("snapshot rows = %+v, want tail scope-2000 preserved at cap", snapshot.Rows)
	}
	if _, ok := snapshot.Deltas["scope-2000"]; !ok {
		t.Fatalf("snapshot deltas = %+v, want scope-2000 delta paths", snapshot.Deltas)
	}
}

// TestDeltaUnionActiveGenerationsQueryIsBounded pins the parameterized LIMIT
// replacing the silent LIMIT 2000 truncation (#12300).
func TestDeltaUnionActiveGenerationsQueryIsBounded(t *testing.T) {
	t.Parallel()

	if !strings.Contains(deltaUnionActiveGenerationsQuery, "LIMIT $3") {
		t.Fatalf("deltaUnionActiveGenerationsQuery is missing parameterized LIMIT $3:\n%s", deltaUnionActiveGenerationsQuery)
	}
	if strings.Contains(deltaUnionActiveGenerationsQuery, "LIMIT 2000") {
		t.Fatalf("deltaUnionActiveGenerationsQuery must not hardcode LIMIT 2000:\n%s", deltaUnionActiveGenerationsQuery)
	}
}

// TestFactStoreReadDeltaUnionActiveGenerationsErrorWrappingAndFilterArg pins
// the unfiltered flag ($1) and %w error wrapping across query, scan, and row
// iteration failures in readDeltaUnionActiveGenerations (#12300).
func TestFactStoreReadDeltaUnionActiveGenerationsErrorWrappingAndFilterArg(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	unfilteredDB := &deltaUnionCapDB{}
	if _, err := NewCompletenessStore(unfilteredDB).ReadActive(ctx, nil); err != nil {
		t.Fatalf("unfiltered ReadDeltaUnionActive() error = %v", err)
	}
	if got, want := unfilteredDB.generationsCall(t).args[0], true; got != want {
		t.Fatalf("unfiltered $1 arg = %v, want %v", got, want)
	}

	filteredDB := &deltaUnionCapDB{}
	if _, err := NewCompletenessStore(filteredDB).ReadActive(ctx, []string{"scope-1"}); err != nil {
		t.Fatalf("filtered ReadDeltaUnionActive() error = %v", err)
	}
	if got, want := filteredDB.generationsCall(t).args[0], false; got != want {
		t.Fatalf("filtered $1 arg = %v, want %v", got, want)
	}

	errQuery := errors.New("generations query boom")
	if _, err := NewCompletenessStore(&deltaUnionCapDB{genQueryErr: errQuery}).ReadActive(ctx, nil); !errors.Is(err, errQuery) {
		t.Fatalf("query error = %v, want wrapped %v", err, errQuery)
	}

	errScan := errors.New("generations scan boom")
	if _, err := NewCompletenessStore(&deltaUnionCapDB{
		generations: [][]any{{"scope-1", "gen-1", false, ""}},
		genScanErr:  errScan,
	}).ReadActive(ctx, nil); !errors.Is(err, errScan) {
		t.Fatalf("scan error = %v, want wrapped %v", err, errScan)
	}

	errRows := errors.New("generations rows boom")
	if _, err := NewCompletenessStore(&deltaUnionCapDB{genRowsErr: errRows}).ReadActive(ctx, nil); !errors.Is(err, errRows) {
		t.Fatalf("rows.Err error = %v, want wrapped %v", err, errRows)
	}
}

// TestFactStoreReadDeltaUnionActiveBatchesIncrementalChainResolution proves
// ReadDeltaUnionActive resolves multiple incremental delta-active scopes in one
// batched deltachain.ResolveBatch call rather than N per-scope Resolve calls (F-6).
func TestFactStoreReadDeltaUnionActiveBatchesIncrementalChainResolution(t *testing.T) {
	t.Parallel()

	chainBatchCalls := 0
	singleChainCalls := 0
	fakeDB := &deltaUnionCapDB{
		generations: [][]any{
			{"scope-1", "gen-1-d1", true, "sha-a", true},
			{"scope-2", "gen-2-d1", true, "sha-b", true},
			{"scope-3", "gen-3-d1", true, "sha-c", true},
		},
	}
	wrapper := &deltaUnionBatchSpyDB{
		inner: fakeDB,
		onQuery: func(query string) (db.Rows, bool) {
			if query == deltachain.BatchChainQuery {
				chainBatchCalls++
				return &deltaUnionCapRows{
					rows: [][]any{
						{"scope-1", "gen-1-f", false, "superseded", "sha-a"},
						{"scope-1", "gen-1-d1", true, "active", "sha-b"},
						{"scope-2", "gen-2-f", false, "superseded", "sha-b"},
						{"scope-2", "gen-2-d1", true, "active", "sha-c"},
						{"scope-3", "gen-3-f", false, "superseded", "sha-c"},
						{"scope-3", "gen-3-d1", true, "active", "sha-d"},
					},
				}, true
			}
			if query == deltachain.BasePrunedQuery {
				return &deltaUnionCapRows{}, true
			}
			if query == deltachain.ChainQuery {
				singleChainCalls++
				return &deltaUnionCapRows{}, true
			}
			return nil, false
		},
	}

	if _, err := NewCompletenessStore(wrapper).ReadActive(context.Background(), nil); err != nil {
		t.Fatalf("ReadDeltaUnionActive() error = %v", err)
	}
	if singleChainCalls != 0 {
		t.Fatalf("per-scope deltachain.ChainQuery calls = %d, want 0 (must batch via ResolveBatch)", singleChainCalls)
	}
	if chainBatchCalls != 1 {
		t.Fatalf("deltachain.BatchChainQuery calls = %d, want 1 for 3 incremental scopes", chainBatchCalls)
	}
}

type deltaUnionBatchSpyDB struct {
	inner   *deltaUnionCapDB
	onQuery func(query string) (db.Rows, bool)
}

func (s *deltaUnionBatchSpyDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if rows, handled := s.onQuery(query); handled {
		return rows, nil
	}
	return s.inner.QueryContext(ctx, query, args...)
}

func (s *deltaUnionBatchSpyDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return s.inner.ExecContext(ctx, query, args...)
}

// The ACTIVE Entity flag must count only the entity types the graph readers
// count (#7797 P1): both graph readers count (f)-[:CONTAINS]->(e:Function)
// nodes, while content_entity rows also carry Module/Parameter/Variable
// types the projection never writes as :Function nodes under the file.
// Flagging every content_entity row reads correct graphs as Drifted.
func TestDeltaUnionActiveFactsQueryCountsOnlyFunctionEntities(t *testing.T) {
	t.Parallel()

	for _, fragment := range []string{
		"entity_type",
		"IN ('function', 'Function')",
	} {
		if !strings.Contains(deltaUnionActiveFactsQuery, fragment) {
			t.Fatalf("deltaUnionActiveFactsQuery is missing %q", fragment)
		}
	}
}

func TestCompletenessStoreReadActiveErrorWrapping(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	chainErr := errors.New("incremental chain batch boom")
	chainSpy := &deltaUnionBatchSpyDB{
		inner: &deltaUnionCapDB{
			generations: [][]any{{"scope-1", "gen-d1", true, "sha-a", true}},
		},
		onQuery: func(query string) (db.Rows, bool) {
			if query == deltachain.BatchChainQuery {
				return &deltaUnionCapRows{rowsErr: chainErr}, true
			}
			return nil, false
		},
	}
	if _, err := NewCompletenessStore(chainSpy).ReadActive(ctx, nil); !errors.Is(err, chainErr) {
		t.Fatalf("incremental chain error = %v, want wrapped %v", err, chainErr)
	}

	baseQueryErr := errors.New("base query boom")
	if _, err := NewCompletenessStore(&deltaUnionBaseErrDB{
		inner:        newDeltaUnionCapDB(nil),
		baseQueryErr: baseQueryErr,
	}).ReadActive(ctx, nil); !errors.Is(err, baseQueryErr) {
		t.Fatalf("base query error = %v, want wrapped %v", err, baseQueryErr)
	}

	baseScanErr := errors.New("base scan boom")
	if _, err := NewCompletenessStore(&deltaUnionBaseErrDB{
		inner:       newDeltaUnionCapDB(nil),
		baseScanErr: baseScanErr,
	}).ReadActive(ctx, nil); !errors.Is(err, baseScanErr) {
		t.Fatalf("base scan error = %v, want wrapped %v", err, baseScanErr)
	}

	baseRowsErr := errors.New("base rows boom")
	if _, err := NewCompletenessStore(&deltaUnionBaseErrDB{
		inner:       newDeltaUnionCapDB(nil),
		baseRowsErr: baseRowsErr,
	}).ReadActive(ctx, nil); !errors.Is(err, baseRowsErr) {
		t.Fatalf("base rows error = %v, want wrapped %v", err, baseRowsErr)
	}
}

type deltaUnionBaseErrDB struct {
	inner        *deltaUnionCapDB
	baseQueryErr error
	baseScanErr  error
	baseRowsErr  error
}

func (d *deltaUnionBaseErrDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if query == deltaUnionActiveBaseQuery {
		if d.baseQueryErr != nil {
			return nil, d.baseQueryErr
		}
		return &deltaUnionCapRows{
			rows:    d.inner.bases,
			scanErr: d.baseScanErr,
			rowsErr: d.baseRowsErr,
		}, nil
	}
	return d.inner.QueryContext(ctx, query, args...)
}
