// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reader

import (
	"context"
	"errors"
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
