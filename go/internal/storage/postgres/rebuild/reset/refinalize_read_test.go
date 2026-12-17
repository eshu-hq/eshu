// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reset

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/recovery"
)

// readFakeRows replays (scope_id, generation_id, skip_reason, is_delta) rows.
// deltas[i] is row i's is_delta; a missing entry is false.
type readFakeRows struct {
	rows   [][3]string
	deltas []bool
	index  int
	err    error
}

func (r *readFakeRows) Next() bool { return r.index < len(r.rows) }

func (r *readFakeRows) Scan(dest ...any) error {
	row := r.rows[r.index]
	isDelta := r.index < len(r.deltas) && r.deltas[r.index]
	r.index++
	if len(dest) != 4 {
		return errors.New("scan destination count is not 4")
	}
	for i := range 3 {
		*dest[i].(*string) = row[i]
	}
	*dest[3].(*bool) = isDelta
	return nil
}

func (r *readFakeRows) Err() error   { return r.err }
func (r *readFakeRows) Close() error { return nil }

// readFakeQueryer serves one canned generation read and records the statement.
type readFakeQueryer struct {
	rows   [][3]string
	deltas []bool
	query  string
	args   []any
}

func (q *readFakeQueryer) QueryContext(_ context.Context, query string, args ...any) (Rows, error) {
	q.query = query
	q.args = args
	return &readFakeRows{rows: q.rows, deltas: q.deltas}, nil
}

type claimFenceReadErrorQueryer struct{ rows Rows }

func (q claimFenceReadErrorQueryer) QueryContext(context.Context, string, ...any) (Rows, error) {
	return q.rows, nil
}

func (claimFenceReadErrorQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected write")
}

func TestAcquireReducerClaimFenceReturnsLockTimeoutReadError(t *testing.T) {
	readErr := errors.New("lock_timeout read canceled")
	queryer := claimFenceReadErrorQueryer{rows: &readFakeRows{err: readErr}}
	_, err := AcquireReducerClaimFence(
		context.Background(), queryer, Generations{ScopeIDs: []string{"scope"}, GenerationIDs: []string{"gen"}},
	)
	if !errors.Is(err, readErr) {
		t.Fatalf("AcquireReducerClaimFence() error = %v, want lock_timeout read error", err)
	}
}

type claimFenceScalarRows struct {
	values   []any
	index    int
	err      error
	scanErr  error
	closeErr error
}

func (r *claimFenceScalarRows) Next() bool { return r.index < len(r.values) }

func (r *claimFenceScalarRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	val := r.values[r.index]
	r.index++
	switch target := dest[0].(type) {
	case *string:
		*target = val.(string)
	case *int64:
		*target = val.(int64)
	case *int:
		*target = val.(int)
	default:
		return errors.New("unsupported scalar scan destination")
	}
	return nil
}

func (r *claimFenceScalarRows) Err() error   { return r.err }
func (r *claimFenceScalarRows) Close() error { return r.closeErr }

type claimFenceScriptedQueryer struct {
	queries   []string
	queryArgs [][]any
	execs     []string
	execArgs  [][]any
	execErrs  []error
	responses []struct {
		rows Rows
		err  error
	}
}

func (q *claimFenceScriptedQueryer) QueryContext(_ context.Context, query string, args ...any) (Rows, error) {
	idx := len(q.queries)
	q.queries = append(q.queries, query)
	q.queryArgs = append(q.queryArgs, args)
	if idx < len(q.responses) {
		return q.responses[idx].rows, q.responses[idx].err
	}
	return &claimFenceScalarRows{}, nil
}

func (q *claimFenceScriptedQueryer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	idx := len(q.execs)
	q.execs = append(q.execs, query)
	q.execArgs = append(q.execArgs, args)
	if idx < len(q.execErrs) {
		return nil, q.execErrs[idx]
	}
	return nil, nil
}

