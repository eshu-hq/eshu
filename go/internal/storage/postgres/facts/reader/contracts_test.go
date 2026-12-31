// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reader

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

func envelope(kind, scope, generation string, observed time.Time, factID string) facts.Envelope {
	return facts.Envelope{FactKind: kind, ScopeID: scope, GenerationID: generation, ObservedAt: observed, FactID: factID}
}

func TestSortByKeysetOrdersEachKeyColumnIndependently(t *testing.T) {
	t.Parallel()

	later := epoch.Add(time.Hour)
	// Each pair differs in exactly one column, so a comparison that skips or
	// inverts any column puts the pair in the wrong order.
	pairs := [][2]facts.Envelope{
		{envelope("a", "s", "g", epoch, "f"), envelope("b", "s", "g", epoch, "f")},
		{envelope("k", "s1", "g", epoch, "f"), envelope("k", "s2", "g", epoch, "f")},
		{envelope("k", "s", "g1", epoch, "f"), envelope("k", "s", "g2", epoch, "f")},
		{envelope("k", "s", "g", epoch, "f"), envelope("k", "s", "g", later, "f")},
		{envelope("k", "s", "g", epoch, "f1"), envelope("k", "s", "g", epoch, "f2")},
	}
	for _, pair := range pairs {
		rows := []facts.Envelope{pair[1], pair[0]}
		sortByKeyset(rows)
		if rows[0].FactID != pair[0].FactID || rows[0].FactKind != pair[0].FactKind || rows[0].ScopeID != pair[0].ScopeID ||
			rows[0].GenerationID != pair[0].GenerationID || !rows[0].ObservedAt.Equal(pair[0].ObservedAt) {
			t.Fatalf("sortByKeyset() = %+v, want %+v first", rows, pair[0])
		}
	}
}

