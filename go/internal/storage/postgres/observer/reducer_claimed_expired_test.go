// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observer

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestQueueObserverStoreReducerClaimedExpiredCounts(t *testing.T) {
	t.Parallel()

	queryer := &fakeQueryer{
		responses: []fakeRows{
			{rows: [][]any{{int64(6), 18240.0}}},
		},
	}

	observer := NewQueueObserverStore(queryer)
	count, age, err := observer.ReducerClaimedExpiredCounts(context.Background())
	if err != nil {
		t.Fatalf("ReducerClaimedExpiredCounts() error = %v", err)
	}
	if count != 6 {
		t.Fatalf("ReducerClaimedExpiredCounts() count = %d, want 6", count)
	}
	if age != 18240.0 {
		t.Fatalf("ReducerClaimedExpiredCounts() age = %v, want 18240", age)
	}
}

func TestQueueObserverStoreReducerClaimedExpiredCountsEmpty(t *testing.T) {
	t.Parallel()

	queryer := &fakeQueryer{
		responses: []fakeRows{
			{rows: [][]any{{int64(0), float64(0)}}},
		},
	}

	observer := NewQueueObserverStore(queryer)
	count, age, err := observer.ReducerClaimedExpiredCounts(context.Background())
	if err != nil {
		t.Fatalf("ReducerClaimedExpiredCounts() error = %v", err)
	}
	if count != 0 || age != 0 {
		t.Fatalf("ReducerClaimedExpiredCounts() = (%d, %v), want (0, 0)", count, age)
	}
}

func TestQueueObserverStoreReducerClaimedExpiredCountsQueryError(t *testing.T) {
	t.Parallel()

	queryer := &fakeQueryer{
		responses: []fakeRows{
			{err: errors.New("connection lost")},
		},
	}

	observer := NewQueueObserverStore(queryer)
	_, _, err := observer.ReducerClaimedExpiredCounts(context.Background())
	if err == nil {
		t.Fatal("ReducerClaimedExpiredCounts() error = nil, want non-nil")
	}
}

// TestReducerClaimedExpiredQueryMirrorsReclaimPredicate pins the metric to
// the claim's reclaim lease test: it must count the expired claimed/running
// rows the claim floats first (#10865) — stage reducer, claimed-or-running
// status, lease at or before the read clock — and must not merge live
// leases in. (A claimed row with no lease stamped floats first in the batch
// but is excluded here by design; see the observer comment.)
func TestReducerClaimedExpiredQueryMirrorsReclaimPredicate(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"stage = 'reducer'",
		"status IN ('claimed', 'running')",
		"claim_until <= $1",
	} {
		if !strings.Contains(reducerClaimedExpiredQuery, want) {
			t.Fatalf("claimed-expired query lost the reclaim predicate %q", want)
		}
	}
	if strings.Contains(reducerClaimedExpiredQuery, "claim_until > $1") {
		t.Fatal("claimed-expired query must not count live leases")
	}
}