func TestAcquireReducerClaimFenceQueriesOrderedRowLocksAndRestoresTimeout(t *testing.T) {
	t.Parallel()

	queryer := &claimFenceScriptedQueryer{
		responses: []struct {
			rows Rows
			err  error
		}{
			{rows: &claimFenceScalarRows{values: []any{"5s"}}},
			{rows: &claimFenceScalarRows{values: []any{int64(2)}}},
			{rows: &claimFenceScalarRows{values: []any{int64(3)}}},
			{rows: &claimFenceScalarRows{values: []any{0}}},
		},
	}
	gens := Generations{ScopeIDs: []string{"scope-b", "scope-a"}, GenerationIDs: []string{"gen-b", "gen-a"}}
	locked, err := AcquireReducerClaimFence(context.Background(), queryer, gens)
	if err != nil {
		t.Fatalf("AcquireReducerClaimFence() error = %v", err)
	}
	if locked != 3 {
		t.Fatalf("AcquireReducerClaimFence() locked = %d, want 3 (pass-2 count)", locked)
	}
	if len(queryer.queries) != 4 {
		t.Fatalf("queries = %d, want 4 (lock_timeout read, pass-1 row-lock fence, pass-2 row-lock fence, post-fence count)", len(queryer.queries))
	}
	for _, passIdx := range []int{1, 2} {
		fenceQuery := queryer.queries[passIdx]
		for _, want := range []string{
			"FROM fact_work_items AS w",
			"w.stage = 'reducer'",
			"w.status NOT IN ('succeeded', 'superseded')",
			`ORDER BY w.work_item_id COLLATE "C"`,
			"FOR NO KEY UPDATE",
		} {
			if !strings.Contains(fenceQuery, want) {
				t.Fatalf("claim fence pass %d query missing %q:\n%s", passIdx, want, fenceQuery)
			}
		}
		if strings.Contains(fenceQuery, "LOCK TABLE") {
			t.Fatalf("claim fence pass %d query must not use LOCK TABLE:\n%s", passIdx, fenceQuery)
		}
		if len(queryer.queryArgs[passIdx]) != 2 {
			t.Fatalf("claim fence pass %d args = %d, want 2 (scope_ids, generation_ids)", passIdx, len(queryer.queryArgs[passIdx]))
		}
	}
	if len(queryer.execs) != 3 {
		t.Fatalf("execs = %d, want 3 (set lock_timeout, exclusive scope advisory lock, restore lock_timeout)", len(queryer.execs))
	}
	if !strings.Contains(queryer.execs[1], "pg_advisory_xact_lock") || !strings.Contains(queryer.execs[1], "reducer_work_item_scope_fence") {
		t.Fatalf("second exec = %q, want exclusive per-scope advisory lock", queryer.execs[1])
	}
	if scopes, ok := queryer.execArgs[1][0].([]string); !ok || strings.Join(scopes, ",") != "scope-a,scope-b" {
		t.Fatalf("advisory lock scopes = %#v, want sorted [scope-a scope-b]", queryer.execArgs[1][0])
	}
	if got, _ := queryer.execArgs[2][0].(string); got != "5s" {
		t.Fatalf("restored lock_timeout = %q, want 5s", got)
	}
}

func TestAcquireReducerClaimFenceWrapsRowLockErrorsInClaimFenceError(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("row lock contended")
	for _, tc := range []struct {
		name      string
		queryResp Rows
		queryErr  error
		execErrs  []error
	}{
		{name: "query error", queryErr: sentinel},
		{name: "rows err", queryResp: &claimFenceScalarRows{err: sentinel}},
		{name: "advisory lock err", queryResp: &claimFenceScalarRows{values: []any{int64(1)}}, execErrs: []error{nil, sentinel}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			queryer := &claimFenceScriptedQueryer{
				execErrs: tc.execErrs,
				responses: []struct {
					rows Rows
					err  error
				}{
					{rows: &claimFenceScalarRows{values: []any{"0"}}},
					{rows: tc.queryResp, err: tc.queryErr},
				},
			}
			gens := Generations{ScopeIDs: []string{"scope-a"}, GenerationIDs: []string{"gen-a"}}
			_, err := AcquireReducerClaimFence(context.Background(), queryer, gens)
			var fenceErr *ClaimFenceLockTimeoutError
			if !errors.As(err, &fenceErr) || !errors.Is(err, sentinel) {
				t.Fatalf("AcquireReducerClaimFence() error = %v, want *ClaimFenceLockTimeoutError wrapping %v", err, sentinel)
			}
		})
	}
}