func TestListActiveFactsByKindsSkipsBaseReadWithoutDeltaScopes(t *testing.T) {
	t.Parallel()

	q := &fake.ExecQueryer{}
	q.Routes = []fake.Route{router(map[string][]fake.Rows{
		"file": {{Data: [][]any{row("f1", "s1", "g1", "file", epoch)}}},
	}, map[string]int{})}
	rows, err := New(Env{DB: q, PageSize: 10}).ListActiveFactsByKinds(context.Background(), []string{"file"})
	if err != nil {
		t.Fatalf("ListActiveFactsByKinds() error = %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	for _, call := range q.Queries {
		if strings.Contains(call.Query, "unnest($7") {
			t.Fatal("base read issued although no delta-active scope exists")
		}
	}
}

func TestPageErrorsKeepTheirCause(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	t.Run("iteration error", func(t *testing.T) {
		t.Parallel()
		q := &fake.ExecQueryer{Routes: []fake.Route{func(query string, args []any) (*fake.Rows, bool) {
			if isTargetsQuery(query) {
				return &fake.Rows{}, true
			}
			return &fake.Rows{IterErr: boom}, true
		}}}
		_, err := New(Env{DB: q}).ListActiveFactsByKinds(context.Background(), []string{"file"})
		if !errors.Is(err, boom) {
			t.Fatalf("error = %v, want wrapped %v", err, boom)
		}
	})
	t.Run("scan error", func(t *testing.T) {
		t.Parallel()
		q := &fake.ExecQueryer{Routes: []fake.Route{func(query string, args []any) (*fake.Rows, bool) {
			if isTargetsQuery(query) {
				return &fake.Rows{}, true
			}
			return &fake.Rows{Data: [][]any{{"too", "few"}}}, true
		}}}
		// The fake does not advance past a row that fails to scan, so a reader
		// that ignored the scan error would loop forever; bound the call.
		done := make(chan error, 1)
		go func() {
			_, err := New(Env{DB: q}).ListActiveFactsByKinds(context.Background(), []string{"file"})
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil || errors.Unwrap(err) == nil {
				t.Fatalf("error = %v, want a wrapped scan error", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("reader kept scanning after a row failed to scan")
		}
	})
}

func TestDeltaBaseRefusedErrorContract(t *testing.T) {
	t.Parallel()

	probe := errors.New("probe failed")
	withProbe := &DeltaBaseRefusedError{ScopeID: "s1", GenerationID: "g1", Outcome: "base_missing", ProbeErr: probe}
	if !errors.Is(withProbe, probe) || !withProbe.Retryable() {
		t.Fatalf("probe refusal must unwrap to its cause and be retryable: %v", withProbe)
	}
	if !strings.Contains(withProbe.Error(), "s1") || !strings.Contains(withProbe.Error(), probe.Error()) {
		t.Fatalf("Error() = %q, want scope and probe cause", withProbe.Error())
	}
	missing := &DeltaBaseRefusedError{ScopeID: "s1", GenerationID: "g1", Outcome: "base_missing"}
	if missing.Retryable() || strings.HasSuffix(missing.Error(), ": ") {
		t.Fatalf("a missing base must not be retryable or end in an empty cause: %v", missing)
	}
	if missing.FailureClass() != DeltaBaseRefusalFailureClass {
		t.Fatalf("FailureClass() = %q, want %q", missing.FailureClass(), DeltaBaseRefusalFailureClass)
	}
	if withProbe.FailureClass() != "" {
		t.Fatalf("probe FailureClass() = %q, want empty so a transient probe is not classified as %q", withProbe.FailureClass(), DeltaBaseRefusalFailureClass)
	}
}

func TestDeltaBaseRefusalPrefersProbeFailure(t *testing.T) {
	t.Parallel()

	if err := deltaBaseRefusal(nil); err != nil {
		t.Fatalf("deltaBaseRefusal(nil) = %v, want nil", err)
	}
	probe := errors.New("probe failed")
	refusals := []overlay.Refusal{
		{Target: overlay.Target{ScopeID: "s1", GenerationID: "g1"}, Outcome: "base_missing"},
		{Target: overlay.Target{ScopeID: "s2", GenerationID: "g2"}, Outcome: "base_missing", ProbeErr: probe},
	}
	var refused *DeltaBaseRefusedError
	if err := deltaBaseRefusal(refusals); !errors.As(err, &refused) || refused.ScopeID != "s2" || !refused.Retryable() {
		t.Fatalf("deltaBaseRefusal() = %v, want the retryable probe refusal for s2", err)
	}
	if err := deltaBaseRefusal(refusals[:1]); !errors.As(err, &refused) || refused.ScopeID != "s1" || refused.Retryable() {
		t.Fatalf("deltaBaseRefusal() = %v, want the non-retryable refusal for s1", err)
	}
}

func TestBaseReadErrorKeepsItsCause(t *testing.T) {
	t.Parallel()

	boom := errors.New("base read failed")
	q := &fake.ExecQueryer{}
	q.Routes = []fake.Route{func(query string, args []any) (*fake.Rows, bool) {
		switch {
		case isTargetsQuery(query):
			return &fake.Rows{Data: [][]any{{"s1", "gd", "base-sha", "union-sha", `["gb"]`, false}}}, true
		case strings.Contains(query, "unnest($7"):
			return &fake.Rows{FailWith: boom}, true
		}
		return &fake.Rows{}, true
	}}
	_, err := New(Env{DB: q}).ListActiveFactsByKinds(context.Background(), []string{"file"})
	if !errors.Is(err, boom) {
		t.Fatalf("error = %v, want wrapped %v", err, boom)
	}
}

func TestRowLimitExceededErrorContract(t *testing.T) {
	t.Parallel()

	err := &RowLimitExceededError{Read: "list active facts by kind", Limit: 42}
	if err.Retryable() {
		t.Fatalf("RowLimitExceededError must not be retryable: %v", err)
	}
	if err.FailureClass() != RowLimitExceededFailureClass {
		t.Fatalf("FailureClass() = %q, want %q", err.FailureClass(), RowLimitExceededFailureClass)
	}
	if !strings.Contains(err.Error(), "list active facts by kind") || !strings.Contains(err.Error(), "42") {
		t.Fatalf("Error() = %q, want read name and limit", err.Error())
	}
	if got := New(Env{}).env.MaxRows; got != DefaultMaxRows {
		t.Fatalf("default MaxRows = %d, want %d", got, DefaultMaxRows)
	}
}

func TestListActiveFactsByKindsEnforcesMaxRows(t *testing.T) {
	t.Parallel()

	t.Run("exact_boundary_succeeds_and_caps_final_page_limit", func(t *testing.T) {
		t.Parallel()
		q := &fake.ExecQueryer{}
		calls := map[string]int{}
		q.Routes = []fake.Route{router(map[string][]fake.Rows{
			"file": {
				{Data: [][]any{row("f1", "s1", "g1", "file", epoch), row("f2", "s1", "g1", "file", epoch.Add(time.Second))}},
				{Data: [][]any{row("f3", "s2", "g2", "file", epoch)}},
			},
		}, calls)}

		got, err := New(Env{DB: q, PageSize: 2, MaxRows: 3}).ListActiveFactsByKinds(context.Background(), []string{"file"})
		if err != nil {
			t.Fatalf("ListActiveFactsByKinds() error = %v, want exact boundary 3 to succeed", err)
		}
		if len(got) != 3 {
			t.Fatalf("rows = %d, want 3", len(got))
		}
		var pageLimits []int
		for _, call := range q.Queries {
			if !isTargetsQuery(call.Query) {
				pageLimits = append(pageLimits, call.Args[6].(int))
			}
		}
		// Page 1: min(2, 3+1)=2; Page 2: remaining=1 -> min(2, 1+1)=2.
		if len(pageLimits) != 2 || pageLimits[0] != 2 || pageLimits[1] != 2 {
			t.Fatalf("page limits = %v, want [2 2]", pageLimits)
		}
	})

	t.Run("caps_page_limit_to_remaining_plus_one_when_max_rows_below_page_size", func(t *testing.T) {
		t.Parallel()
		q := &fake.ExecQueryer{}
		calls := map[string]int{}
		q.Routes = []fake.Route{router(map[string][]fake.Rows{
			"file": {{Data: [][]any{row("f1", "s1", "g1", "file", epoch), row("f2", "s1", "g1", "file", epoch.Add(time.Second))}}},
		}, calls)}

		got, err := New(Env{DB: q, PageSize: 500, MaxRows: 2}).ListActiveFactsByKinds(context.Background(), []string{"file"})
		if err != nil {
			t.Fatalf("ListActiveFactsByKinds() error = %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("rows = %d, want 2", len(got))
		}
		for _, call := range q.Queries {
			if !isTargetsQuery(call.Query) {
				if limit := call.Args[6].(int); limit != 3 {
					t.Fatalf("SQL limit = %d, want remaining+1 = 3", limit)
				}
			}
		}
	})

	t.Run("exact_page_multiple_probes_with_limit_one_and_fails_on_extra_row", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&buf, nil))
		q := &fake.ExecQueryer{}
		calls := map[string]int{}
		q.Routes = []fake.Route{router(map[string][]fake.Rows{
			"file": {
				{Data: [][]any{row("f1", "s1", "g1", "file", epoch), row("f2", "s1", "g1", "file", epoch.Add(time.Second))}},
				{Data: [][]any{row("f3", "s2", "g2", "file", epoch)}},
			},
		}, calls)}

		_, err := New(Env{DB: q, PageSize: 2, MaxRows: 2, Logger: logger}).ListActiveFactsByKinds(context.Background(), []string{"file"})
		var limitErr *RowLimitExceededError
		if !errors.As(err, &limitErr) {
			t.Fatalf("error = %v, want *RowLimitExceededError", err)
		}
		if limitErr.Limit != 2 || limitErr.Read != "list active facts by kind" {
			t.Fatalf("limitErr = %+v, want Limit=2 Read=list active facts by kind", limitErr)
		}
		if !strings.Contains(buf.String(), "fact reader row limit exceeded") {
			t.Fatalf("logger output = %q, want warning log", buf.String())
		}
		var pageLimits []int
		for _, call := range q.Queries {
			if !isTargetsQuery(call.Query) {
				pageLimits = append(pageLimits, call.Args[6].(int))
			}
		}
		if len(pageLimits) != 2 || pageLimits[0] != 2 || pageLimits[1] != 1 {
			t.Fatalf("page limits = %v, want [2 1] so the probe after a full page asks for at most 1 row", pageLimits)
		}
	})

	t.Run("cumulative_across_multiple_kinds", func(t *testing.T) {
		t.Parallel()
		q := &fake.ExecQueryer{}
		calls := map[string]int{}
		q.Routes = []fake.Route{router(map[string][]fake.Rows{
			"alpha": {{Data: [][]any{row("a1", "s1", "g1", "alpha", epoch), row("a2", "s1", "g1", "alpha", epoch.Add(time.Second))}}},
			"beta":  {{Data: [][]any{row("b1", "s1", "g1", "beta", epoch), row("b2", "s1", "g1", "beta", epoch.Add(time.Second))}}},
		}, calls)}

		_, err := New(Env{DB: q, PageSize: 10, MaxRows: 3}).ListActiveFactsByKinds(context.Background(), []string{"alpha", "beta"})
		var limitErr *RowLimitExceededError
		if !errors.As(err, &limitErr) || limitErr.Limit != 3 {
			t.Fatalf("error = %v, want *RowLimitExceededError with Limit=3", err)
		}
		var pageLimits []int
		for _, call := range q.Queries {
			if !isTargetsQuery(call.Query) {
				pageLimits = append(pageLimits, call.Args[6].(int))
			}
		}
		// alpha has remaining=3 (limit=4); after 2 alpha rows, beta has remaining=1 (limit=2).
		if len(pageLimits) != 2 || pageLimits[0] != 4 || pageLimits[1] != 2 {
			t.Fatalf("multi-kind page limits = %v, want [4 2] so remaining budget decreases across kinds", pageLimits)
		}
	})

	t.Run("merged_delta_plus_active_enforces_max_rows", func(t *testing.T) {
		t.Parallel()
		deltaRepo := row("repo-delta", "s1", "g1-d", "repository", epoch.Add(10*time.Second))
		deltaRepo[15] = []byte(`{"delta_generation":true}`)

		makeQ := func() *fake.ExecQueryer {
			activeCalls := 0
			baseCalls := 0
			q := &fake.ExecQueryer{}
			q.Routes = []fake.Route{func(query string, args []any) (*fake.Rows, bool) {
				switch {
				case isTargetsQuery(query):
					return &fake.Rows{Data: [][]any{{"s1", "g1-d", "base-sha", "union-sha", `["g1-b"]`, false}}}, true
				case strings.Contains(query, "unnest($1::text[], $2::text[]) AS target(scope_id, union_base_commit_sha)"):
					return &fake.Rows{Data: [][]any{{"s1", "g1-b", "completed"}}}, true
				case query == overlay.InputsQuery:
					return &fake.Rows{Data: [][]any{deltaRepo}}, true
				case strings.Contains(query, "unnest($7"):
					baseCalls++
					if baseCalls > 1 {
						return &fake.Rows{}, true
					}
					return &fake.Rows{Data: [][]any{row("b1", "s1", "g1-b", "file", epoch)}}, true
				case strings.Contains(query, "FROM fact_records AS fact"):
					activeCalls++
					if activeCalls > 1 {
						return &fake.Rows{}, true
					}
					return &fake.Rows{Data: [][]any{
						row("a1", "s2", "g2", "file", epoch.Add(time.Second)),
						row("a2", "s2", "g2", "file", epoch.Add(2*time.Second)),
					}}, true
				}
				return &fake.Rows{}, true
			}}
			return q
		}

		// Active has 2 rows, base has 1 row, merged has 3 rows.
		if _, err := New(Env{DB: makeQ(), PageSize: 10, MaxRows: 2}).ListActiveFactsByKinds(context.Background(), []string{"file"}); err == nil {
			t.Fatal("expected *RowLimitExceededError when merged active+base exceeds MaxRows=2")
		} else {
			var limitErr *RowLimitExceededError
			if !errors.As(err, &limitErr) || limitErr.Limit != 2 {
				t.Fatalf("error = %v, want *RowLimitExceededError with Limit=2", err)
			}
		}
		got, err := New(Env{DB: makeQ(), PageSize: 10, MaxRows: 3}).ListActiveFactsByKinds(context.Background(), []string{"file"})
		if err != nil || len(got) != 3 {
			t.Fatalf("MaxRows=3 got len=%d err=%v, want 3 rows and nil err", len(got), err)
		}
	})
}

func TestListFactsByKindEnforcesMaxRows(t *testing.T) {
	t.Parallel()

	q := &fake.ExecQueryer{}
	calls := map[string]int{}
	q.Routes = []fake.Route{func(query string, args []any) (*fake.Rows, bool) {
		kind := args[1].(string)
		calls[kind]++
		if calls[kind] > 1 {
			return &fake.Rows{}, true
		}
		return &fake.Rows{Data: [][]any{
			row(kind+"-1", "s1", "g1", kind, epoch),
			row(kind+"-2", "s1", "g1", kind, epoch.Add(time.Second)),
		}}, true
	}}

	_, err := New(Env{DB: q, PageSize: 10, MaxRows: 3}).ListFactsByKind(context.Background(), "s1", "g1", []string{"alpha", "beta"})
	var limitErr *RowLimitExceededError
	if !errors.As(err, &limitErr) || limitErr.Limit != 3 || limitErr.Read != "list facts by kind" {
		t.Fatalf("error = %v, want *RowLimitExceededError(list facts by kind, 3)", err)
	}
}
