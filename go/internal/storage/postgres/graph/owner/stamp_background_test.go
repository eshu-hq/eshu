// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
)

// alwaysFailStampRoute fails every query (the marker probe is the first
// query each Run attempt makes), so each attempt errors immediately and
// the number of recorded queries counts Run attempts.
func alwaysFailStampRoute(sentinel error) fake.Route {
	return func(string, []any) (*fake.Rows, bool) {
		return &fake.Rows{FailWith: sentinel}, true
	}
}

// stampBackfillSuccessRoute answers every Run attempt successfully: the
// marker probe reports complete and every stamp page is empty, so each
// attempt is one probe query plus one page query and the probe count
// counts completed passes.
func stampBackfillSuccessRoute(query string, _ []any) (*fake.Rows, bool) {
	switch {
	case strings.Contains(query, "graph_node_owner_backfill_state"):
		return &fake.Rows{Data: [][]any{{true}}}, true
	case strings.Contains(query, "FROM graph_node_owner"):
		return &fake.Rows{Data: [][]any{}}, true
	}
	return nil, false
}

func stampProbeAttempts(database *fake.ExecQueryer) int {
	attempts := 0
	for _, query := range database.Queries {
		if strings.Contains(query.Query, "graph_node_owner_backfill_state") {
			attempts++
		}
	}
	return attempts
}

// TestRunStampBackfillBackgroundRepairsPeriodically proves a successful
// Run does not end the loop: post-marker stamp repair repeats on the
// configured repair interval until the context ends, so a row written
// without stamps during rollout is counted again at a later repair pass
// instead of waiting for the next reducer boot.
func TestRunStampBackfillBackgroundRepairsPeriodically(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{Routes: []fake.Route{stampBackfillSuccessRoute}}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	err := ownerstore.RunStampBackfillBackground(ctx, database, ownerstore.StampBackfillBackgroundOptions{
		RepairInterval: time.Millisecond,
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context deadline from a repair wait", err)
	}
	if got := stampProbeAttempts(database); got < 3 {
		t.Fatalf("completed passes = %d, want at least 3 periodic repair passes", got)
	}
}

// TestRunStampBackfillBackgroundDefaultsRepairInterval proves zero-value
// options wait the documented default repair interval (5 minutes) after a
// successful pass: a 150ms window sees exactly one pass, still inside the
// first repair wait when the context ends.
func TestRunStampBackfillBackgroundDefaultsRepairInterval(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{Routes: []fake.Route{stampBackfillSuccessRoute}}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	err := ownerstore.RunStampBackfillBackground(ctx, database, ownerstore.StampBackfillBackgroundOptions{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context deadline from the default repair wait", err)
	}
	if got := stampProbeAttempts(database); got != 1 {
		t.Fatalf("completed passes = %d, want 1 (still inside the first default repair wait)", got)
	}
}

// TestRunStampBackfillBackgroundDefaultsBackoff proves zero-value options
// use the documented 30s initial backoff: the first failure logs
// retry_in_seconds=30, and the loop is still inside that first wait when
// the context ends, so exactly one attempt was made.
func TestRunStampBackfillBackgroundDefaultsBackoff(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("pg boom")
	database := &fake.ExecQueryer{Routes: []fake.Route{alwaysFailStampRoute(sentinel)}}
	var logs bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	err := ownerstore.RunStampBackfillBackground(ctx, database, ownerstore.StampBackfillBackgroundOptions{
		Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context deadline from the first backoff wait", err)
	}
	if got := len(database.Queries); got != 1 {
		t.Fatalf("probe attempts = %d, want 1 (still inside the first 30s wait)\nlogs:\n%s", got, logs.String())
	}
	if !strings.Contains(logs.String(), `"retry_in_seconds":30`) {
		t.Fatalf("failure log does not carry the 30s default backoff:\n%s", logs.String())
	}
}

// TestRunStampBackfillBackgroundDoublingCappedByDefaultMax proves the
// retry cadence doubles from the configured initial backoff and never
// spins: with a 1ms initial backoff and the default 10m cap, a 150ms
// window sees roughly log-scaled attempts (waits 1,2,4,8,...). A zeroed
// or collapsed cap would turn the wait to zero and spin thousands of
// attempts into the same window.
func TestRunStampBackfillBackgroundDoublingCappedByDefaultMax(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("pg boom")
	database := &fake.ExecQueryer{Routes: []fake.Route{alwaysFailStampRoute(sentinel)}}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	err := ownerstore.RunStampBackfillBackground(ctx, database, ownerstore.StampBackfillBackgroundOptions{
		InitialBackoff: time.Millisecond,
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context deadline", err)
	}
	attempts := len(database.Queries)
	if attempts < 3 || attempts > 30 {
		t.Fatalf("probe attempts = %d, want log-scaled retries in [3, 30]", attempts)
	}
}

// TestRunStampBackfillBackgroundCanceledContextSkipsFailureLog proves a
// context that already ended short-circuits before the failure log: the
// shutdown is clean, not a backfill failure an operator should page on.
func TestRunStampBackfillBackgroundCanceledContextSkipsFailureLog(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("pg boom")
	database := &fake.ExecQueryer{Routes: []fake.Route{alwaysFailStampRoute(sentinel)}}
	var logs bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := ownerstore.RunStampBackfillBackground(ctx, database, ownerstore.StampBackfillBackgroundOptions{
		Logger:         slog.New(slog.NewJSONHandler(&logs, nil)),
		InitialBackoff: time.Millisecond,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if strings.Contains(logs.String(), "stamp_backfill.failed") {
		t.Fatalf("canceled context still logged a backfill failure:\n%s", logs.String())
	}
}