func TestAssertRetirementFencedAlwaysChecksLiveLeasesEvenWhenRetiredNonZero(t *testing.T) {
	t.Parallel()

	queryer := &claimFenceScriptedQueryer{
		responses: []struct {
			rows Rows
			err  error
		}{
			{rows: &claimFenceScalarRows{values: []any{1}}},
			{rows: &claimFenceScalarRows{}},
		},
	}
	gens := Generations{ScopeIDs: []string{"scope-a"}, GenerationIDs: []string{"gen-a"}}
	err := AssertRetirementFenced(context.Background(), queryer, gens, 1)
	var inflightErr *InflightReducersError
	if !errors.As(err, &inflightErr) {
		t.Fatalf("AssertRetirementFenced(retired=1, live=1) error = %v, want *InflightReducersError", err)
	}
	if len(queryer.queries) < 1 {
		t.Fatal("AssertRetirementFenced(retired=1) skipped live-lease query")
	}
}

func TestAcquireReducerClaimFenceWrapsAllNonLockErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("wrapped cause")
	gens := Generations{ScopeIDs: []string{"scope-a"}, GenerationIDs: []string{"gen-a"}}
	type resp struct {
		rows Rows
		err  error
	}
	cases := []struct {
		name      string
		responses []resp
		execErrs  []error
	}{
		{
			name:      "read lock_timeout query error",
			responses: []resp{{err: sentinel}},
		},
		{
			name:      "scan lock_timeout error",
			responses: []resp{{rows: &claimFenceScalarRows{values: []any{"0"}, scanErr: sentinel}}},
		},
		{
			name:      "close lock_timeout error",
			responses: []resp{{rows: &claimFenceScalarRows{values: []any{"0"}, closeErr: sentinel}}},
		},
		{
			name:      "set lock_timeout exec error",
			responses: []resp{{rows: &claimFenceScalarRows{values: []any{"0"}}}},
			execErrs:  []error{sentinel},
		},
		{
			name: "scan locked count error",
			responses: []resp{
				{rows: &claimFenceScalarRows{values: []any{"0"}}},
				{rows: &claimFenceScalarRows{values: []any{int64(1)}, scanErr: sentinel}},
			},
		},
		{
			name: "restore lock_timeout exec error",
			responses: []resp{
				{rows: &claimFenceScalarRows{values: []any{"0"}}},
				{rows: &claimFenceScalarRows{values: []any{int64(1)}}},
				{rows: &claimFenceScalarRows{values: []any{int64(1)}}},
			},
			execErrs: []error{nil, nil, sentinel},
		},
		{
			name: "recheck inflight error",
			responses: []resp{
				{rows: &claimFenceScalarRows{values: []any{"0"}}},
				{rows: &claimFenceScalarRows{values: []any{int64(1)}}},
				{rows: &claimFenceScalarRows{values: []any{int64(1)}}},
				{err: sentinel},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			queryer := &claimFenceScriptedQueryer{execErrs: tc.execErrs}
			for _, r := range tc.responses {
				queryer.responses = append(queryer.responses, struct {
					rows Rows
					err  error
				}{rows: r.rows, err: r.err})
			}
			_, err := AcquireReducerClaimFence(context.Background(), queryer, gens)
			if !errors.Is(err, sentinel) {
				t.Fatalf("AcquireReducerClaimFence() error = %v, want wrapped %v", err, sentinel)
			}
		})
	}
}

