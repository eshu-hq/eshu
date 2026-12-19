// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	apilibadmin "github.com/eshu-hq/eshu/go/apilib/admin"
	"github.com/eshu-hq/eshu/go/internal/goldengate"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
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
	rows  [][]any
	index int
	scans *int
}

// Next reports whether one more staged row is available.
func (r *deltaUnionCapRows) Next() bool { return r.index < len(r.rows) }

// Scan copies the current staged row into the destinations.
func (r *deltaUnionCapRows) Scan(dest ...any) error {
	if r.index >= len(r.rows) {
		return errors.New("scan called without row")
	}
	row := r.rows[r.index]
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

// Err reports no staged iteration error.
func (r *deltaUnionCapRows) Err() error { return nil }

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
}

// QueryContext records the call and serves the staged rows for its statement.
func (d *deltaUnionCapDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	d.calls = append(d.calls, deltaUnionCapCall{query: query, args: append([]any(nil), args...)})
	switch query {
	case deltaUnionActiveGenerationsQuery:
		return &deltaUnionCapRows{rows: d.generations, scans: &d.genScans}, nil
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
	store := NewFactStore(database)

	snapshot, err := store.ReadDeltaUnionActive(context.Background(), []string{"scope-1"})
	var overCap *apilibadmin.DeltaUnionCapError
	if !errors.As(err, &overCap) {
		t.Fatalf("ReadDeltaUnionActive() error = %v, want *DeltaUnionCapError", err)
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
	store := NewFactStore(database)

	_, err := store.ReadDeltaUnionActive(context.Background(), []string{"scope-1"})
	var overCap *apilibadmin.DeltaUnionCapError
	if !errors.As(err, &overCap) {
		t.Fatalf("ReadDeltaUnionActive() error = %v, want *DeltaUnionCapError (drops count)", err)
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
	store := NewFactStore(database)

	snapshot, err := store.ReadDeltaUnionActive(context.Background(), []string{"scope-1"})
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
// with *apilibadmin.DeltaUnionCapError (Unit: "scopes", AtLeast: true) past
// 2000 active scopes instead of silently truncating at LIMIT 2000.
func TestFactStoreReadDeltaUnionActiveOverScopeCapFailsClosed(t *testing.T) {
	database := &deltaUnionCapDB{
		generations: stagedActiveGenerations(2001),
		facts:       [][]any{deltaUnionCapFactRow("repo-1", "file:repo-1:a.go")},
	}
	store := NewFactStore(database)

	snapshot, err := store.ReadDeltaUnionActive(context.Background(), nil)
	var overCap *apilibadmin.DeltaUnionCapError
	if !errors.As(err, &overCap) {
		t.Fatalf("ReadDeltaUnionActive() error = %v, want *DeltaUnionCapError", err)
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
		deltas: [][]any{{"scope-2000", []byte(`["a.go"]`), []byte(`[]`)}},
	}
	store := NewFactStore(database)

	snapshot, err := store.ReadDeltaUnionActive(context.Background(), nil)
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

func openDeltaUnionScopeCapLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	if dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN")); dsn != "" {
		t.Setenv("ESHU_POSTGRES_TEST_DSN", dsn)
	}
	ctx, sqlDB := openDeltaUnionLiveDB(t)
	if _, err := sqlDB.ExecContext(ctx, `
		CREATE UNIQUE INDEX scope_generations_active_scope_idx
		    ON scope_generations (scope_id)
		    WHERE status = 'active'`); err != nil {
		t.Fatalf("create active scope unique index: %v", err)
	}
	return ctx, sqlDB
}

// TestFactStoreReadDeltaUnionActiveScopeCapLive proves #12300 on live
// PostgreSQL 18: 2000 active scopes (1999 full-active + tail delta-active
// scope-2000) succeeds without truncating scope-2000, and adding a 2001st
// active scope (scope-0000, which previously pushed scope-2000 off LIMIT 2000)
// fails closed with *apilibadmin.DeltaUnionCapError (Unit: "scopes",
// AtLeast: true).
func TestFactStoreReadDeltaUnionActiveScopeCapLive(t *testing.T) {
	ctx, sqlDB := openDeltaUnionScopeCapLiveDB(t)
	now := time.Now().UTC().Truncate(time.Second)

	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO ingestion_scopes (scope_id)
		SELECT 'scope-' || lpad(i::text, 4, '0')
		FROM generate_series(1, 2000) AS i`); err != nil {
		t.Fatalf("seed 2000 scopes: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, source_commit_sha, is_delta,
			 observed_at, ingested_at, status, activated_at)
		SELECT 'gen-full-' || lpad(i::text, 4, '0'), 'scope-' || lpad(i::text, 4, '0'),
		       'sync', 'commit-full', false, $1, $1, 'active', $1
		FROM generate_series(1, 1999) AS i`, now); err != nil {
		t.Fatalf("seed 1999 full-active generations: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, source_commit_sha, is_delta,
			 observed_at, ingested_at, status, activated_at, delta_baseline_commit_sha)
		VALUES
			('gen-2000-base', 'scope-2000', 'sync', 'commit-base', false, $1, $1, 'superseded', $1, NULL),
			('gen-2000-delta', 'scope-2000', 'sync', 'commit-delta', true, $2, $2, 'active', $2, 'commit-base')`,
		now.Add(-time.Hour), now); err != nil {
		t.Fatalf("seed tail delta-active scope-2000: %v", err)
	}
	for _, fact := range []struct {
		id, gen, kind, key, payload string
	}{
		{"f-base-keep", "gen-2000-base", "file", "file:repo-2000:keep.go", `{"repo_id":"repo-2000","relative_path":"keep.go"}`},
		{"f-base-old", "gen-2000-base", "file", "file:repo-2000:old.go", `{"repo_id":"repo-2000","relative_path":"old.go"}`},
		{"f-delta-repo", "gen-2000-delta", "repository", "repository:repo-2000", `{"repo_id":"repo-2000","delta_generation":true,"delta_relative_paths":["new.go"],"delta_deleted_relative_paths":["old.go"]}`},
		{"f-delta-new", "gen-2000-delta", "file", "file:repo-2000:new.go", `{"repo_id":"repo-2000","relative_path":"new.go"}`},
	} {
		if _, err := sqlDB.ExecContext(ctx, `
			INSERT INTO fact_records
				(fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
				 source_system, source_fact_key, observed_at, ingested_at, payload)
			VALUES ($1, 'scope-2000', $2, $3, $4, 'git', $4, $5, $5, $6::jsonb)`,
			fact.id, fact.gen, fact.kind, fact.key, now, fact.payload); err != nil {
			t.Fatalf("seed fact %s: %v", fact.id, err)
		}
	}

	store := NewFactStore(SQLDB{DB: sqlDB})
	snapshot, err := store.ReadDeltaUnionActive(ctx, nil)
	if err != nil {
		t.Fatalf("ReadDeltaUnionActive() at 2000 scopes error = %v, want nil", err)
	}
	expected := goldengate.AssembleDeltaUnionExpectations(snapshot.Rows, snapshot.Deltas)
	if len(expected) != 1 || expected[0].RepoID != "repo-2000" || !expected[0].ActiveIsDelta {
		t.Fatalf("expectations at 2000 scopes = %+v, want tail delta repo-2000 preserved", expected)
	}
	if _, ok := expected[0].Files["keep.go"]; !ok {
		t.Fatalf("expected files = %v, want keep.go from base", expected[0].Files)
	}
	if _, ok := expected[0].Files["new.go"]; !ok {
		t.Fatalf("expected files = %v, want new.go from delta", expected[0].Files)
	}
	if _, ok := expected[0].Files["old.go"]; ok {
		t.Fatalf("expected files = %v, want deleted old.go excluded", expected[0].Files)
	}

	// Insert a 2001st active scope sorting before scope-2000: previously
	// LIMIT 2000 silently truncated scope-2000 out of the unfiltered check.
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO ingestion_scopes (scope_id) VALUES ('scope-0000')`); err != nil {
		t.Fatalf("seed scope-0000: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, source_commit_sha, is_delta,
			 observed_at, ingested_at, status, activated_at)
		VALUES ('gen-full-0000', 'scope-0000', 'sync', 'commit-full', false, $1, $1, 'active', $1)`,
		now); err != nil {
		t.Fatalf("seed gen-full-0000: %v", err)
	}

	overSnapshot, err := store.ReadDeltaUnionActive(ctx, nil)
	var overCap *apilibadmin.DeltaUnionCapError
	if !errors.As(err, &overCap) {
		t.Fatalf("ReadDeltaUnionActive() at 2001 scopes error = %v, want *DeltaUnionCapError", err)
	}
	if overCap.Count != 2001 || overCap.Limit != 2000 || overCap.Unit != "scopes" || !overCap.AtLeast {
		t.Fatalf("cap error = %+v, want Count=2001 Limit=2000 Unit=scopes AtLeast=true", overCap)
	}
	if len(overSnapshot.Rows) != 0 || len(overSnapshot.Deltas) != 0 {
		t.Fatalf("snapshot = %+v, want discarded on scope cap refusal", overSnapshot)
	}
}
