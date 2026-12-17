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
	err := AcquireReducerClaimFence(
		context.Background(), queryer, Generations{ScopeIDs: []string{"scope"}, GenerationIDs: []string{"gen"}},
	)
	if !errors.Is(err, readErr) {
		t.Fatalf("AcquireReducerClaimFence() error = %v, want lock_timeout read error", err)
	}
}

type claimFenceScalarRows struct {
	values []any
	index  int
	err    error
}

func (r *claimFenceScalarRows) Next() bool { return r.index < len(r.values) }

func (r *claimFenceScalarRows) Scan(dest ...any) error {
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
func (r *claimFenceScalarRows) Close() error { return nil }

type claimFenceScriptedQueryer struct {
	queries   []string
	queryArgs [][]any
	execs     []string
	execArgs  [][]any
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
	q.execs = append(q.execs, query)
	q.execArgs = append(q.execArgs, args)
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
			{rows: &claimFenceScalarRows{values: []any{int64(3)}}},
			{rows: &claimFenceScalarRows{values: []any{0}}},
		},
	}
	gens := Generations{ScopeIDs: []string{"scope-a"}, GenerationIDs: []string{"gen-a"}}
	if err := AcquireReducerClaimFence(context.Background(), queryer, gens); err != nil {
		t.Fatalf("AcquireReducerClaimFence() error = %v", err)
	}
	if len(queryer.queries) != 3 {
		t.Fatalf("queries = %d, want 3 (lock_timeout read, row-lock fence, post-fence count)", len(queryer.queries))
	}
	fenceQuery := queryer.queries[1]
	for _, want := range []string{
		"FROM fact_work_items AS w",
		"w.stage = 'reducer'",
		"w.status NOT IN ('succeeded', 'superseded')",
		`ORDER BY w.work_item_id COLLATE "C"`,
		"FOR NO KEY UPDATE",
	} {
		if !strings.Contains(fenceQuery, want) {
			t.Fatalf("claim fence query missing %q:\n%s", want, fenceQuery)
		}
	}
	if strings.Contains(fenceQuery, "LOCK TABLE") {
		t.Fatalf("claim fence query must not use LOCK TABLE:\n%s", fenceQuery)
	}
	if len(queryer.queryArgs[1]) != 2 {
		t.Fatalf("claim fence args = %d, want 2 (scope_ids, generation_ids)", len(queryer.queryArgs[1]))
	}
	if len(queryer.execs) != 2 {
		t.Fatalf("execs = %d, want 2 (set lock_timeout, restore lock_timeout)", len(queryer.execs))
	}
	if got, _ := queryer.execArgs[1][0].(string); got != "5s" {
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
	}{
		{name: "query error", queryErr: sentinel},
		{name: "rows err", queryResp: &claimFenceScalarRows{err: sentinel}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			queryer := &claimFenceScriptedQueryer{
				responses: []struct {
					rows Rows
					err  error
				}{
					{rows: &claimFenceScalarRows{values: []any{"0"}}},
					{rows: tc.queryResp, err: tc.queryErr},
				},
			}
			gens := Generations{ScopeIDs: []string{"scope-a"}, GenerationIDs: []string{"gen-a"}}
			err := AcquireReducerClaimFence(context.Background(), queryer, gens)
			var fenceErr *ClaimFenceLockTimeoutError
			if !errors.As(err, &fenceErr) || !errors.Is(err, sentinel) {
				t.Fatalf("AcquireReducerClaimFence() error = %v, want *ClaimFenceLockTimeoutError wrapping %v", err, sentinel)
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