// TestReadAffectedGenerationsSplitsCoveredFromSkipped pins the classification
// contract of the single read (#7116): a row with a skip reason is reported and
// never enters the generation set the five statements bind, and a row without
// one is covered.
func TestReadAffectedGenerationsSplitsCoveredFromSkipped(t *testing.T) {
	t.Parallel()

	q := &readFakeQueryer{rows: [][3]string{
		{"scope-active", "gen-active", ""},
		{"scope-failed", "gen-failed", ""},
		{"scope-empty", "", recovery.SkipReasonNoRecoverableGeneration},
		{"scope-pending", "", recovery.SkipReasonNewestGenerationNotFailed},
		{"scope-new", "", recovery.SkipReasonNoActiveGeneration},
	}}

	generations, skipped, err := ReadAffectedGenerations(context.Background(), q, recovery.RefinalizeFilter{AllScopes: true})
	if err != nil {
		t.Fatalf("ReadAffectedGenerations() error = %v, want nil", err)
	}

	if got, want := strings.Join(generations.ScopeIDs, ","), "scope-active,scope-failed"; got != want {
		t.Fatalf("covered scope ids = %q, want %q: a skipped scope must not enter the bound set", got, want)
	}
	if got, want := strings.Join(generations.GenerationIDs, ","), "gen-active,gen-failed"; got != want {
		t.Fatalf("covered generation ids = %q, want %q", got, want)
	}
	if got, want := skipped.Total(), 3; got != want {
		t.Fatalf("skipped total = %d, want %d; ByReason = %v", got, want, skipped.ByReason)
	}
	for _, reason := range []string{
		recovery.SkipReasonNoRecoverableGeneration,
		recovery.SkipReasonNewestGenerationNotFailed,
		recovery.SkipReasonNoActiveGeneration,
	} {
		if skipped.ByReason[reason] != 1 {
			t.Fatalf("skipped.ByReason[%q] = %d, want 1", reason, skipped.ByReason[reason])
		}
	}
	if skipped.ByReason == nil || skipped.Samples == nil {
		t.Fatal("skipped maps must be non-nil so the response always carries the report")
	}
}

// TestReadAffectedGenerationsReportsUnknownNamedScopes proves a named id that
// matched no ingestion_scopes row is reported once, in sorted order, and that
// the all-scopes path never invents unknown scopes.
func TestReadAffectedGenerationsReportsUnknownNamedScopes(t *testing.T) {
	t.Parallel()

	q := &readFakeQueryer{rows: [][3]string{{"scope-known", "gen-known", ""}}}
	_, skipped, err := ReadAffectedGenerations(context.Background(), q, recovery.RefinalizeFilter{
		ScopeIDs: []string{"scope-known", "zz-missing", "aa-missing", "zz-missing"},
	})
	if err != nil {
		t.Fatalf("ReadAffectedGenerations() error = %v, want nil", err)
	}
	if got, want := skipped.ByReason[recovery.SkipReasonUnknownScope], 2; got != want {
		t.Fatalf("unknown_scope count = %d, want %d (a scope named twice counts once)", got, want)
	}
	if got, want := strings.Join(skipped.Samples[recovery.SkipReasonUnknownScope], ","), "aa-missing,zz-missing"; got != want {
		t.Fatalf("unknown_scope sample = %q, want %q", got, want)
	}

	allScopes := &readFakeQueryer{rows: nil}
	_, skipped, err = ReadAffectedGenerations(context.Background(), allScopes, recovery.RefinalizeFilter{AllScopes: true})
	if err != nil {
		t.Fatalf("ReadAffectedGenerations(AllScopes) error = %v, want nil", err)
	}
	if skipped.Total() != 0 {
		t.Fatalf("all-scopes over an empty deployment skipped %d, want 0", skipped.Total())
	}
}

// TestAffectedGenerationsQueryReportsEveryClosedSkipReason keeps the SQL and the
// Go vocabulary from drifting: each reason the report can carry must be a
// literal the read returns, or a scope classified in SQL would be reported under
// a name no consumer knows.
func TestAffectedGenerationsQueryReportsEveryClosedSkipReason(t *testing.T) {
	t.Parallel()

	query, _ := AffectedGenerationsQuery(recovery.RefinalizeFilter{AllScopes: true})
	for _, reason := range []string{
		recovery.SkipReasonNoRecoverableGeneration,
		recovery.SkipReasonNewestGenerationNotFailed,
		recovery.SkipReasonNoActiveGeneration,
	} {
		if !strings.Contains(query, "'"+reason+"'") {
			t.Fatalf("AffectedGenerationsQuery never returns skip reason %q:\n%s", reason, query)
		}
	}
}
